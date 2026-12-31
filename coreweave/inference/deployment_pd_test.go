package inference_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	v1connect "buf.build/gen/go/coreweave/inference/connectrpc/go/v2/coreweave/inference/v1alpha1/inferencev1alpha1connect"
	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/coreweave/terraform-provider-coreweave/internal/provider"
	testresource "github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
)

func deploymentPoolConfig(pools string) string {
	return fmt.Sprintf(`
resource "coreweave_inference_deployment" "test" {
  name        = "pd-test"
  gateway_ids = ["22222222-2222-4222-8222-222222222222"]
  runtime     = { engine = "dynamo-vllm", version = "0.31.0" }
  model       = { name = "test-model", bucket = "checkpoints", path = "base" }
  %s
}`, pools)
}

func pdDeploymentConfig(pd string) string {
	return deploymentPoolConfig(`resources = { instance_type = "gb300-4x-e", gpu_count = 64 }
  autoscaling = { min = 1, max = 2, concurrency = 64 }
  ` + pd)
}

func setupDeploymentServer(t *testing.T) {
	t.Helper()
	mux := http.NewServeMux()
	connectServer := connect.NewServer()
	v1connect.RegisterDeploymentServiceHandler(connectServer, &hotLoadImportHandler{})
	connecthttp.Mount(mux, connectServer, connecthttp.WithReadMaxBytes(0))
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	t.Setenv("COREWEAVE_API_ENDPOINT", srv.URL)
	t.Setenv("COREWEAVE_API_TOKEN", "fake-token")
}

func TestDeploymentPDLifecycle(t *testing.T) {
	setupDeploymentServer(t)
	const address = "coreweave_inference_deployment.test"
	withPD := pdDeploymentConfig(`pd = {
    prefill_resources   = { instance_type = "gb300-4x-e", gpu_count = 4 }
    prefill_autoscaling = { min = 1, max = 4, concurrency = 8, capacity_classes = ["CAPACITY_CLASS_RESERVED", "CAPACITY_CLASS_PREEMPTIBLE"], claims = ["11111111-1111-4111-8111-111111111111"] }
  }`)
	changedPD := pdDeploymentConfig(`pd = {
    prefill_resources   = { instance_type = "gb300-4x-e", gpu_count = 8 }
    prefill_autoscaling = { min = 2, max = 6 }
  }`)
	updateInPlace := testresource.ConfigPlanChecks{
		PostApplyPreRefresh: []plancheck.PlanCheck{plancheck.ExpectResourceAction(address, plancheck.ResourceActionUpdate)},
	}

	//nolint:forbidigo // Local mock lifecycle is sequential and uses t.Setenv.
	testresource.Test(t, testresource.TestCase{
		IsUnitTest: true, ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
		Steps: []testresource.TestStep{
			{Config: strings.Replace(withPD, "dynamo-vllm", "vllm", 1), PlanOnly: true, ExpectError: regexp.MustCompile(`pd requires runtime.engine`)},
			{Config: withPD},
			{Config: withPD, ResourceName: address, ImportState: true, ImportStateVerify: true},
			{Config: changedPD, PlanOnly: true, ExpectNonEmptyPlan: true, ConfigPlanChecks: updateInPlace},
			{Config: pdDeploymentConfig(""), PlanOnly: true, ExpectNonEmptyPlan: true, ConfigPlanChecks: updateInPlace},
		},
	})
}

func TestDeploymentStagesLifecycle(t *testing.T) {
	setupDeploymentServer(t)
	const address = "coreweave_inference_deployment.test"
	const decode = `decode = {
      resources = { instance_type = "gb300-4x-e", gpu_count = 8 }
      autoscaling = { min = 1, max = 3, concurrency = 12 }
      engine_config = { "max-num-seqs" = "12" }
      engine_env = { WORKER = "decode" }
    }`
	const prefill = `prefill = {
      resources = { instance_type = "gb300-4x-e", gpu_count = 2 }
      autoscaling = { min = 2, max = 6, capacity_classes = ["CAPACITY_CLASS_RESERVED"], claims = ["11111111-1111-4111-8111-111111111111"] }
      engine_config = { "max-num-seqs" = "48" }
      engine_env = { WORKER = "prefill" }
    }`
	agg := "stages = { " + decode + " }"
	mixedPD := deploymentPoolConfig(agg + `
  pd = {
    prefill_resources = { instance_type = "gb300-4x-e", gpu_count = 2 }
    prefill_autoscaling = { min = 1, max = 4 }
  }`)
	stagedPD := deploymentPoolConfig("stages = { priority = 80, " + decode + ", " + prefill + " }")
	stagedPD = strings.Replace(stagedPD, `version = "0.31.0"`, `version = "0.31.0", engine_env = { FRONTEND = "only" }`, 1)
	update := testresource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(address, plancheck.ResourceActionUpdate)}}

	//nolint:forbidigo // Local mock lifecycle is sequential and uses t.Setenv.
	testresource.Test(t, testresource.TestCase{
		IsUnitTest: true, ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
		Steps: []testresource.TestStep{
			{Config: deploymentPoolConfig(""), PlanOnly: true, ExpectError: regexp.MustCompile("Missing deployment configuration")},
			{Config: mixedPD, PlanOnly: true, ExpectError: regexp.MustCompile("Conflicting deployment configuration")},
			{Config: pdDeploymentConfig(agg), PlanOnly: true, ExpectError: regexp.MustCompile("Conflicting deployment configuration")},
			{Config: deploymentPoolConfig("stages = { " + prefill + " }"), PlanOnly: true, ExpectError: regexp.MustCompile("decode")},
			{Config: strings.Replace(stagedPD, "dynamo-vllm", "vllm", 1), PlanOnly: true, ExpectError: regexp.MustCompile("stages require runtime.engine")},
			{Config: stagedPD},
			{Config: stagedPD, ResourceName: address, ImportState: true, ImportStateVerify: true},
			{Config: deploymentPoolConfig(agg), ConfigPlanChecks: update},
			{Config: pdDeploymentConfig(""), ConfigPlanChecks: update},
			{Config: stagedPD, ConfigPlanChecks: update},
		},
	})
}
