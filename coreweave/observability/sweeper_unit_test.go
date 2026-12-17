package observability_test

import (
	"testing"
	"time"

	relay "buf.build/gen/go/coreweave/telemetry-relay/protocolbuffers/go/coreweave/telemetryrelay/types/v1beta1"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/timestamppb"
)

const youngSlug = "young"

func TestRelayEndpointSweep(t *testing.T) {
	s := startRelay(t)
	t.Setenv("TEST_ACC_SWEEP_MIN_AGE", "2h")
	old := timestamppb.New(time.Now().Add(-3 * time.Hour))
	for _, name := range []string{"old", youngSlug, "missing", "referenced", "unrelated"} {
		slug := slugify(name, "abcdef")
		created := old
		switch name {
		case youngSlug:
			created = timestamppb.Now()
		case "missing":
			created = nil
		case "unrelated":
			slug = AcceptanceTestPrefix + "other"
		case "referenced":
			s.pipelines["retained"] = &relay.ForwardingPipeline{Spec: &relay.ForwardingPipelineSpec{Destination: &relay.ForwardingEndpointRef{Slug: slug}}}
		}
		spec := &relay.ForwardingEndpointSpec{}
		spec.SetHttps(&relay.HTTPSConfig{})
		s.endpoints[slug] = &relay.ForwardingEndpoint{Ref: &relay.ForwardingEndpointRef{Slug: slug}, Spec: spec, Status: &relay.ForwardingEndpointStatus{CreatedAt: created}}
	}
	sweep := typedEndpointSweeper(relay.ForwardingEndpointSpec_Https_case.String())
	t.Setenv("SWEEP_DRY_RUN", "true")
	require.NoError(t, sweep("US-LAB-01A"))
	require.Len(t, s.endpoints, 5)
	t.Setenv("SWEEP_DRY_RUN", "false")
	require.NoError(t, sweep("US-LAB-01A"))
	require.Len(t, s.endpoints, 4)
	require.NotContains(t, s.endpoints, slugify("old", "abcdef"))
}

func TestRelayPipelineSweep(t *testing.T) {
	s := startRelay(t)
	t.Setenv("TEST_ACC_SWEEP_MIN_AGE", "2h")
	for _, name := range []string{"one", "two", youngSlug, "global"} {
		slug := slugify(name, "abcdef")
		created := timestamppb.New(time.Now().Add(-3 * time.Hour))
		zones := []string{testLabZoneSlug}
		if name == youngSlug {
			created = timestamppb.Now()
		}
		if name == "global" {
			zones = nil
		}
		s.pipelines[slug] = &relay.ForwardingPipeline{Ref: &relay.ForwardingPipelineRef{Slug: slug}, Spec: &relay.ForwardingPipelineSpec{ZoneSlugs: zones}, Status: &relay.ForwardingPipelineStatus{CreatedAt: created}}
	}
	sweep := relaySweeper(sweepPipelines)
	t.Setenv("SWEEP_DRY_RUN", "true")
	require.NoError(t, sweep(testLabZoneSlug))
	require.Len(t, s.pipelines, 4)
	t.Setenv("SWEEP_DRY_RUN", "false")
	require.NoError(t, sweep(testLabZoneSlug))
	require.Len(t, s.pipelines, 2)
	require.Contains(t, s.pipelines, slugify(youngSlug, "abcdef"))
	require.Contains(t, s.pipelines, slugify("global", "abcdef"))
	require.Equal(t, []string{"delete", "get", "delete", "get"}, s.pipelineCalls)
}
