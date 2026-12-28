package inference

import (
	"context"
	"fmt"

	v1 "buf.build/gen/go/coreweave/inference/protocolbuffers/go/coreweave/inference/v1alpha1"
	"github.com/coreweave/terraform-provider-coreweave/coreweave"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var _ datasource.DataSource = &InferenceHotLoadReplicasDataSource{}

func NewInferenceHotLoadReplicasDataSource() datasource.DataSource {
	return &InferenceHotLoadReplicasDataSource{}
}

type InferenceHotLoadReplicasDataSource struct{ client *coreweave.InferenceClient }
type InferenceHotLoadReplicasDataSourceModel struct {
	HotLoadID types.String          `tfsdk:"hot_load_id"`
	Replicas  []HotLoadReplicaModel `tfsdk:"replicas"`
}
type HotLoadReplicaModel struct {
	Name                    types.String `tfsdk:"name"`
	Zone                    types.String `tfsdk:"zone"`
	CurrentSnapshotIdentity types.String `tfsdk:"current_snapshot_identity"`
	State                   types.String `tfsdk:"state"`
	ErrorReason             types.String `tfsdk:"error_reason"`
	TransitionedAt          types.String `tfsdk:"transitioned_at"`
	StartedAt               types.String `tfsdk:"started_at"`
	FinishedAt              types.String `tfsdk:"finished_at"`
	UpdatedAt               types.String `tfsdk:"updated_at"`
}

func (d *InferenceHotLoadReplicasDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_inference_hot_load_replicas"
}
func (d *InferenceHotLoadReplicasDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{MarkdownDescription: "Retrieve per-replica checkpoint transition status for an inference hot-load. All pages are fetched automatically. Status is a snapshot at refresh time.", Attributes: map[string]schema.Attribute{
		"hot_load_id": schema.StringAttribute{Required: true, MarkdownDescription: "UUID of the hot-load operation.", Validators: []validator.String{stringvalidator.RegexMatches(claimUUIDPattern, "must be a UUID")}},
		"replicas": schema.ListNestedAttribute{Computed: true, MarkdownDescription: "Replica status, ordered by zone and replica name.", NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
			"name":                      schema.StringAttribute{Computed: true, MarkdownDescription: "Replica name."},
			"zone":                      schema.StringAttribute{Computed: true, MarkdownDescription: "Zone where the replica runs."},
			"current_snapshot_identity": schema.StringAttribute{Computed: true, MarkdownDescription: "Snapshot identity currently served by this replica."},
			"state":                     schema.StringAttribute{Computed: true, MarkdownDescription: "Transition state: `REPLICA_STATE_UNSPECIFIED`, `PENDING_UPDATE`, `UPDATING`, `READY`, or `ERROR`."},
			"error_reason":              schema.StringAttribute{Computed: true, MarkdownDescription: "Reason for an error state, or an empty string."},
			"transitioned_at":           schema.StringAttribute{Computed: true, MarkdownDescription: "Last state transition in RFC3339, or null."},
			"started_at":                schema.StringAttribute{Computed: true, MarkdownDescription: "Transition start in RFC3339, or null while pending."},
			"finished_at":               schema.StringAttribute{Computed: true, MarkdownDescription: "Terminal transition time in RFC3339, or null."},
			"updated_at":                schema.StringAttribute{Computed: true, MarkdownDescription: "Last replica status update in RFC3339, or null."},
		}}},
	}}
}
func (d *InferenceHotLoadReplicasDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	client, ok := req.ProviderData.(*coreweave.Client)
	if !ok {
		resp.Diagnostics.AddError("Unexpected Data Source Configure Type", fmt.Sprintf("Expected *coreweave.Client, got: %T. Please report this issue to the provider developers.", req.ProviderData))
		return
	}
	d.client = client.Inference
}
func (d *InferenceHotLoadReplicasDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var data InferenceHotLoadReplicasDataSourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}
	data.Replicas = make([]HotLoadReplicaModel, 0)
	request := &v1.ListHotLoadReplicasRequest{HotLoadId: data.HotLoadID.ValueString(), MaxPageSize: 100}
	seen := map[string]bool{"": true}
	for {
		page, err := d.client.ListHotLoadReplicas(ctx, request)
		if err != nil {
			coreweave.HandleAPIError(ctx, err, &resp.Diagnostics)
			return
		}
		for _, r := range page.GetReplicas() {
			data.Replicas = append(data.Replicas, HotLoadReplicaModel{
				Name: types.StringValue(r.GetName()), Zone: types.StringValue(r.GetZone()), CurrentSnapshotIdentity: types.StringValue(r.GetCurrentSnapshotIdentity()), State: types.StringValue(r.GetState().String()), ErrorReason: types.StringValue(r.GetErrorReason()),
				TransitionedAt: hotLoadTimestamp(r.GetTransitionedAt()), StartedAt: hotLoadTimestamp(r.GetStartedAt()), FinishedAt: hotLoadTimestamp(r.GetFinishedAt()), UpdatedAt: hotLoadTimestamp(r.GetUpdatedAt()),
			})
		}
		token := page.GetNextPageToken()
		if token == "" {
			break
		}
		if seen[token] {
			resp.Diagnostics.AddError("Invalid pagination response", "The inference API returned a repeated page token while listing hot-load replicas.")
			return
		}
		seen[token] = true
		request.PageToken = token
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}
