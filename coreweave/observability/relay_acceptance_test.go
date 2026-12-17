package observability_test

import (
	"strings"
	"testing"
	"time"

	rpc "buf.build/gen/go/coreweave/telemetry-relay/protocolbuffers/go/coreweave/telemetryrelay/svc/cluster/v1beta1"
	relay "buf.build/gen/go/coreweave/telemetry-relay/protocolbuffers/go/coreweave/telemetryrelay/types/v1beta1"
	"github.com/coreweave/terraform-provider-coreweave/coreweave/observability/internal/model"
	"github.com/coreweave/terraform-provider-coreweave/internal/provider"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
	"github.com/stretchr/testify/require"
)

const labStream = "logs-events"

func labPipelineConfig(t *testing.T, token string) string {
	t.Helper()
	endpoint := createHTTPSEndpoint(t, slugify("sink", token))
	pipeline := &model.ForwardingPipeline{
		Slug:            types.StringValue(slugify("route", token)),
		SourceSlug:      types.StringValue(labStream),
		DestinationSlug: endpoint.Slug,
		ZoneSlugs:       zoneSlugSet(t, testLabZoneSlug),
	}
	return renderForwardingPipelineResource(t, "lab", pipeline, endpoint)
}

// Promote after the release runner confirms the lab stream and connector lifecycle.
func testRelayPipeline(t *testing.T) {
	t.Helper()
	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
		PreCheck: func() {
			require.NoError(t, requireRelayEnvironment())
			result, err := testClient(t).GetStream(t.Context(), &rpc.GetStreamRequest{Ref: &relay.TelemetryStreamRef{Slug: labStream}})
			require.NoError(t, err)
			status := result.GetStream().GetStatus()
			require.Equal(t, relay.TelemetryStreamState_TELEMETRY_STREAM_STATE_ACTIVE, status.GetState())
			zones := status.GetZonesActive()
			require.Len(t, zones, 1, "release acceptance requires a lab-only stream")
			require.Equal(t, testLabZoneSlug, strings.ToLower(zones[0].GetZoneSlug()))
			require.Len(t, zones[0].GetClusters(), 1, "expected a single lab cluster")
		},
		CheckDestroy: checkDestroyed(t),
		Steps: []resource.TestStep{
			createStreamDataSourceTestStep(t, streamDataSourceTestStep{TestName: "lab stream", DataSourceName: "lab", Slug: labStream}),
			{Config: labPipelineConfig(t, testToken(t)), ConfigStateChecks: []statecheck.StateCheck{
				statecheck.ExpectKnownValue(pipelineResourceName+".lab", tfjsonpath.New("state"), knownvalue.StringExact(relay.ForwardingPipelineState_FORWARDING_PIPELINE_STATE_ACTIVE.String())),
			}},
		},
	})
}

// Promote after the release runner confirms encrypted credential rotation and rename.
func testRelayCredentials(t *testing.T) {
	t.Helper()
	slug := slugify("https", testToken(t))
	endpoint := createHTTPSEndpoint(t, slug)
	endpoint.Credentials = &model.HTTPSCredentials{BasicAuth: &model.BasicAuthCredentials{Username: types.StringValue("test"), Password: types.StringValue("fixture")}}
	endpoint.CredentialsVersion = types.Int64Value(1)
	var initial time.Time
	create := createHTTPSEndpointTestStep(t, httpsEndpointTestStep{
		TestName:     "store credentials",
		ResourceName: "auth",
		Model:        endpoint,
		ExtraChecks:  []statecheck.StateCheck{captureCredentialsUpdatedAt(t, slug, &initial)},
	})
	rotated := with(endpoint, func(e *model.ForwardingEndpointHTTPS) {
		e.DisplayName = types.StringValue("Renamed endpoint")
		e.CredentialsVersion = types.Int64Value(2)
		e.Credentials = &model.HTTPSCredentials{BasicAuth: &model.BasicAuthCredentials{Username: types.StringValue("test"), Password: types.StringValue("rotated")}}
	})
	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
		PreCheck:                 func() { require.NoError(t, requireRelayEnvironment()) },
		CheckDestroy:             checkDestroyed(t),
		Steps: []resource.TestStep{create, createHTTPSEndpointTestStep(t, httpsEndpointTestStep{
			TestName:     "rename and rotate",
			ResourceName: "auth",
			Model:        rotated,
			ExtraChecks:  []statecheck.StateCheck{expectCredentialsUpdatedAt(t, slug, &initial, true)},
		})},
	})
}

// Promote after the release runner confirms S3 record creation with fixture keys.
func testRelayS3(t *testing.T) {
	t.Helper()
	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
		PreCheck:                 func() { require.NoError(t, requireRelayEnvironment()) },
		CheckDestroy:             checkDestroyed(t),
		Steps: []resource.TestStep{createS3EndpointTestStep(t, s3EndpointTestStep{
			TestName:     "store S3 credentials",
			ResourceName: "sink",
			Model:        createS3Endpoint(t, slugify("s3", testToken(t))),
		})},
	})
}
