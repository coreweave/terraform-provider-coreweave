package observability_test

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"buf.build/gen/go/coreweave/telemetry-relay/connectrpc/go/v2/coreweave/telemetryrelay/svc/cluster/v1beta1/clusterv1beta1connect"
	rpc "buf.build/gen/go/coreweave/telemetry-relay/protocolbuffers/go/coreweave/telemetryrelay/svc/cluster/v1beta1"
	relay "buf.build/gen/go/coreweave/telemetry-relay/protocolbuffers/go/coreweave/telemetryrelay/types/v1beta1"
	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/coreweave/terraform-provider-coreweave/coreweave/observability/internal/model"
	"github.com/coreweave/terraform-provider-coreweave/internal/provider"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// RPC results are cloned under the lock because Connect marshals after the handler returns.
type relayService struct {
	partialCreate       bool
	wrongUpdateRef      bool
	retryCreate         bool
	omitStatus          bool
	omitUpdateTimestamp bool
	pipelineCalls       []string
	clusterv1beta1connect.UnimplementedTelemetryRelayServiceHandler
	mu          sync.Mutex
	endpoints   map[string]*relay.ForwardingEndpoint
	pipelines   map[string]*relay.ForwardingPipeline
	actions     []rpc.UpdateEndpointRequest_CredentialAction
	creates     int
	reads       int
	denyRead    bool
	raceCreate  bool
	nextStatus  *relay.ForwardingPipelineStatus
	updateFails bool
}

func startRelay(t *testing.T) *relayService {
	t.Helper()
	s := &relayService{endpoints: make(map[string]*relay.ForwardingEndpoint), pipelines: make(map[string]*relay.ForwardingPipeline)}
	server := connect.NewServer()
	clusterv1beta1connect.RegisterTelemetryRelayServiceHandler(server, s)
	mux := http.NewServeMux()
	connecthttp.Mount(mux, server)
	local := httptest.NewServer(mux)
	t.Cleanup(local.Close)
	// The environment takes precedence over HCL, including on release runners.
	t.Setenv(provider.CoreweaveApiEndpointEnvVar, local.URL)
	t.Setenv(provider.CoreweaveApiTokenEnvVar, "local-relay-test")
	return s
}

func (s *relayService) checkReads(t *testing.T) {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	require.Positive(t, s.reads, "expected Terraform to read from the local Relay server")
}

func (s *relayService) checkEmpty(t *testing.T) {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	require.Empty(t, s.pipelines)
	require.Empty(t, s.endpoints)
}

func (s *relayService) GetStream(_ context.Context, r *rpc.GetStreamRequest) (*rpc.GetStreamResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reads++
	kind := relay.StreamKind_STREAM_KIND_LOGS
	if strings.HasPrefix(r.Ref.Slug, "metrics-") {
		kind = relay.StreamKind_STREAM_KIND_METRICS
	}
	now := timestamppb.New(time.Unix(1700000000, 0))
	return &rpc.GetStreamResponse{Stream: &relay.TelemetryStream{
		Ref: r.Ref, Spec: &relay.TelemetryStreamSpec{DisplayName: "Test stream", Kind: kind},
		Status: &relay.TelemetryStreamStatus{CreatedAt: now, UpdatedAt: now, State: relay.TelemetryStreamState_TELEMETRY_STREAM_STATE_ACTIVE,
			ZonesActive: []*relay.TelemetryStreamStatus_ZoneClusterStatus{{ZoneSlug: testLabZoneSlug, Clusters: []*relay.TelemetryStreamStatus_ClusterStatus{{Id: "lab"}}}}},
	}}, nil
}

func (s *relayService) GetEndpoint(_ context.Context, r *rpc.GetEndpointRequest) (*rpc.GetEndpointResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reads++
	if s.denyRead {
		return nil, connect.NewError(connect.CodePermissionDenied, "relay read denied")
	}
	e := s.endpoints[r.Ref.Slug]
	if e == nil {
		return nil, connect.NewError(connect.CodeNotFound, "missing endpoint")
	}
	result := proto.CloneOf(e)
	if s.omitStatus {
		result.Status = nil
	}
	return &rpc.GetEndpointResponse{Endpoint: result}, nil
}

func (s *relayService) CreateEndpoint(_ context.Context, r *rpc.CreateEndpointRequest) (*rpc.CreateEndpointResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.creates++
	if e := s.endpoints[r.Ref.Slug]; e != nil {
		return &rpc.CreateEndpointResponse{Endpoint: proto.CloneOf(e)}, nil
	}
	now := timestamppb.Now()
	status := &relay.ForwardingEndpointStatus{CreatedAt: now, UpdatedAt: now, State: relay.ForwardingEndpointState_FORWARDING_ENDPOINT_STATE_CONNECTED}
	if r.GetHttps() != nil || r.GetS3() != nil {
		status.CredentialsConfigured = true
		status.CredentialsUpdatedAt = now
	}
	e := &relay.ForwardingEndpoint{Ref: r.Ref, Spec: r.Spec, Status: status}
	if s.raceCreate {
		e.Spec.DisplayName = "Other owner"
	}
	s.endpoints[r.Ref.Slug] = e
	if s.retryCreate {
		return nil, connect.NewError(connect.CodeUnavailable, "lost response after commit")
	}
	result := proto.CloneOf(e)
	if s.partialCreate {
		if cfg := result.Spec.GetS3(); cfg != nil {
			cfg.SetRequiresCredentials(true) //nolint:staticcheck // Simulate a server returning the deprecated wire field.
		} else {
			result.Status.CredentialsConfigured = false
			result.Status.CredentialsUpdatedAt = nil
		}
	}
	return &rpc.CreateEndpointResponse{Endpoint: result}, nil
}

func (s *relayService) UpdateEndpoint(_ context.Context, r *rpc.UpdateEndpointRequest) (*rpc.UpdateEndpointResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.endpoints[r.Ref.Slug]
	if e == nil {
		return nil, connect.NewError(connect.CodeNotFound, "missing endpoint")
	}
	s.actions = append(s.actions, r.CredentialAction)
	payload := r.GetHttps() != nil || r.GetS3() != nil
	if payload != (r.CredentialAction == rpc.UpdateEndpointRequest_CREDENTIAL_ACTION_REPLACE) {
		return nil, connect.NewError(connect.CodeInvalidArgument, "unexpected credential payload")
	}
	now := timestamppb.Now()
	switch r.CredentialAction {
	case rpc.UpdateEndpointRequest_CREDENTIAL_ACTION_REPLACE:
		if r.GetS3() != nil {
			return nil, connect.NewError(connect.CodeInvalidArgument, "ACCESS_DENIED")
		}
		e.Status.CredentialsConfigured = true
		e.Status.CredentialsUpdatedAt = now
	case rpc.UpdateEndpointRequest_CREDENTIAL_ACTION_CLEAR:
		e.Status.CredentialsConfigured = false
		e.Status.CredentialsUpdatedAt = nil
	case rpc.UpdateEndpointRequest_CREDENTIAL_ACTION_PRESERVE:
	case rpc.UpdateEndpointRequest_CREDENTIAL_ACTION_UNSPECIFIED:
		return nil, connect.NewError(connect.CodeInvalidArgument, "missing credential action")
	}
	e.Spec = r.Spec
	e.Status.UpdatedAt = now
	return &rpc.UpdateEndpointResponse{Endpoint: proto.CloneOf(e)}, nil
}

func (s *relayService) DeleteEndpoint(_ context.Context, r *rpc.DeleteEndpointRequest) (*rpc.DeleteEndpointResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, p := range s.pipelines {
		if p.Spec.Destination.Slug == r.Ref.Slug {
			return nil, connect.NewError(connect.CodeFailedPrecondition, "endpoint in use")
		}
	}
	delete(s.endpoints, r.Ref.Slug)
	return &rpc.DeleteEndpointResponse{}, nil
}

func (s *relayService) ListEndpoints(context.Context, *rpc.ListEndpointsRequest) (*rpc.ListEndpointsResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return proto.CloneOf(&rpc.ListEndpointsResponse{Endpoints: slices.Collect(maps.Values(s.endpoints))}), nil
}

func (s *relayService) GetPipeline(_ context.Context, r *rpc.GetPipelineRequest) (*rpc.GetPipelineResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pipelineCalls = append(s.pipelineCalls, "get")
	s.reads++
	p := s.pipelines[r.Ref.Slug]
	if p == nil {
		return nil, connect.NewError(connect.CodeNotFound, "missing pipeline")
	}
	result := proto.CloneOf(p)
	if s.nextStatus != nil {
		p.Status = s.nextStatus
		s.nextStatus = nil
	}
	return &rpc.GetPipelineResponse{Pipeline: result}, nil
}

func (s *relayService) CreatePipeline(_ context.Context, r *rpc.CreatePipelineRequest) (*rpc.CreatePipelineResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.creates++
	if p := s.pipelines[r.Ref.Slug]; p != nil {
		return &rpc.CreatePipelineResponse{Pipeline: proto.CloneOf(p)}, nil
	}
	if r.Spec.Source.Slug == "nonexistent-stream" {
		return nil, connect.NewError(connect.CodeInvalidArgument, "unknown nonexistent-stream")
	}
	now := timestamppb.Now()
	p := &relay.ForwardingPipeline{
		Ref: r.Ref, Spec: r.Spec,
		Status: &relay.ForwardingPipelineStatus{CreatedAt: now, UpdatedAt: now, State: relay.ForwardingPipelineState_FORWARDING_PIPELINE_STATE_ACTIVE}}
	s.pipelines[r.Ref.Slug] = p
	return &rpc.CreatePipelineResponse{Pipeline: proto.CloneOf(p)}, nil
}

func (s *relayService) UpdatePipeline(_ context.Context, r *rpc.UpdatePipelineRequest) (*rpc.UpdatePipelineResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.pipelines[r.Ref.Slug]
	if p == nil {
		return nil, connect.NewError(connect.CodeNotFound, "missing pipeline")
	}
	p.Spec = r.Spec
	// The spec write leaves the old status in place. Only a subsequent workflow write
	// changes it. Both writes can land within a single second.
	p.Status.UpdatedAt = &timestamppb.Timestamp{Seconds: p.Status.UpdatedAt.Seconds + 1}
	s.nextStatus = proto.CloneOf(p.Status)
	s.nextStatus.UpdatedAt.Nanos = 1
	s.nextStatus.State = relay.ForwardingPipelineState_FORWARDING_PIPELINE_STATE_ACTIVE
	if s.updateFails {
		s.nextStatus.State = relay.ForwardingPipelineState_FORWARDING_PIPELINE_STATE_ERROR
		s.nextStatus.SetStateMessage("connector rejected destination")
	}
	result := proto.CloneOf(p)
	if s.wrongUpdateRef {
		result.Ref.Slug = "another-pipeline"
	}
	if s.omitUpdateTimestamp {
		result.Status.UpdatedAt = nil
	}
	return &rpc.UpdatePipelineResponse{Pipeline: result}, nil
}

func (s *relayService) DeletePipeline(_ context.Context, r *rpc.DeletePipelineRequest) (*rpc.DeletePipelineResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pipelineCalls = append(s.pipelineCalls, "delete")
	delete(s.pipelines, r.Ref.Slug)
	return &rpc.DeletePipelineResponse{}, nil
}

func (s *relayService) ListPipelines(context.Context, *rpc.ListPipelinesRequest) (*rpc.ListPipelinesResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return proto.CloneOf(&rpc.ListPipelinesResponse{Pipelines: slices.Collect(maps.Values(s.pipelines))}), nil
}
func TestRelayCreateGuard(t *testing.T) {
	for _, tc := range []struct {
		name          string
		denied, raced bool
		want          string
		creates       int
	}{
		{"existing", false, false, "import", 0},
		{"denied", true, false, "relay read denied", 0},
		{"lost race", false, true, "import", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := startRelay(t)
			s.denyRead, s.raceCreate = tc.denied, tc.raced
			if !tc.raced {
				spec := &relay.ForwardingEndpointSpec{DisplayName: "Other owner"}
				spec.SetHttps(&relay.HTTPSConfig{Endpoint: testHTTPSEndpointURL})
				s.endpoints["existing"] = &relay.ForwardingEndpoint{
					Ref: &relay.ForwardingEndpointRef{Slug: "existing"}, Spec: spec,
					Status: &relay.ForwardingEndpointStatus{State: relay.ForwardingEndpointState_FORWARDING_ENDPOINT_STATE_CONNECTED}}
			}
			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
				Steps: []resource.TestStep{{
					Config:      renderHTTPSEndpointResource("test", createHTTPSEndpoint(t, "existing")),
					ExpectError: regexp.MustCompile(tc.want),
				}}})
			s.mu.Lock()
			defer s.mu.Unlock()
			require.Equal(t, tc.creates, s.creates)
			require.Contains(t, s.endpoints, "existing", "Terraform must never destroy a collision")
		})
	}
}

func TestRelayCredentialRepair(t *testing.T) {
	s := startRelay(t)
	defer s.checkEmpty(t)
	endpoint := createHTTPSEndpoint(t, "managed")
	endpoint.Credentials = &model.HTTPSCredentials{BasicAuth: &model.BasicAuthCredentials{Username: types.StringValue("ignored"), Password: types.StringValue("dummy")}}
	endpoint.CredentialsVersion = types.Int64Value(1)
	config := renderHTTPSEndpointResource("test", endpoint)
	clearCreds := func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		status := s.endpoints["managed"].Status
		status.CredentialsConfigured = false
		status.CredentialsUpdatedAt = nil
	}
	repair := func(hcl string) resource.TestStep {
		return resource.TestStep{
			PreConfig: clearCreds, Config: hcl,
			ConfigPlanChecks: resource.ConfigPlanChecks{
				PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(httpsEndpointResourceName+".test", plancheck.ResourceActionUpdate)}}}
	}
	endpoint.Credentials = &model.HTTPSCredentials{AuthHeaders: &model.AuthHeadersCredentials{Headers: authHeaders(t, map[string]string{"X-Test": "dummy"})}}
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: config}, repair(config), {Config: config, PlanOnly: true}, repair(renderHTTPSEndpointResource("test", endpoint)),
		}})
	s.mu.Lock()
	defer s.mu.Unlock()
	require.Equal(t, []rpc.UpdateEndpointRequest_CredentialAction{
		rpc.UpdateEndpointRequest_CREDENTIAL_ACTION_REPLACE,
		rpc.UpdateEndpointRequest_CREDENTIAL_ACTION_REPLACE,
	}, s.actions)
}

func TestRelayPipelineUpdate(t *testing.T) {
	for _, tc := range []struct {
		name                    string
		fail, missing, wrongRef bool
		diagnostic              string
	}{
		{"stale error then active", false, false, false, ""},
		{"stale active then error", true, false, false, "rejected destination"},
		{"wrong update identity", false, false, true, "Pipeline changed during reconciliation"},
		{"missing update timestamp", false, true, false, "Missing pipeline update timestamp"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := startRelay(t)
			s.updateFails = tc.fail
			s.omitUpdateTimestamp = tc.missing
			s.wrongUpdateRef = tc.wrongRef
			defer s.checkEmpty(t)
			p := &model.ForwardingPipeline{
				Slug:            types.StringValue("route"),
				SourceSlug:      types.StringValue("logs-events"),
				DestinationSlug: types.StringValue("first"),
				Enabled:         types.BoolValue(true)}
			before := renderForwardingPipelineResource(t, "test", p, nil)
			p.DestinationSlug = types.StringValue("second")
			step := resource.TestStep{Config: renderForwardingPipelineResource(t, "test", p, nil)}
			if tc.diagnostic != "" {
				step.ExpectError = regexp.MustCompile(tc.diagnostic)
			} else {
				step.PreConfig = func() {
					s.mu.Lock()
					defer s.mu.Unlock()
					s.pipelines["route"].Status.State = relay.ForwardingPipelineState_FORWARDING_PIPELINE_STATE_ERROR
				}
			}
			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
				Steps:                    []resource.TestStep{{Config: before}, step}})
		})
	}
}

func TestRelayRejectDisable(t *testing.T) {
	for _, value := range []string{"false", httpsEndpointResourceName + ".test.credentials_configured"} {
		t.Run(value, func(t *testing.T) {
			s := startRelay(t)
			config := renderHTTPSEndpointResource("test", createHTTPSEndpoint(t, "destination")) + fmt.Sprintf(`
resource %q "test" {
  slug             = "route"
  source_slug      = "logs-events"
  destination_slug = "destination"
  enabled          = %s
}
`, pipelineResourceName, value)
			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
				Steps:                    []resource.TestStep{{Config: config, ExpectError: regexp.MustCompile("cannot stop forwarding")}}})
			s.mu.Lock()
			defer s.mu.Unlock()
			require.Empty(t, s.pipelines)
		})
	}
}

func TestRelayImportDisabledPipeline(t *testing.T) {
	s := startRelay(t)
	defer s.checkEmpty(t)
	p := &model.ForwardingPipeline{
		Slug:            types.StringValue("imported"),
		SourceSlug:      types.StringValue(labStream),
		DestinationSlug: types.StringValue("sink"),
		Enabled:         types.BoolValue(false)}
	before, diags := p.ToMsg(t.Context())
	require.False(t, diags.HasError())
	now := timestamppb.Now()
	before.Status = &relay.ForwardingPipelineStatus{CreatedAt: now, UpdatedAt: now, State: relay.ForwardingPipelineState_FORWARDING_PIPELINE_STATE_ACTIVE}
	s.pipelines["imported"] = before
	p.Enabled = types.BoolNull()
	config := renderForwardingPipelineResource(t, "test", p, nil)
	addr := pipelineResourceName + ".test"
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{ResourceName: addr, ImportState: true, ImportStateId: "imported", ImportStatePersist: true, Config: config},
			{Config: config, ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate)}}},
			{Config: config, PlanOnly: true},
		}})
}

func TestRelayPipelineCreateBeforeDestroy(t *testing.T) {
	s := startRelay(t)
	defer s.checkEmpty(t)
	p := &model.ForwardingPipeline{
		Slug:            types.StringValue("same-slug"),
		SourceSlug:      types.StringValue(labStream),
		DestinationSlug: types.StringValue("sink")}
	config := func() string {
		return strings.Replace(renderForwardingPipelineResource(t, "test", p, nil), "}", "  lifecycle { create_before_destroy = true }\n}", 1)
	}
	before := config()
	p.ZoneSlugs = zoneSlugSet(t, testLabZoneSlug)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: before}, {Config: config(), ExpectError: regexp.MustCompile("slug conflict")},
		}})
	require.Equal(t, 1, s.creates)
}

func TestRelayRetriedCreate(t *testing.T) {
	s := startRelay(t)
	defer s.checkEmpty(t)
	s.retryCreate = true
	endpoint := createHTTPSEndpoint(t, "retry")
	endpoint.Credentials = &model.HTTPSCredentials{BasicAuth: &model.BasicAuthCredentials{Username: types.StringValue("fixture"), Password: types.StringValue("dummy")}}
	endpoint.CredentialsVersion = types.Int64Value(1)
	config := renderHTTPSEndpointResource("test", endpoint)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: config},
			{Config: config, PlanOnly: true, PreConfig: func() {
				s.mu.Lock()
				defer s.mu.Unlock()
				s.omitStatus = true
			}},
		}})
	s.mu.Lock()
	defer s.mu.Unlock()
	require.Equal(t, 2, s.creates)
	require.Empty(t, s.actions, "a missing status must not trigger rotation")
}

func TestRelayPartialCreateResponse(t *testing.T) {
	for _, kind := range []string{"https", "s3"} {
		t.Run(kind, func(t *testing.T) {
			s := startRelay(t)
			s.partialCreate = true
			defer s.checkEmpty(t)
			var config string
			if kind == "s3" {
				config = renderS3EndpointResource("test", createS3Endpoint(t, "partial-s3"))
			} else {
				endpoint := createHTTPSEndpoint(t, "partial-https")
				endpoint.Credentials = &model.HTTPSCredentials{BasicAuth: &model.BasicAuthCredentials{
					Username: types.StringValue("fixture"), Password: types.StringValue("dummy"),
				}}
				endpoint.CredentialsVersion = types.Int64Value(1)
				config = renderHTTPSEndpointResource("test", endpoint)
			}
			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
				Steps:                    []resource.TestStep{{Config: config}, {Config: config, PlanOnly: true}},
			})
		})
	}
}
