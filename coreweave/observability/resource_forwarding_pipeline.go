package observability

import (
	"context"
	"fmt"
	"strings"
	"time"

	clusterv1beta1 "buf.build/gen/go/coreweave/telemetry-relay/protocolbuffers/go/coreweave/telemetryrelay/svc/cluster/v1beta1"
	typesv1beta1 "buf.build/gen/go/coreweave/telemetry-relay/protocolbuffers/go/coreweave/telemetryrelay/types/v1beta1"
	"buf.build/go/protovalidate"
	"github.com/coreweave/terraform-provider-coreweave/coreweave"
	"github.com/coreweave/terraform-provider-coreweave/coreweave/observability/internal/model"
	"github.com/coreweave/terraform-provider-coreweave/internal/coretf"
	"github.com/hashicorp/terraform-plugin-framework-timeouts/resource/timeouts"
	"github.com/hashicorp/terraform-plugin-framework-timetypes/timetypes"
	"github.com/hashicorp/terraform-plugin-framework-validators/setvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/setplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/retry"
	"google.golang.org/protobuf/types/known/timestamppb"
)

const (
	pipelineTimeout = 10 * time.Minute
)

var (
	_ resource.ResourceWithConfigure      = &ResourceForwardingPipeline{}
	_ resource.ResourceWithValidateConfig = &ResourceForwardingPipeline{}
	_ resource.ResourceWithImportState    = &ResourceForwardingPipeline{}
)

func NewForwardingPipelineResource() resource.Resource {
	return &ResourceForwardingPipeline{}
}

type ResourceForwardingPipeline struct {
	coretf.CoreResource
}

func validateEnabled(enabled types.Bool, diags *diag.Diagnostics) {
	if !enabled.IsNull() && !enabled.IsUnknown() && !enabled.ValueBool() {
		diags.AddAttributeError(path.Root("enabled"), "Invalid pipeline setting", "Setting enabled to false cannot stop forwarding and can prevent endpoint updates from reaching connectors. Omit enabled or set it to true. Destroy the pipeline to stop forwarding.")
	}
}

// ValidateConfig implements resource.ResourceWithValidateConfig.
func (r *ResourceForwardingPipeline) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var enabled types.Bool
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("enabled"), &enabled)...)
	validateEnabled(enabled, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	// Covers unknown elements too: zone_slugs = [var.zone] is a known set that
	// ElementsAs cannot convert.
	if !req.Config.Raw.IsFullyKnown() {
		return
	}

	var data model.ForwardingPipeline
	resp.Diagnostics.Append(req.Config.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	msg, diags := data.ToMsg(ctx)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	if err := protovalidate.Validate(msg); err != nil {
		resp.Diagnostics.AddError("Validation Error", err.Error())
	}
}

func (r *ResourceForwardingPipeline) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("slug"), req, resp)
}

func (r *ResourceForwardingPipeline) Metadata(ctx context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_observability_telemetry_relay_pipeline"
}

func (r *ResourceForwardingPipeline) Schema(ctx context.Context, req resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "CoreWeave Telemetry Relay forwarding pipeline. Connects a telemetry stream to a forwarding endpoint." + relaySlugNotes +
			"\n\nApply endpoint changes separately and check connector health before updating the pipeline. The API can combine overlapping updates. A newer active status cannot prove which configuration was applied. If the update times out, inspect the connectors even if the next plan shows no changes.",
		Attributes: map[string]schema.Attribute{
			// Ref fields
			"slug": schema.StringAttribute{
				MarkdownDescription: "The slug of the forwarding pipeline. Used as a unique identifier. Must be 3-65 characters, start with an alphanumeric character, and contain only alphanumeric characters and hyphens.",
				Required:            true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
				Validators: []validator.String{
					stringvalidator.LengthBetween(slugMinLength, pipelineSlugMaxLength),
					stringvalidator.RegexMatches(slugPattern, slugPatternDetail),
				},
			},

			// Spec fields.
			//
			// source_slug and destination_slug carry no RequiresReplace:
			// UpdatePipeline accepts both, so repointing happens in place.
			// Forcing replacement would tear the pipeline down and leave a window
			// with no forwarding at all.
			// Both carry the referenced ref's own slug constraints, not the
			// pipeline's: a source names a TelemetryStreamRef and a destination a
			// ForwardingEndpointRef, and both cap at 32 rather than the
			// pipeline's 65.
			"source_slug": schema.StringAttribute{
				MarkdownDescription: "The slug of the telemetry stream to forward. Changing it repoints the pipeline in place.",
				Required:            true,
				Validators: []validator.String{
					stringvalidator.LengthBetween(slugMinLength, streamSlugMaxLength),
					stringvalidator.RegexMatches(slugPattern, slugPatternDetail),
				},
			},
			"destination_slug": schema.StringAttribute{
				MarkdownDescription: "The slug of the forwarding endpoint to send data to. Changing it repoints the pipeline in place.",
				Required:            true,
				Validators: []validator.String{
					stringvalidator.LengthBetween(slugMinLength, endpointSlugMaxLength),
					stringvalidator.RegexMatches(slugPattern, slugPatternDetail),
				},
			},
			"enabled": schema.BoolAttribute{
				MarkdownDescription: "Defaults to true. The API uses this flag when propagating endpoint changes. Setting it to false does not stop forwarding and is rejected. Destroy the pipeline to stop forwarding.",
				Optional:            true, Computed: true, Default: booldefault.StaticBool(true),
			},
			"zone_slugs": schema.SetAttribute{
				MarkdownDescription: "Restricts the pipeline to these zones. Omit to use every zone with an active cluster registration for the organization. " +
					"Immutable: `UpdatePipeline` rejects any change, so editing this replaces the pipeline.",
				Optional:    true,
				ElementType: types.StringType,
				PlanModifiers: []planmodifier.Set{
					// The proto marks zone_slugs OPTIONAL and IMMUTABLE, and
					// UpdatePipeline hard-rejects a change, so this is mandatory
					// rather than a preference.
					setplanmodifier.RequiresReplace(),
				},
				Validators: []validator.Set{
					// An explicit empty set would mean "no zones" to a reader but
					// "all zones" to the server, and would read back as null — a
					// permanent diff. Make the user omit the attribute instead.
					setvalidator.SizeAtLeast(1),
					setvalidator.ValueStringsAre(
						stringvalidator.LengthBetween(1, zoneSlugMaxLength),
						// The server canonicalises to lowercase, so an uppercase slug
						// in config would never match what comes back.
						stringvalidator.RegexMatches(lowercaseZonePat, "must be lowercase; the API canonicalises zone slugs and an uppercase value would produce a permanent diff"),
					),
				},
			},

			// Status fields. No state_code: it is the proto enum ordinal, it
			// duplicates `state`, and publishing it would commit us to the enum
			// numbering.
			//
			// zones_active is deliberately absent. The proto has it, but
			// db2pb.Pipeline never populates it, so shipping it would advertise a
			// permanently empty list — "zero connectors" on a healthy pipeline.
			// Adding it once the server fills it in is additive.
			"created_at": schema.StringAttribute{
				MarkdownDescription: "The time the forwarding pipeline was created.",
				Computed:            true,
				CustomType:          timetypes.RFC3339Type{},
				PlanModifiers: []planmodifier.String{
					// Fixed for the life of the pipeline, unlike the status
					// attributes below.
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"updated_at": schema.StringAttribute{
				MarkdownDescription: "The time the forwarding pipeline was last updated.",
				Computed:            true,
				CustomType:          timetypes.RFC3339Type{},
			},
			// state and state_message move server-side independently of config —
			// a connector can fail at any time — so pinning them to state would
			// make the plan assert something it cannot know.
			"state": schema.StringAttribute{
				MarkdownDescription: fmt.Sprintf("The current state of the forwarding pipeline. One of: %s. "+
					"`FORWARDING_PIPELINE_STATE_STOPPED` is reserved. Setting `enabled` does not pause a connector.",
					coreweave.EnumMarkdownValues(typesv1beta1.ForwardingPipelineState_name, true)),
				Computed: true,
			},
			"state_message": schema.StringAttribute{
				MarkdownDescription: "Additional context about the current state, most useful when `state` is `FORWARDING_PIPELINE_STATE_ERROR`.",
				Computed:            true,
			},
			"timeouts": timeouts.Attributes(ctx, timeouts.Opts{
				Create: true,
				Update: true,
				Delete: true,
			}),
		},
	}
}

func (r *ResourceForwardingPipeline) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var data model.ForwardingPipeline

	resp.Diagnostics.Append(req.Plan.Get(ctx, &data)...)
	validateEnabled(data.Enabled, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	timeout, diags := data.Timeouts.Create(ctx, pipelineTimeout)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	pipelineMsg, diags := data.ToMsg(ctx)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	_, err := r.Client.GetPipeline(ctx, &clusterv1beta1.GetPipelineRequest{Ref: pipelineMsg.GetRef()})
	checkCreateSlug(ctx, "pipeline", pipelineMsg.GetRef().GetSlug(), err, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	createResp, err := r.Client.CreatePipeline(ctx, &clusterv1beta1.CreatePipelineRequest{
		Ref:  pipelineMsg.GetRef(),
		Spec: pipelineMsg.GetSpec(),
	})
	if err != nil {
		coreweave.HandleAPIError(ctx, err, &resp.Diagnostics)
		return
	}

	if !matchesPipeline(pipelineMsg, createResp.GetPipeline()) {
		slugCollision("pipeline", pipelineMsg.GetRef().GetSlug(), &resp.Diagnostics)
		return
	}
	// Save state before polling. The pipeline exists the moment CreatePipeline
	// returns; without this, a poll failure orphans it and the next apply fails
	// AlreadyExists.
	resp.Diagnostics.Append(data.Set(ctx, createResp.GetPipeline())...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	pipeline, diags := awaitPipelineActive(ctx, r.Client, pipelineMsg, nil)
	r.recordPipelineOutcome(ctx, &data, pipeline, diags, &resp.State, &resp.Diagnostics)
}

// recordPipelineOutcome writes the last observed pipeline into state and then
// surfaces any polling diagnostics.
//
// A pipeline that reaches ERROR because one of N connectors failed must fail
// the apply: the status attributes are computed-only, so a later drift from
// ACTIVE to ERROR cannot produce a plan, and a "successful" apply would hide
// the failure until someone noticed missing data. But the state write has to
// come first — state_message is the only explanation of what broke, and
// returning without it throws that away.
func (r *ResourceForwardingPipeline) recordPipelineOutcome(
	ctx context.Context,
	data *model.ForwardingPipeline,
	pipeline *typesv1beta1.ForwardingPipeline,
	pollDiags diag.Diagnostics,
	state *tfsdk.State,
	diagnostics *diag.Diagnostics,
) {
	if pipeline != nil {
		// Keep the failure detail in state so the user can read state_message.
		// Only write state if the model converted cleanly: a failed Set leaves
		// data half-populated, and persisting that loses the prior state too.
		setDiags := data.Set(ctx, pipeline)
		diagnostics.Append(setDiags...)
		if !setDiags.HasError() {
			diagnostics.Append(state.Set(ctx, data)...)
		}
	}

	diagnostics.Append(pollDiags...)
}

func (r *ResourceForwardingPipeline) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var data model.ForwardingPipeline

	resp.Diagnostics.Append(req.State.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	timeout, diags := data.Timeouts.Delete(ctx, pipelineTimeout)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	ref := data.ToRef()

	if err := deletePipelineAndWait(ctx, r.Client, ref); err != nil {
		coreweave.HandleAPIError(ctx, err, &resp.Diagnostics)
		return
	}
	resp.State.RemoveResource(ctx)
}

func deletePipelineAndWait(ctx context.Context, client *coreweave.Client, ref *typesv1beta1.ForwardingPipelineRef) error {
	if _, err := client.DeletePipeline(ctx, &clusterv1beta1.DeletePipelineRequest{Ref: ref}); err != nil {
		if coreweave.IsNotFoundError(err) {
			return nil
		}
		return err
	}
	// Poll until the pipeline is fully deleted. Every live state is Pending for
	// the same reason as the endpoint delete: we are waiting for the record to
	// disappear. Listing only PENDING meant deleting an ACTIVE pipeline — the
	// normal case — could fail on the first poll with "unexpected state".
	pollConf := retry.StateChangeConf{
		Pending: []string{
			typesv1beta1.ForwardingPipelineState_FORWARDING_PIPELINE_STATE_UNSPECIFIED.String(),
			typesv1beta1.ForwardingPipelineState_FORWARDING_PIPELINE_STATE_PENDING.String(),
			typesv1beta1.ForwardingPipelineState_FORWARDING_PIPELINE_STATE_ACTIVE.String(),
			typesv1beta1.ForwardingPipelineState_FORWARDING_PIPELINE_STATE_ERROR.String(),
			typesv1beta1.ForwardingPipelineState_FORWARDING_PIPELINE_STATE_STOPPED.String(),
		},
		Target: []string{},
		Refresh: func() (any, string, error) {
			result, err := client.GetPipeline(ctx, &clusterv1beta1.GetPipelineRequest{
				Ref: ref,
			})
			if err != nil {
				if coreweave.IsNotFoundError(err) {
					return nil, "", nil
				}
				return nil, typesv1beta1.ForwardingPipelineState_FORWARDING_PIPELINE_STATE_UNSPECIFIED.String(), err
			}
			pipeline := result.Pipeline
			// Getters, not field access: Status may be only partially populated.
			return pipeline, pipeline.GetStatus().GetState().String(), nil
		},
		Timeout: coretf.PollTimeout(ctx, pipelineTimeout),
	}

	_, err := pollConf.WaitForStateContext(ctx)
	return err
}

func (r *ResourceForwardingPipeline) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var data model.ForwardingPipeline
	resp.Diagnostics.Append(req.State.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	ref := &typesv1beta1.ForwardingPipelineRef{Slug: data.Slug.ValueString()}
	getResp, err := r.Client.GetPipeline(ctx, &clusterv1beta1.GetPipelineRequest{
		Ref: ref,
	})
	if err != nil {
		// Deleted out of band: drop it from state so the next plan re-creates
		// it, rather than reporting an error the user cannot act on.
		if coreweave.IsNotFoundError(err) {
			resp.State.RemoveResource(ctx)
			return
		}
		coreweave.HandleAPIError(ctx, err, &resp.Diagnostics)
		return
	}

	resp.Diagnostics.Append(data.Set(ctx, getResp.GetPipeline())...)
	if resp.Diagnostics.HasError() {
		return
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (r *ResourceForwardingPipeline) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var data model.ForwardingPipeline
	resp.Diagnostics.Append(req.Plan.Get(ctx, &data)...)
	validateEnabled(data.Enabled, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	timeout, diags := data.Timeouts.Update(ctx, pipelineTimeout)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	pipelineMsg, diags := data.ToMsg(ctx)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	updateResp, err := r.Client.UpdatePipeline(ctx, &clusterv1beta1.UpdatePipelineRequest{
		Ref:  pipelineMsg.GetRef(),
		Spec: pipelineMsg.GetSpec(),
	})
	if err != nil {
		coreweave.HandleAPIError(ctx, err, &resp.Diagnostics)
		return
	}

	if !matchesPipeline(pipelineMsg, updateResp.GetPipeline()) {
		pipelineChanged(&resp.Diagnostics, pipelineMsg.GetRef().GetSlug())
		return
	}

	// Save state before polling so a poll failure doesn't leave state
	// describing the pre-update pipeline.
	resp.Diagnostics.Append(data.Set(ctx, updateResp.GetPipeline())...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// The spec write advances updated_at but carries the previous connector
	// state. Use the original timestamp because Terraform state loses subseconds.
	written := updateResp.GetPipeline().GetStatus().GetUpdatedAt()
	if written.CheckValid() != nil {
		resp.Diagnostics.AddError("Missing pipeline update timestamp", "The API accepted the update without a valid updated_at. Check the pipeline status before retrying.")
		return
	}
	pipeline, pollDiags := awaitPipelineActive(ctx, r.Client, pipelineMsg, written)
	r.recordPipelineOutcome(ctx, &data, pipeline, pollDiags, &resp.State, &resp.Diagnostics)
}

func pipelineChanged(diagnostics *diag.Diagnostics, slug string) {
	diagnostics.AddError("Pipeline changed during reconciliation", fmt.Sprintf("The API returned a different configuration for pipeline %q. Check for concurrent changes.", slug))
}

func matchesPipeline(want, got *typesv1beta1.ForwardingPipeline) bool {
	a, b := want.GetSpec(), got.GetSpec()
	if want.GetRef().GetSlug() != got.GetRef().GetSlug() || a.GetEnabled() != b.GetEnabled() ||
		a.GetSource().GetSlug() != b.GetSource().GetSlug() || a.GetDestination().GetSlug() != b.GetDestination().GetSlug() {
		return false
	}
	zones := make(map[string]bool, len(a.GetZoneSlugs()))
	for _, zone := range a.GetZoneSlugs() {
		zones[strings.ToLower(zone)] = true
	}
	for _, zone := range b.GetZoneSlugs() {
		key := strings.ToLower(zone)
		if !zones[key] {
			return false
		}
		delete(zones, key)
	}
	return len(zones) == 0
}

// Poll synchronously so cancellation cannot race the last observation saved to state.
// A later status write is the best available signal. The API has no generation ID.
func awaitPipelineActive(ctx context.Context, client *coreweave.Client, want *typesv1beta1.ForwardingPipeline, written *timestamppb.Timestamp) (*typesv1beta1.ForwardingPipeline, diag.Diagnostics) {
	var diagnostics diag.Diagnostics
	var last *typesv1beta1.ForwardingPipeline
	slug := want.GetRef().GetSlug()
	fresh := written == nil
	delay := time.Second
	for {
		result, err := client.GetPipeline(ctx, &clusterv1beta1.GetPipelineRequest{Ref: want.GetRef()})
		if err != nil {
			if ctx.Err() != nil {
				break
			}
			coreweave.HandleAPIError(ctx, err, &diagnostics)
			return last, diagnostics
		}
		pipeline := result.GetPipeline()
		if pipeline.GetRef().GetSlug() == slug {
			last = pipeline
		}
		if !matchesPipeline(want, pipeline) {
			pipelineChanged(&diagnostics, slug)
			return last, diagnostics
		}
		status := pipeline.GetStatus()
		updated := status.GetUpdatedAt()
		fresh = written == nil || (updated.CheckValid() == nil && updated.AsTime().After(written.AsTime()))
		if fresh {
			switch {
			case status.GetState() == typesv1beta1.ForwardingPipelineState_FORWARDING_PIPELINE_STATE_ACTIVE:
				return last, diagnostics
			case status.GetState() == typesv1beta1.ForwardingPipelineState_FORWARDING_PIPELINE_STATE_PENDING:
			// Continue waiting for a terminal state.
			default:
				diagnostics.AddError("Pipeline did not become active", fmt.Sprintf("Pipeline %q entered state %s: %s", slug, status.GetState(), pipelineStateMessage(status)))
				return last, diagnostics
			}
		}
		select {
		case <-ctx.Done():
		case <-time.After(delay):
			delay = min(2*delay, 10*time.Second)
			continue
		}
		break
	}
	if !fresh {
		diagnostics.AddError("Pipeline reconciliation not confirmed", fmt.Sprintf("The API accepted the update to %q but no newer status was observed before polling ended (%v). Check the connectors. A subsequent plan may show no changes.", slug, ctx.Err()))
	} else {
		status := last.GetStatus()
		diagnostics.AddError("Pipeline did not become active", fmt.Sprintf("Stopped waiting for pipeline %q (%v). Last state %s. %s", slug, ctx.Err(), status.GetState(), pipelineStateMessage(status)))
	}
	return last, diagnostics
}

// pipelineStateMessage returns the server's explanation for the current state,
// or a placeholder when it supplied none.
func pipelineStateMessage(status *typesv1beta1.ForwardingPipelineStatus) string {
	if msg := status.GetStateMessage(); msg != "" {
		return msg
	}
	return "no state_message was returned by the API"
}
