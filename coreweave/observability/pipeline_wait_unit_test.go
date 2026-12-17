package observability

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"buf.build/gen/go/coreweave/telemetry-relay/connectrpc/go/v2/coreweave/telemetryrelay/svc/cluster/v1beta1/clusterv1beta1connect"
	rpc "buf.build/gen/go/coreweave/telemetry-relay/protocolbuffers/go/coreweave/telemetryrelay/svc/cluster/v1beta1"
	relay "buf.build/gen/go/coreweave/telemetry-relay/protocolbuffers/go/coreweave/telemetryrelay/types/v1beta1"
	"connectrpc.com/connect/v2"
	"github.com/coreweave/terraform-provider-coreweave/coreweave"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

type pipelineReader struct {
	clusterv1beta1connect.TelemetryRelayServiceClient
	results []*relay.ForwardingPipeline
}

func (r *pipelineReader) GetPipeline(context.Context, *rpc.GetPipelineRequest) (*rpc.GetPipelineResponse, error) {
	if len(r.results) == 0 {
		return nil, connect.NewError(connect.CodeNotFound, "pipeline missing")
	}
	result := r.results[0]
	if len(r.results) > 1 {
		r.results = r.results[1:]
	}
	return &rpc.GetPipelineResponse{Pipeline: result}, nil
}

func TestPipelineReconciliation(t *testing.T) {
	t.Parallel()
	const (
		active      = relay.ForwardingPipelineState_FORWARDING_PIPELINE_STATE_ACTIVE
		pending     = relay.ForwardingPipelineState_FORWARDING_PIPELINE_STATE_PENDING
		stopped     = relay.ForwardingPipelineState_FORWARDING_PIPELINE_STATE_STOPPED
		unspecified = relay.ForwardingPipelineState_FORWARDING_PIPELINE_STATE_UNSPECIFIED
	)
	want := &relay.ForwardingPipeline{Ref: &relay.ForwardingPipelineRef{Slug: "route"}, Spec: &relay.ForwardingPipelineSpec{Enabled: true, ZoneSlugs: []string{"east", "west"}}}
	observed := func(state relay.ForwardingPipelineState, nanos int32) *relay.ForwardingPipeline {
		p := proto.CloneOf(want)
		p.Spec.ZoneSlugs = []string{"WEST", "east"}
		p.Status = &relay.ForwardingPipelineStatus{State: state, UpdatedAt: &timestamppb.Timestamp{Seconds: 1, Nanos: nanos}}
		return p
	}
	changed := observed(active, 2)
	changed.Spec.Enabled = false
	missing := observed(active, 2)
	missing.Status.UpdatedAt = nil
	for _, tc := range []struct {
		name       string
		results    []*relay.ForwardingPipeline
		diagnostic string
	}{
		{"deleted", nil, "pipeline missing"},
		{"concurrent change", []*relay.ForwardingPipeline{changed}, "concurrent changes"},
		{"no status write", []*relay.ForwardingPipeline{observed(active, 1)}, "no newer status"},
		{"missing timestamp", []*relay.ForwardingPipeline{missing}, "no newer status"},
		{"pending after update", []*relay.ForwardingPipeline{observed(pending, 2)}, "FORWARDING_PIPELINE_STATE_PENDING"},
		{"pending after create", []*relay.ForwardingPipeline{observed(pending, 2)}, "FORWARDING_PIPELINE_STATE_PENDING"},
		{"fresh pending then active", []*relay.ForwardingPipeline{observed(pending, 2), observed(active, 3)}, ""},
		{"unexpected stopped", []*relay.ForwardingPipeline{observed(stopped, 2)}, "STOPPED"},
		{"unexpected unspecified", []*relay.ForwardingPipeline{observed(unspecified, 2)}, "UNSPECIFIED"},
		// A coalesced endpoint workflow can publish the same row as a successful update.
		{"newer active without a generation", []*relay.ForwardingPipeline{observed(active, 2)}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
				defer cancel()
				client := &coreweave.Client{TelemetryRelayServiceClient: &pipelineReader{results: tc.results}}
				written := &timestamppb.Timestamp{Seconds: 1, Nanos: 1}
				if tc.name == "pending after create" {
					written = nil
				}
				got, diags := awaitPipelineActive(ctx, client, want, written)
				if tc.diagnostic == "" {
					require.False(t, diags.HasError(), "%v", diags)
				} else {
					require.True(t, diags.HasError())
					require.Contains(t, diags.Errors()[0].Detail(), tc.diagnostic)
				}
				if len(tc.results) > 0 {
					require.Same(t, tc.results[len(tc.results)-1], got)
				}
			})
		})
	}
}
