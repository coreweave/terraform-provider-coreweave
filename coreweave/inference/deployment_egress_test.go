package inference_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	v1connect "buf.build/gen/go/coreweave/inference/connectrpc/go/v2/coreweave/inference/v1alpha1/inferencev1alpha1connect"
	v1 "buf.build/gen/go/coreweave/inference/protocolbuffers/go/coreweave/inference/v1alpha1"
	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/coreweave/terraform-provider-coreweave/internal/provider"
	testresource "github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

type egressHandler struct{ hotLoadImportHandler }

func (h *egressHandler) CreateDeployment(ctx context.Context, req *v1.CreateDeploymentRequest) (*v1.CreateDeploymentResponse, error) {
	resp, err := h.hotLoadImportHandler.CreateDeployment(ctx, req)
	if err == nil {
		resp.Deployment.Spec.Egress = req.Egress
	}
	return resp, err
}
func (h *egressHandler) UpdateDeployment(_ context.Context, req *v1.UpdateDeploymentRequest) (*v1.UpdateDeploymentResponse, error) {
	// Match the API's omission semantics to catch failure to reset on block removal.
	if req.Egress != nil {
		h.deployment.Spec.Egress = req.Egress
	}
	return &v1.UpdateDeploymentResponse{Deployment: h.deployment}, nil
}

func TestDeploymentEgressLifecycle(t *testing.T) {
	const address = "coreweave_inference_deployment.test"
	const invalidEgressDestinations = "Invalid egress destinations"
	h := &egressHandler{}
	mux := http.NewServeMux()
	server := connect.NewServer()
	v1connect.RegisterDeploymentServiceHandler(server, h)
	connecthttp.Mount(mux, server, connecthttp.WithReadMaxBytes(0))
	srv := httptest.NewServer(mux)
	defer srv.Close()
	t.Setenv("COREWEAVE_API_ENDPOINT", srv.URL)
	t.Setenv("COREWEAVE_API_TOKEN", "fake-token")
	config := func(block string) string {
		return fmt.Sprintf(`resource "coreweave_inference_deployment" "test" {
 name="egress-test"
 gateway_ids=["22222222-2222-4222-8222-222222222222"]
 runtime={engine="vllm",version="0.29.0"}
 resources={instance_type="gb200-4x",gpu_count=4}
 model={name="test-model",bucket="checkpoints",path="base"}
 autoscaling={min=1,max=1}
 %s
}`, block)
	}

	const egressModePath = "egress.mode"
	const egressRangesCountPath = "egress.allowed_destination_ip_ranges.#"
	omitted := config("")
	open := config(`egress={mode="MODE_OPEN"}`)
	closed := config(`egress={mode="MODE_CLOSED"}`)
	allow := config(`egress={mode="MODE_ALLOW_LIST",allowed_destination_ip_ranges=["203.0.113.0/24","2001:db8::/32"]}`)
	changed := config(`egress={mode="MODE_ALLOW_LIST",allowed_destination_ip_ranges=["198.51.100.0/24"]}`)
	manyRanges := make([]string, 51)
	for i := range manyRanges {
		manyRanges[i] = fmt.Sprintf("%q", fmt.Sprintf("203.0.113.%d/32", i))
	}
	steps := []testresource.TestStep{}
	for _, tc := range map[string]struct {
		block string
		error string
	}{
		"allow list requires ranges":      {block: `egress={mode="MODE_ALLOW_LIST"}`, error: invalidEgressDestinations},
		"allow list rejects empty ranges": {block: `egress={mode="MODE_ALLOW_LIST",allowed_destination_ip_ranges=[]}`, error: invalidEgressDestinations},
		"open rejects ranges":             {block: `egress={mode="MODE_OPEN",allowed_destination_ip_ranges=["203.0.113.0/24"]}`, error: invalidEgressDestinations},
		"closed rejects ranges":           {block: `egress={mode="MODE_CLOSED",allowed_destination_ip_ranges=["203.0.113.0/24"]}`, error: invalidEgressDestinations},
		"invalid mode":                    {block: `egress={mode="MODE_UNKNOWN"}`, error: "Invalid Attribute Value"},
		"invalid CIDR":                    {block: `egress={mode="MODE_ALLOW_LIST",allowed_destination_ip_ranges=["bad-prefix"]}`, error: "Invalid IP CIDR String Value"},
		"too many CIDRs":                  {block: `egress={mode="MODE_ALLOW_LIST",allowed_destination_ip_ranges=[` + strings.Join(manyRanges, ",") + `]}`, error: "Invalid Attribute Value"},
	} {
		steps = append(steps, testresource.TestStep{Config: config(tc.block), PlanOnly: true, ExpectError: regexp.MustCompile(tc.error)})
	}
	steps = append(steps,
		testresource.TestStep{Config: config(`egress={mode="MODE_ALLOW_LIST",allowed_destination_ip_ranges=[` + strings.Join(manyRanges[:50], ",") + `]}`), PlanOnly: true, ExpectNonEmptyPlan: true},
		testresource.TestStep{Config: omitted, Check: testresource.ComposeTestCheckFunc(
			testresource.TestCheckResourceAttr(address, egressModePath, "MODE_OPEN"),
			testresource.TestCheckResourceAttr(address, egressRangesCountPath, "0"),
			func(_ *terraform.State) error {
				// Older deployments store no egress field. Import and refresh must still match the OPEN default.
				h.deployment.Spec.Egress = nil
				return nil
			},
		)},
		testresource.TestStep{Config: omitted, ResourceName: address, ImportState: true, ImportStateVerify: true},
		testresource.TestStep{Config: open, PlanOnly: true},
		testresource.TestStep{Config: open, ResourceName: address, ImportState: true, ImportStateVerify: true},
		testresource.TestStep{Config: closed, Check: testresource.TestCheckResourceAttr(address, egressModePath, "MODE_CLOSED")},
		testresource.TestStep{Config: closed, ResourceName: address, ImportState: true, ImportStateVerify: true},
		testresource.TestStep{Config: allow, Check: testresource.TestCheckResourceAttr(address, egressRangesCountPath, "2")},
		testresource.TestStep{Config: allow, ResourceName: address, ImportState: true, ImportStateVerify: true},
		testresource.TestStep{Config: config(`egress={mode="MODE_ALLOW_LIST",allowed_destination_ip_ranges=["2001:db8::/32","203.0.113.0/24"]}`), PlanOnly: true},
		testresource.TestStep{Config: changed, Check: testresource.TestCheckResourceAttr(address, egressRangesCountPath, "1")},
		testresource.TestStep{Config: closed},
		testresource.TestStep{Config: omitted, Check: func(_ *terraform.State) error {
			if h.deployment.Spec.GetEgress().GetMode() != v1.DeploymentEgress_MODE_OPEN {
				return fmt.Errorf("removing egress did not reset to OPEN")
			}
			return nil
		}},
		testresource.TestStep{Config: omitted, ResourceName: address, ImportState: true, ImportStateVerify: true},
	)
	//nolint:forbidigo // Local mock lifecycle is sequential and uses t.Setenv.
	testresource.Test(t, testresource.TestCase{IsUnitTest: true, ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories, Steps: steps})
}
