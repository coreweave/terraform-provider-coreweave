package inference

import (
	"context"
	"testing"
	"time"

	v1connect "buf.build/gen/go/coreweave/inference/connectrpc/go/v2/coreweave/inference/v1alpha1/inferencev1alpha1connect"
	v1 "buf.build/gen/go/coreweave/inference/protocolbuffers/go/coreweave/inference/v1alpha1"
	"connectrpc.com/connect/v2"
	"github.com/coreweave/terraform-provider-coreweave/coreweave"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"google.golang.org/protobuf/types/known/timestamppb"
)

const testReplicaPageTwo = "page-2"

type replicaPagesClient struct {
	v1connect.HotLoadServiceClient
	pages  []*v1.ListHotLoadReplicasResponse
	tokens []string
	failAt int
}

func (c *replicaPagesClient) ListHotLoadReplicas(_ context.Context, req *v1.ListHotLoadReplicasRequest) (*v1.ListHotLoadReplicasResponse, error) {
	c.tokens = append(c.tokens, req.GetPageToken())
	if req.GetHotLoadId() != "11111111-1111-4111-8111-111111111111" || req.GetMaxPageSize() != 100 {
		panic("incorrect replica request")
	}
	if c.failAt == len(c.tokens) {
		return nil, connect.NewError(connect.CodeUnavailable, "unavailable")
	}
	return c.pages[len(c.tokens)-1], nil
}

func TestHotLoadReplicasRead(t *testing.T) {
	t.Parallel()
	timestamp := timestamppb.New(time.Unix(1, 0))
	ready := &v1.HotLoadReplicaStatus{Name: "replica-1", Zone: testParametersZoneWest, State: v1.HotLoadReplicaStatus_READY, CurrentSnapshotIdentity: "checkpoint-2", TransitionedAt: timestamp, StartedAt: timestamp, FinishedAt: timestamp, UpdatedAt: timestamp}
	failed := &v1.HotLoadReplicaStatus{Name: "replica-2", Zone: testParametersZoneWest, State: v1.HotLoadReplicaStatus_ERROR, ErrorReason: "download failed"}
	for name, tc := range map[string]struct {
		pages   []*v1.ListHotLoadReplicasResponse
		failAt  int
		wantErr bool
		count   int
		calls   int
	}{
		testParametersEmptyCase: {pages: []*v1.ListHotLoadReplicasResponse{{}}, calls: 1},
		"one page":              {pages: []*v1.ListHotLoadReplicasResponse{{Replicas: []*v1.HotLoadReplicaStatus{ready}}}, count: 1, calls: 1},
		"pagination":            {pages: []*v1.ListHotLoadReplicasResponse{{Replicas: []*v1.HotLoadReplicaStatus{ready}, NextPageToken: testReplicaPageTwo}, {Replicas: []*v1.HotLoadReplicaStatus{failed}}}, count: 2, calls: 2},
		"later page error":      {pages: []*v1.ListHotLoadReplicasResponse{{Replicas: []*v1.HotLoadReplicaStatus{ready}, NextPageToken: testReplicaPageTwo}}, failAt: 2, wantErr: true, calls: 2},
		"repeated token":        {pages: []*v1.ListHotLoadReplicasResponse{{NextPageToken: testReplicaPageTwo}, {NextPageToken: testReplicaPageTwo}}, wantErr: true, calls: 2},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := &replicaPagesClient{pages: tc.pages, failAt: tc.failAt}
			d := &InferenceHotLoadReplicasDataSource{client: &coreweave.InferenceClient{HotLoadServiceClient: c}}
			var sr datasource.SchemaResponse
			d.Schema(t.Context(), datasource.SchemaRequest{}, &sr)
			typ := sr.Schema.Type().TerraformType(t.Context()).(tftypes.Object)
			raw := tftypes.NewValue(typ, map[string]tftypes.Value{"hot_load_id": tftypes.NewValue(tftypes.String, "11111111-1111-4111-8111-111111111111"), "replicas": tftypes.NewValue(typ.AttributeTypes["replicas"], nil)})
			req := datasource.ReadRequest{Config: tfsdk.Config{Raw: raw, Schema: sr.Schema}}
			resp := datasource.ReadResponse{State: tfsdk.State{Schema: sr.Schema}}
			d.Read(t.Context(), req, &resp)
			if resp.Diagnostics.HasError() != tc.wantErr {
				t.Fatalf("diagnostics=%v", resp.Diagnostics)
			}
			if len(c.tokens) != tc.calls {
				t.Fatalf("calls=%v", c.tokens)
			}
			if tc.calls > 1 && c.tokens[1] != testReplicaPageTwo {
				t.Fatalf("pagination token lost: %v", c.tokens)
			}
			if tc.wantErr {
				return
			}
			var state InferenceHotLoadReplicasDataSourceModel
			if diags := resp.State.Get(t.Context(), &state); diags.HasError() {
				t.Fatal(diags)
			}
			if len(state.Replicas) != tc.count {
				t.Fatalf("replicas=%v", state.Replicas)
			}
			if tc.count > 0 {
				r := state.Replicas[0]
				if r.Name.ValueString() != ready.Name || r.Zone.ValueString() != ready.Zone || r.CurrentSnapshotIdentity.ValueString() != ready.CurrentSnapshotIdentity || r.State.ValueString() != "READY" || r.UpdatedAt.ValueString() != "1970-01-01T00:00:01Z" || r.StartedAt.IsNull() || r.FinishedAt.IsNull() || r.TransitionedAt.IsNull() {
					t.Fatalf("replica fields lost: %+v", r)
				}
			}
			if tc.count > 1 {
				r := state.Replicas[1]
				if r.ErrorReason.ValueString() != failed.ErrorReason || !r.StartedAt.IsNull() || !r.FinishedAt.IsNull() {
					t.Fatalf("error or missing timestamps lost: %+v", r)
				}
			}
		})
	}
}
