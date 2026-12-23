package inference

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	inferencev1 "buf.build/gen/go/coreweave/inference/protocolbuffers/go/coreweave/inference/v1alpha1"
	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/setvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/listplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/objectdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/objectplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-log/tflog"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/retry"

	"github.com/coreweave/terraform-provider-coreweave/coreweave"
)

const (
	// Non-capturing groups throughout: the pattern is only used with
	// MatchString, so captures would be needless bookkeeping.
	semverNumericIdentifier = `(?:0|[1-9][0-9]*)`

	// A pre-release identifier is either:
	//   - a numeric identifier with no leading zeroes, or
	//   - an alphanumeric/hyphen identifier containing at least one non-digit
	semverPrereleaseIdentifier = `(?:0|[1-9][0-9]*|[0-9]*[a-zA-Z-][0-9a-zA-Z-]*)`

	// Build metadata identifiers may be numeric and may have leading zeroes.
	semverBuildIdentifier = `[0-9a-zA-Z-]+`
)

var (
	_ resource.Resource                   = &InferenceDeploymentResource{}
	_ resource.ResourceWithImportState    = &InferenceDeploymentResource{}
	_ resource.ResourceWithModifyPlan     = &InferenceDeploymentResource{}
	_ resource.ResourceWithValidateConfig = &InferenceDeploymentResource{}

	hostnamePattern = regexp.MustCompile(`^[a-zA-Z0-9]([a-zA-Z0-9\-]{0,61}[a-zA-Z0-9])?$`)
	semverPattern   = regexp.MustCompile(
		`^` +
			semverNumericIdentifier + `\.` +
			semverNumericIdentifier + `\.` +
			semverNumericIdentifier +
			`(?:-` + semverPrereleaseIdentifier +
			`(?:\.` + semverPrereleaseIdentifier + `)*)?` +
			`(?:\+` + semverBuildIdentifier +
			`(?:\.` + semverBuildIdentifier + `)*)?` +
			`$`,
	)

	conditionAttrTypes = map[string]attr.Type{
		"type":             types.StringType,
		"status":           types.StringType,
		"last_update_time": types.StringType,
		"zone":             types.StringType,
		"reason":           types.StringType,
		"message":          types.StringType,
	}

	errDeploymentFailed = errors.New("inference deployment entered a failed state")
)

const (
	conditionTypeResourcesApplied = "ResourcesApplied"

	// Create and Update wait on this synthetic state so applies return once resources
	// are applied rather than blocking on model pulls or rollout readiness.
	resourcesAppliedState = "RESOURCES_APPLIED"

	// deletedState is a synthetic target returned when the API reports NotFound, since
	// the inference proto has no STATUS_DELETED enum value.
	// TODO: follow up with the managed inference team to add STATUS_DELETED to the proto
	// so deletion can be polled deterministically via status rather than CodeNotFound.
	deletedState = "NOT_FOUND"
)

// resourcesApplied reports whether the deployment's ResourcesApplied condition
// is True — the completion signal for create/update. Readiness is left for the
// user to poll via the API so Terraform runs don't block on model pulls/rollouts.
func resourcesApplied(d *inferencev1.Deployment) bool {
	for _, c := range d.GetStatus().GetConditions() {
		if c.GetType() == conditionTypeResourcesApplied {
			return c.GetStatus() == inferencev1.Condition_STATUS_TRUE
		}
	}
	return false
}

// resourcesAppliedRefresh polls a deployment for a StateChangeConf keyed on the
// ResourcesApplied condition. A terminal ERROR/FAILED status (which covers a
// failed apply) returns errDeploymentFailed.
func (r *InferenceDeploymentResource) resourcesAppliedRefresh(ctx context.Context, deploymentID string) retry.StateRefreshFunc {
	return func() (interface{}, string, error) {
		getResp, err := r.client.GetDeployment(ctx, &inferencev1.GetDeploymentRequest{
			Id: deploymentID,
		})
		if err != nil {
			tflog.Error(ctx, "failed to poll deployment", map[string]interface{}{"error": err.Error()})
			return nil, inferencev1.Status_STATUS_UNSPECIFIED.String(), err
		}
		d := getResp.Deployment
		status := d.GetStatus().GetStatus()
		if status == inferencev1.Status_STATUS_ERROR || status == inferencev1.Status_STATUS_FAILED {
			return d, status.String(), errDeploymentFailed
		}
		if resourcesApplied(d) {
			return d, resourcesAppliedState, nil
		}
		return d, status.String(), nil
	}
}

// deletedRefresh polls a deployment during Delete, reporting deletedState once the
// API returns NotFound and the live status otherwise.
func (r *InferenceDeploymentResource) deletedRefresh(ctx context.Context, deploymentID string) retry.StateRefreshFunc {
	return func() (interface{}, string, error) {
		getResp, err := r.client.GetDeployment(ctx, &inferencev1.GetDeploymentRequest{
			Id: deploymentID,
		})
		if err != nil {
			if coreweave.IsNotFoundError(err) {
				return struct{}{}, deletedState, nil
			}
			tflog.Error(ctx, "failed to poll deployment deletion", map[string]interface{}{"error": err.Error()})
			return nil, inferencev1.Status_STATUS_UNSPECIFIED.String(), err
		}
		d := getResp.Deployment
		return d, d.GetStatus().GetStatus().String(), nil
	}
}

// conditionsListFromStatus converts proto status conditions into the Terraform
// list value shared by all inference resources.
func conditionsListFromStatus(conds []*inferencev1.Condition) (types.List, diag.Diagnostics) {
	var diagnostics diag.Diagnostics
	condVals := make([]attr.Value, len(conds))
	for i, c := range conds {
		lastUpdate := ""
		if c.GetLastUpdateTime() != nil {
			lastUpdate = c.GetLastUpdateTime().AsTime().Format(time.RFC3339)
		}
		condObj, diags := types.ObjectValue(conditionAttrTypes, map[string]attr.Value{
			"type":             types.StringValue(c.GetType()),
			"status":           types.StringValue(c.GetStatus().String()),
			"last_update_time": types.StringValue(lastUpdate),
			"zone":             types.StringValue(c.GetZone()),
			"reason":           types.StringValue(c.GetReason()),
			"message":          types.StringValue(c.GetMessage()),
		})
		diagnostics.Append(diags...)
		condVals[i] = condObj
	}
	condList, diags := types.ListValue(types.ObjectType{AttrTypes: conditionAttrTypes}, condVals)
	diagnostics.Append(diags...)
	return condList, diagnostics
}

func NewInferenceDeploymentResource() resource.Resource {
	return &InferenceDeploymentResource{}
}

type InferenceDeploymentResource struct {
	client *coreweave.InferenceClient
}

// Nested model types.

type RuntimeModel struct {
	Engine       types.String `tfsdk:"engine"`
	Version      types.String `tfsdk:"version"`
	EngineConfig types.Map    `tfsdk:"engine_config"`
	EngineEnv    types.Map    `tfsdk:"engine_env"`
}

type ResourcesModel struct {
	InstanceType types.String `tfsdk:"instance_type"`
	GpuCount     types.Int64  `tfsdk:"gpu_count"`
}

type DeploymentModelConfig struct {
	Name   types.String `tfsdk:"name"`
	Bucket types.String `tfsdk:"bucket"`
	Path   types.String `tfsdk:"path"`
}

type AutoscalingModel struct {
	Claims          types.List  `tfsdk:"claims"`
	Min             types.Int64 `tfsdk:"min"`
	Max             types.Int64 `tfsdk:"max"`
	Priority        types.Int64 `tfsdk:"priority"`
	CapacityClasses types.List  `tfsdk:"capacity_classes"`
	Concurrency     types.Int64 `tfsdk:"concurrency"`
}

type TrafficModel struct {
	Weight types.Int64 `tfsdk:"weight"`
}

type DeploymentHotLoadModel struct {
	Bucket         types.String `tfsdk:"bucket"`
	PathPrefix     types.String `tfsdk:"path_prefix"`
	TransitionMode types.String `tfsdk:"transition_mode"`
}

type PDPoolAutoscalingModel struct {
	CapacityClasses types.List  `tfsdk:"capacity_classes"`
	Claims          types.List  `tfsdk:"claims"`
	Min             types.Int64 `tfsdk:"min"`
	Max             types.Int64 `tfsdk:"max"`
	Concurrency     types.Int64 `tfsdk:"concurrency"`
}

type DeploymentPDModel struct {
	PrefillResources   *ResourcesModel         `tfsdk:"prefill_resources"`
	PrefillAutoscaling *PDPoolAutoscalingModel `tfsdk:"prefill_autoscaling"`
}

type ConditionModel struct {
	Zone           types.String `tfsdk:"zone"`
	Type           types.String `tfsdk:"type"`
	Status         types.String `tfsdk:"status"`
	LastUpdateTime types.String `tfsdk:"last_update_time"`
	Reason         types.String `tfsdk:"reason"`
	Message        types.String `tfsdk:"message"`
}

// InferenceDeploymentResourceModel is the top-level Terraform state model.
type InferenceDeploymentResourceModel struct {
	// Computed
	SpecRevision    types.Int64  `tfsdk:"spec_revision"`
	RolloutRevision types.Int64  `tfsdk:"rollout_revision"`
	ID              types.String `tfsdk:"id"`
	OrganizationID  types.String `tfsdk:"organization_id"`
	Status          types.String `tfsdk:"status"`
	CreatedAt       types.String `tfsdk:"created_at"`
	UpdatedAt       types.String `tfsdk:"updated_at"`
	Conditions      types.List   `tfsdk:"conditions"`
	// Required / Optional
	Name        types.String            `tfsdk:"name"`
	GatewayIds  types.Set               `tfsdk:"gateway_ids"`
	Disabled    types.Bool              `tfsdk:"disabled"`
	Runtime     *RuntimeModel           `tfsdk:"runtime"`
	Resources   *ResourcesModel         `tfsdk:"resources"`
	Model       *DeploymentModelConfig  `tfsdk:"model"`
	Autoscaling *AutoscalingModel       `tfsdk:"autoscaling"`
	Traffic     *TrafficModel           `tfsdk:"traffic"`
	HotLoad     *DeploymentHotLoadModel `tfsdk:"hot_load"`
	PD          *DeploymentPDModel      `tfsdk:"pd"`
	Egress      *DeploymentEgressModel  `tfsdk:"egress"`
}

func (r *InferenceDeploymentResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_inference_deployment"
}

func (r *InferenceDeploymentResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Create and manage [CoreWeave Managed Inference](https://docs.coreweave.com/products/inference) deployments. See the [getting started walkthrough](https://docs.coreweave.com/products/inference/getting-started) for the gateway-to-deployment flow.",
		Attributes: map[string]schema.Attribute{
			"spec_revision":    schema.Int64Attribute{Computed: true, MarkdownDescription: "Monotonically increasing revision of the semantic deployment specification."},
			"rollout_revision": schema.Int64Attribute{Computed: true, MarkdownDescription: "Specification revision of the last customer change that permits a workload rollout; starts at one."},
			"id": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "The unique identifier of the deployment.",
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"organization_id": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "The organization ID that owns the deployment.",
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"status": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "The current status of the deployment. See the [Inference API overview](https://docs.coreweave.com/products/inference/reference/api-overview) for status values. Creation and updates return once resources are applied rather than once the deployment is serving, so the status may not be ready immediately. Poll the API for live readiness.",
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"created_at": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "RFC3339 timestamp of when the deployment was created.",
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"updated_at": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "RFC3339 timestamp of when the deployment was last updated.",
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"conditions": schema.ListNestedAttribute{
				Computed:            true,
				MarkdownDescription: "Detailed status conditions for the deployment.",
				PlanModifiers:       []planmodifier.List{listplanmodifier.UseStateForUnknown()},
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"type": schema.StringAttribute{
							Computed:            true,
							MarkdownDescription: "The condition type (e.g. `Ready`, `Progressing`).",
						},
						"status": schema.StringAttribute{
							Computed:            true,
							MarkdownDescription: "The condition status (`True`, `False`, or `Unknown`).",
						},
						"zone": schema.StringAttribute{Computed: true, MarkdownDescription: "Zone associated with this condition; empty for conditions that apply globally."},
						"last_update_time": schema.StringAttribute{
							Computed:            true,
							MarkdownDescription: "RFC3339 timestamp of the last condition transition.",
						},
						"reason": schema.StringAttribute{
							Computed:            true,
							MarkdownDescription: "A short, machine-readable reason for the condition's last transition.",
						},
						"message": schema.StringAttribute{
							Computed:            true,
							MarkdownDescription: "A human-readable message about the condition's last transition.",
						},
					},
				},
			},
			"name": schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "The name of the deployment. Must be a valid hostname label.",
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
				Validators: []validator.String{
					stringvalidator.RegexMatches(hostnamePattern, "must be a valid hostname label"),
				},
			},
			"gateway_ids": schema.SetAttribute{
				ElementType:         types.StringType,
				Required:            true,
				MarkdownDescription: "The [gateway](https://docs.coreweave.com/products/inference/gateways) IDs to associate the deployment with. At least one is required.",
				Validators: []validator.Set{
					setvalidator.SizeAtLeast(1),
					setvalidator.ValueStringsAre(stringvalidator.LengthAtLeast(1)),
				},
			},
			"disabled": schema.BoolAttribute{
				Optional:            true,
				Computed:            true,
				MarkdownDescription: "Whether the deployment is disabled.",
				Default:             booldefault.StaticBool(false),
			},
			"hot_load": schema.SingleNestedAttribute{
				Optional:            true,
				MarkdownDescription: "Checkpoint hot-loading configuration. Immutable after creation; adding, changing or removing it replaces the deployment.",
				PlanModifiers:       []planmodifier.Object{objectplanmodifier.RequiresReplace()},
				Attributes: map[string]schema.Attribute{
					"bucket": schema.StringAttribute{Required: true, MarkdownDescription: "CoreWeave Object Storage bucket holding checkpoint snapshots.", Validators: []validator.String{stringvalidator.RegexMatches(hostnamePattern, "must be a valid bucket label")}},
					"path_prefix": schema.StringAttribute{
						Optional: true, Computed: true, Default: stringdefault.StaticString(""),
						MarkdownDescription: "Path prefix holding snapshots. Defaults to an empty string (bucket root). The snapshot identity is appended to this prefix.",
						Validators:          []validator.String{hotLoadPathValidator{}},
					},
					"transition_mode": schema.StringAttribute{Required: true, MarkdownDescription: "Request transition mode during checkpoint swaps. Use TRANSITION_MODE_ASYNC.", Validators: []validator.String{stringvalidator.OneOf("TRANSITION_MODE_ASYNC")}},
				},
			},
			"runtime": schema.SingleNestedAttribute{
				Required:            true,
				MarkdownDescription: "[Runtime](https://docs.coreweave.com/products/inference/models) selection and configuration.",
				Attributes: map[string]schema.Attribute{
					"engine": schema.StringAttribute{
						Required:            true,
						MarkdownDescription: "The inference engine to use.",
					},
					"version": schema.StringAttribute{
						Optional:            true,
						Computed:            true,
						MarkdownDescription: "The version of the engine. If not set, defaults to the latest available version. Must follow semver format (e.g. `1.2.3`).",
						PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
						Validators: []validator.String{
							stringvalidator.RegexMatches(semverPattern, "must be a semver string, e.g. 1.2.3"),
						},
					},
					"engine_config": schema.MapAttribute{
						ElementType:         types.StringType,
						Optional:            true,
						MarkdownDescription: "Engine-specific configuration key/value pairs.",
					},
					"engine_env": schema.MapAttribute{
						ElementType:         types.StringType,
						Optional:            true,
						MarkdownDescription: "Engine-specific environment variables to inject into the model runtime container. Variable names must come from the selected engine version's server-side allow list, exposed by `data.coreweave_inference_deployment_parameters.<name>.runtime_engine_options[<engine>].versions[<version>].env_options`; unsupported names are rejected by the API.",
					},
				},
			},
			"resources": schema.SingleNestedAttribute{
				Required:            true,
				MarkdownDescription: "[GPU resource](https://docs.coreweave.com/products/inference/models) configuration for the deployment.",
				Attributes: map[string]schema.Attribute{
					"instance_type": schema.StringAttribute{
						Required:            true,
						MarkdownDescription: "The instance type to use.",
					},
					"gpu_count": schema.Int64Attribute{
						Required:            true,
						MarkdownDescription: "Number of GPUs per instance. Must be one of: 1, 2, 4, 8, 16, 32, 64. Values above 16 require an enabled organization.",
						Validators: []validator.Int64{
							int64validator.OneOf(1, 2, 4, 8, 16, 32, 64),
						},
					},
				},
			},
			"model": schema.SingleNestedAttribute{
				Required:            true,
				MarkdownDescription: "[Model](https://docs.coreweave.com/products/inference/models) configuration.",
				Attributes: map[string]schema.Attribute{
					"name": schema.StringAttribute{
						Required:            true,
						MarkdownDescription: "The model name used in API requests (e.g. the `/models` endpoint). Length must be 4-63 characters.",
						Validators: []validator.String{
							stringvalidator.LengthBetween(4, 63),
						},
					},
					"bucket": schema.StringAttribute{
						Required:            true,
						MarkdownDescription: "The CAIOS bucket the model is stored in. The inference service account must have [bucket access](https://docs.coreweave.com/products/inference/models#grant-inference-access-to-your-bucket).",
						Validators: []validator.String{
							stringvalidator.RegexMatches(hostnamePattern, "must be a valid hostname"),
						},
					},
					"path": schema.StringAttribute{
						Required:            true,
						MarkdownDescription: "The CAIOS path to the model and its configuration files.",
					},
				},
			},
			"autoscaling": schema.SingleNestedAttribute{
				Required:            true,
				MarkdownDescription: "[Autoscaling](https://docs.coreweave.com/products/inference/scaling) configuration.",
				Attributes: map[string]schema.Attribute{
					"min": schema.Int64Attribute{
						Required:            true,
						MarkdownDescription: "Minimum number of instances. Must be ≥1.",
						Validators: []validator.Int64{
							int64validator.AtLeast(1),
						},
					},
					"max": schema.Int64Attribute{
						Required:            true,
						MarkdownDescription: "Maximum number of instances. Must be ≥1.",
						Validators: []validator.Int64{
							int64validator.AtLeast(1),
						},
					},
					"priority": schema.Int64Attribute{
						Optional:            true,
						MarkdownDescription: "Priority for cross-deployment scaling, from 1 to 100. Omit or set to 0 to leave unset. Higher values win when there is contention.",
						Validators: []validator.Int64{
							int64validator.Between(0, 100),
						},
					},
					"claims":           capacityClaimsAttribute(),
					"capacity_classes": capacityClassesAttribute(),
					"concurrency": schema.Int64Attribute{
						Optional:            true,
						MarkdownDescription: "Concurrency per instance target (≥1). Controls latency vs throughput tradeoffs.",
						Validators: []validator.Int64{
							int64validator.AtLeast(1),
						},
					},
				},
			},
			"egress": deploymentEgressAttribute(),
			"pd": schema.SingleNestedAttribute{
				Optional:            true,
				MarkdownDescription: "Prefill/decode disaggregation. When set, `resources` and `autoscaling` configure the decode pool and this object configures the prefill pool. Requires the `dynamo-vllm` engine and an organization enabled for prefill/decode disaggregation. Adding, changing or removing it updates the deployment in place.",
				Attributes: map[string]schema.Attribute{
					"prefill_resources": schema.SingleNestedAttribute{
						Required:            true,
						MarkdownDescription: "GPU resource configuration for the prefill pool.",
						Attributes: map[string]schema.Attribute{
							"instance_type": schema.StringAttribute{
								Required:            true,
								MarkdownDescription: "The instance type to use for prefill workers.",
								Validators: []validator.String{
									stringvalidator.LengthAtLeast(1),
								},
							},
							"gpu_count": schema.Int64Attribute{
								Required:            true,
								MarkdownDescription: "Number of GPUs per prefill instance. Must be one of: 1, 2, 4, 8, 16, 32, 64. Values above 16 require an enabled organization.",
								Validators: []validator.Int64{
									int64validator.OneOf(1, 2, 4, 8, 16, 32, 64),
								},
							},
						},
					},
					"prefill_autoscaling": schema.SingleNestedAttribute{
						Required:            true,
						MarkdownDescription: "Autoscaling configuration for the prefill pool. The deployment-wide `autoscaling.priority` applies to both pools. Set capacity classes and claims independently for each pool; omitted prefill settings use API defaults.",
						Attributes: map[string]schema.Attribute{
							"capacity_classes": capacityClassesAttribute(),
							"claims":           capacityClaimsAttribute(),
							"min": schema.Int64Attribute{
								Required:            true,
								MarkdownDescription: "Minimum number of prefill instances. Must be ≥1.",
								Validators: []validator.Int64{
									int64validator.AtLeast(1),
								},
							},
							"max": schema.Int64Attribute{
								Required:            true,
								MarkdownDescription: "Maximum number of prefill instances. Must be ≥1.",
								Validators: []validator.Int64{
									int64validator.AtLeast(1),
								},
							},
							"concurrency": schema.Int64Attribute{
								Optional:            true,
								MarkdownDescription: "Concurrency per prefill instance target (≥1).",
								Validators: []validator.Int64{
									int64validator.AtLeast(1),
								},
							},
						},
					},
				},
			},
			"traffic": schema.SingleNestedAttribute{
				Optional:            true,
				Computed:            true,
				MarkdownDescription: "Traffic configuration. Omit to accept the API default (weight 0, which normalizes to 100% when no other deployment shares the model name). After apply, `weight` is populated from the API.",
				Default: objectdefault.StaticValue(types.ObjectValueMust(map[string]attr.Type{
					"weight": types.Int64Type,
				}, map[string]attr.Value{
					"weight": types.Int64Value(0),
				})),
				Attributes: map[string]schema.Attribute{
					"weight": schema.Int64Attribute{
						Optional:            true,
						Computed:            true,
						MarkdownDescription: "Traffic weight (0-1000). Values are normalized into percentages across deployments with the same model name.",
						PlanModifiers: []planmodifier.Int64{
							int64planmodifier.UseStateForUnknown(),
						},
						Validators: []validator.Int64{
							int64validator.Between(0, 1000),
						},
					},
				},
			},
		},
	}
}

func (r *InferenceDeploymentResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}

	client, ok := req.ProviderData.(*coreweave.Client)
	if !ok {
		resp.Diagnostics.AddError(
			"Unexpected Resource Configure Type",
			fmt.Sprintf("Expected *coreweave.Client, got: %T. Please report this issue to the provider developers.", req.ProviderData),
		)
		return
	}

	r.client = client.Inference
}

// ModifyPlan validates runtime.engine against the engines the API server
// currently advertises, instead of a hardcoded list that can drift from the
// platform's runtime-engines source of truth. The available engines are the
// keys of RuntimeParameters.RuntimeEngineOptions returned by GetDeploymentParameters
// — the same data the coreweave_inference_deployment_parameters data source
// exposes. Adding an engine server-side thus makes it usable here with no
// provider release.
func (r *InferenceDeploymentResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	// No planned config on destroy — nothing to validate.
	if req.Plan.Raw.IsNull() {
		return
	}
	// `terraform validate` and other offline phases run before Configure; the
	// API-backed check is simply skipped when no client is available.
	if r.client == nil {
		return
	}

	var engine types.String
	resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, path.Root("runtime").AtName("engine"), &engine)...)
	if resp.Diagnostics.HasError() {
		return
	}
	// Unknown (interpolated) or null values can't be checked here; the API
	// enforces the final value on apply.
	if engine.IsUnknown() || engine.IsNull() {
		return
	}

	resp.Diagnostics.Append(r.validateEngineAvailable(ctx, engine.ValueString())...)
}

// validateEngineAvailable checks engine against the engines the API server
// advertises (the keys of DeploymentRuntimeParameters.RuntimeEngineOptions). It
// returns no diagnostics when the engine is advertised, or when the server
// advertises no engines at all — an unexpected empty response bypasses the
// check and lets the server be the authority on apply. An unadvertised engine
// yields an attribute error listing the sorted allowed values. Split out from
// ModifyPlan so it can be unit-tested with a stub GetDeploymentParameters
// rather than a live API.
func (r *InferenceDeploymentResource) validateEngineAvailable(ctx context.Context, engine string) diag.Diagnostics {
	var diags diag.Diagnostics

	paramsResp, err := r.client.GetDeploymentParameters(ctx, &inferencev1.GetDeploymentParametersRequest{})
	if err != nil {
		coreweave.HandleAPIError(ctx, err, &diags)
		return diags
	}

	engineOptions := paramsResp.GetRuntimeParameters().GetRuntimeEngineOptions()
	if len(engineOptions) == 0 {
		return diags
	}

	engines := make([]string, 0, len(engineOptions))
	for e := range engineOptions {
		if e == engine {
			return diags
		}
		engines = append(engines, e)
	}
	sort.Strings(engines)

	diags.AddAttributeError(
		path.Root("runtime").AtName("engine"),
		"Invalid inference engine",
		fmt.Sprintf("engine %q is not available; must be one of: %s", engine, strings.Join(engines, ", ")),
	)
	return diags
}

func (r *InferenceDeploymentResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var engine types.String
	var pd types.Object
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("runtime").AtName("engine"), &engine)...)
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("pd"), &pd)...)
	if resp.Diagnostics.HasError() || engine.IsUnknown() || engine.IsNull() || pd.IsNull() || pd.IsUnknown() {
		return
	}
	if engine.ValueString() != "dynamo-vllm" {
		resp.Diagnostics.AddAttributeError(path.Root("pd"), "Unsupported engine for pd", fmt.Sprintf("pd requires runtime.engine = \"dynamo-vllm\", got %q.", engine.ValueString()))
	}
}

func (r *InferenceDeploymentResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var data InferenceDeploymentResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	createReq, diags := toCreateRequest(ctx, &data)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	createResp, err := r.client.CreateDeployment(ctx, createReq)
	if err != nil {
		coreweave.HandleAPIError(ctx, err, &resp.Diagnostics)
		return
	}

	// Save initial state before polling so the resource is tracked even if polling fails.
	resp.Diagnostics.Append(setFromDeployment(&data, createResp.Deployment, false)...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	deploymentID := createResp.Deployment.GetSpec().GetId()

	conf := retry.StateChangeConf{
		Pending: []string{
			inferencev1.Status_STATUS_CREATING.String(),
			inferencev1.Status_STATUS_UNSPECIFIED.String(),
		},
		Target:     []string{resourcesAppliedState},
		Refresh:    r.resourcesAppliedRefresh(ctx, deploymentID),
		Timeout:    45 * time.Minute,
		MinTimeout: 5 * time.Second,
	}

	raw, err := conf.WaitForStateContext(ctx)
	if err != nil && !errors.Is(err, errDeploymentFailed) {
		coreweave.HandleAPIError(ctx, err, &resp.Diagnostics)
		return
	}

	d, ok := raw.(*inferencev1.Deployment)
	if !ok {
		resp.Diagnostics.AddError("Unexpected polling result type", "Expected *inferencev1.Deployment. Please report this issue to the provider developers.")
		return
	}

	if d.GetStatus().GetStatus() == inferencev1.Status_STATUS_ERROR ||
		d.GetStatus().GetStatus() == inferencev1.Status_STATUS_FAILED {
		resp.Diagnostics.AddError("Deployment creation failed",
			fmt.Sprintf("Deployment entered status %s. You must destroy and recreate this resource.", d.GetStatus().GetStatus().String()))
		return
	}

	resp.Diagnostics.Append(setFromDeployment(&data, d, false)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (r *InferenceDeploymentResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var data InferenceDeploymentResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	getResp, err := r.client.GetDeployment(ctx, &inferencev1.GetDeploymentRequest{
		Id: data.ID.ValueString(),
	})
	if err != nil {
		if coreweave.IsNotFoundError(err) {
			resp.State.RemoveResource(ctx)
			return
		}
		coreweave.HandleAPIError(ctx, err, &resp.Diagnostics)
		return
	}

	resp.Diagnostics.Append(setFromDeployment(&data, getResp.Deployment, false)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

// updateStateChangeConf waits for resources to be applied, just like Create.
// Serving readiness is asynchronous and must not hold the Terraform state lock.
func (r *InferenceDeploymentResource) updateStateChangeConf(
	ctx context.Context, deploymentID string,
) retry.StateChangeConf {
	return retry.StateChangeConf{
		Pending: []string{
			inferencev1.Status_STATUS_UPDATING.String(),
			inferencev1.Status_STATUS_CREATING.String(),
			inferencev1.Status_STATUS_UNSPECIFIED.String(),
			inferencev1.Status_STATUS_READY.String(),
		},
		Target:     []string{resourcesAppliedState},
		Refresh:    r.resourcesAppliedRefresh(ctx, deploymentID),
		Timeout:    20 * time.Minute,
		MinTimeout: 5 * time.Second,
	}
}

func (r *InferenceDeploymentResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var data InferenceDeploymentResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	updateReq, diags := toUpdateRequest(ctx, &data)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	updateResp, err := r.client.UpdateDeployment(ctx, updateReq)
	if err != nil {
		coreweave.HandleAPIError(ctx, err, &resp.Diagnostics)
		return
	}

	// Save intermediate state before polling so an in-flight update is not lost
	// if polling fails or times out.
	resp.Diagnostics.Append(setFromDeployment(&data, updateResp.Deployment, true)...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	deploymentID := updateResp.Deployment.GetSpec().GetId()

	conf := r.updateStateChangeConf(ctx, deploymentID)

	raw, err := conf.WaitForStateContext(ctx)
	if err != nil && !errors.Is(err, errDeploymentFailed) {
		coreweave.HandleAPIError(ctx, err, &resp.Diagnostics)
		return
	}

	d, ok := raw.(*inferencev1.Deployment)
	if !ok {
		resp.Diagnostics.AddError("Unexpected polling result type", "Expected *inferencev1.Deployment. Please report this issue to the provider developers.")
		return
	}

	if d.GetStatus().GetStatus() == inferencev1.Status_STATUS_ERROR ||
		d.GetStatus().GetStatus() == inferencev1.Status_STATUS_FAILED {
		resp.Diagnostics.AddError("Deployment update failed",
			fmt.Sprintf("Deployment entered status %s. Check the `conditions` attribute for details.", d.GetStatus().GetStatus().String()))
		return
	}

	resp.Diagnostics.Append(setFromDeployment(&data, d, true)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

// deleteStateChangeConf builds Delete's waiter. A deployment can be deleted from any live state,
// so every status — including the terminal STATUS_ERROR/STATUS_FAILED of a broken deployment the
// user is destroying — is tolerated as Pending; the sole Target is the synthetic NotFound state.
// Omitting a live status would make StateChangeConf reject the first poll as unexpected and fail
// an otherwise-valid destroy.
func (r *InferenceDeploymentResource) deleteStateChangeConf(ctx context.Context, deploymentID string) retry.StateChangeConf {
	return retry.StateChangeConf{
		Pending: []string{
			inferencev1.Status_STATUS_READY.String(),
			inferencev1.Status_STATUS_UPDATING.String(),
			inferencev1.Status_STATUS_CREATING.String(),
			inferencev1.Status_STATUS_DELETING.String(),
			inferencev1.Status_STATUS_ERROR.String(),
			inferencev1.Status_STATUS_FAILED.String(),
			inferencev1.Status_STATUS_UNSPECIFIED.String(),
		},
		Target:     []string{deletedState},
		Refresh:    r.deletedRefresh(ctx, deploymentID),
		Timeout:    20 * time.Minute,
		MinTimeout: 5 * time.Second,
	}
}

func (r *InferenceDeploymentResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var data InferenceDeploymentResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	deploymentID := data.ID.ValueString()

	_, err := r.client.DeleteDeployment(ctx, &inferencev1.DeleteDeploymentRequest{
		Id: deploymentID,
	})
	if err != nil {
		if coreweave.IsNotFoundError(err) {
			return
		}
		coreweave.HandleAPIError(ctx, err, &resp.Diagnostics)
		return
	}

	conf := r.deleteStateChangeConf(ctx, deploymentID)

	_, err = conf.WaitForStateContext(ctx)
	if err != nil {
		coreweave.HandleAPIError(ctx, err, &resp.Diagnostics)
		return
	}
}

func (r *InferenceDeploymentResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}

// --- Helpers ---

// deploymentFields holds the proto sub-messages shared between CreateDeploymentRequest
// and UpdateDeploymentRequest. Use buildDeploymentFields to populate it.
type deploymentFields struct {
	Name        string
	GatewayIds  []string
	Disabled    bool
	Runtime     *inferencev1.DeploymentRuntime
	Resources   *inferencev1.DeploymentResources
	Model       *inferencev1.DeploymentModel
	Autoscaling *inferencev1.DeploymentAutoscaling
	Traffic     *inferencev1.DeploymentTraffic
	HotLoad     *inferencev1.DeploymentHotLoad
	PD          *inferencev1.DeploymentPD
	Egress      *inferencev1.DeploymentEgress
}

// buildDeploymentFields extracts the fields common to both create and update requests
// from the Terraform resource model.
func buildDeploymentFields(ctx context.Context, m *InferenceDeploymentResourceModel) (deploymentFields, diag.Diagnostics) {
	var diagnostics diag.Diagnostics

	gwIds := []string{}
	diagnostics.Append(m.GatewayIds.ElementsAs(ctx, &gwIds, false)...)
	if diagnostics.HasError() {
		return deploymentFields{}, diagnostics
	}

	f := deploymentFields{
		Name:       m.Name.ValueString(),
		GatewayIds: gwIds,
		Disabled:   m.Disabled.ValueBool(),
		Runtime: &inferencev1.DeploymentRuntime{
			Engine: m.Runtime.Engine.ValueString(),
		},
		Resources: &inferencev1.DeploymentResources{
			InstanceType: m.Resources.InstanceType.ValueString(),
			GpuCount:     uint32(m.Resources.GpuCount.ValueInt64()), //nolint:gosec
		},
		Model: &inferencev1.DeploymentModel{
			Name:   m.Model.Name.ValueString(),
			Bucket: m.Model.Bucket.ValueString(),
			Path:   m.Model.Path.ValueString(),
		},
		Autoscaling: &inferencev1.DeploymentAutoscaling{
			Min: uint32(m.Autoscaling.Min.ValueInt64()), //nolint:gosec
			Max: uint32(m.Autoscaling.Max.ValueInt64()), //nolint:gosec
		},
		Traffic: &inferencev1.DeploymentTraffic{},
	}

	if m.Traffic != nil && !m.Traffic.Weight.IsNull() && !m.Traffic.Weight.IsUnknown() {
		f.Traffic.Weight = uint32(m.Traffic.Weight.ValueInt64()) //nolint:gosec
	}
	if m.HotLoad != nil {
		mode, ok := inferencev1.DeploymentHotLoad_TransitionMode_value[m.HotLoad.TransitionMode.ValueString()]
		if !ok || mode == 0 {
			diagnostics.AddError("Invalid hot_load transition_mode", "Use TRANSITION_MODE_ASYNC.")
			return deploymentFields{}, diagnostics
		}
		f.HotLoad = &inferencev1.DeploymentHotLoad{
			Bucket: m.HotLoad.Bucket.ValueString(), PathPrefix: m.HotLoad.PathPrefix.ValueString(),
			TransitionMode: inferencev1.DeploymentHotLoad_TransitionMode(mode),
		}
	}

	if !m.Runtime.Version.IsNull() && !m.Runtime.Version.IsUnknown() {
		f.Runtime.Version = m.Runtime.Version.ValueString()
	}
	if !m.Runtime.EngineConfig.IsNull() && !m.Runtime.EngineConfig.IsUnknown() {
		ec := map[string]string{}
		diagnostics.Append(m.Runtime.EngineConfig.ElementsAs(ctx, &ec, false)...)
		if diagnostics.HasError() {
			return deploymentFields{}, diagnostics
		}
		f.Runtime.EngineConfig = ec
	}
	if !m.Runtime.EngineEnv.IsNull() && !m.Runtime.EngineEnv.IsUnknown() {
		ee := map[string]string{}
		diagnostics.Append(m.Runtime.EngineEnv.ElementsAs(ctx, &ee, false)...)
		if diagnostics.HasError() {
			return deploymentFields{}, diagnostics
		}
		f.Runtime.EngineEnv = ee
	}
	if !m.Autoscaling.Priority.IsNull() && !m.Autoscaling.Priority.IsUnknown() {
		f.Autoscaling.Priority = uint32(m.Autoscaling.Priority.ValueInt64()) //nolint:gosec
	}
	if !m.Autoscaling.Concurrency.IsNull() && !m.Autoscaling.Concurrency.IsUnknown() {
		f.Autoscaling.Concurrency = uint32(m.Autoscaling.Concurrency.ValueInt64()) //nolint:gosec
	}
	classes, classDiags := capacityClassesToProto(ctx, m.Autoscaling.CapacityClasses)
	diagnostics.Append(classDiags...)
	f.Autoscaling.CapacityClasses = classes

	if !m.Autoscaling.Claims.IsNull() && !m.Autoscaling.Claims.IsUnknown() {
		diagnostics.Append(m.Autoscaling.Claims.ElementsAs(ctx, &f.Autoscaling.Claims, false)...)
	}
	var egressDiags diag.Diagnostics
	f.Egress, egressDiags = egressToProto(ctx, m.Egress)
	diagnostics.Append(egressDiags...)
	var pdDiags diag.Diagnostics
	f.PD, pdDiags = pdToProto(ctx, m.PD)
	diagnostics.Append(pdDiags...)
	return f, diagnostics
}

func pdToProto(ctx context.Context, m *DeploymentPDModel) (*inferencev1.DeploymentPD, diag.Diagnostics) {
	var diagnostics diag.Diagnostics
	if m == nil {
		return nil, diagnostics
	}
	pool := m.PrefillAutoscaling
	result := &inferencev1.DeploymentPD{
		PrefillResources: &inferencev1.DeploymentResources{
			InstanceType: m.PrefillResources.InstanceType.ValueString(),
			GpuCount:     uint32(m.PrefillResources.GpuCount.ValueInt64()), //nolint:gosec
		},
		// Like the decode pool, these values have only a lower bound, so values above
		// math.MaxUint32 wrap. An upper bound for both pools is a planned follow-up.
		PrefillAutoscaling: &inferencev1.DeploymentPDPoolAutoscaling{
			Min:         uint32(pool.Min.ValueInt64()),         //nolint:gosec
			Max:         uint32(pool.Max.ValueInt64()),         //nolint:gosec
			Concurrency: uint32(pool.Concurrency.ValueInt64()), //nolint:gosec
		},
	}
	classes, classDiags := capacityClassesToProto(ctx, pool.CapacityClasses)
	diagnostics.Append(classDiags...)
	result.PrefillAutoscaling.CapacityClasses = classes

	if !pool.Claims.IsNull() && !pool.Claims.IsUnknown() {
		diagnostics.Append(pool.Claims.ElementsAs(ctx, &result.PrefillAutoscaling.Claims, false)...)
	}
	return result, diagnostics
}

func toCreateRequest(ctx context.Context, m *InferenceDeploymentResourceModel) (*inferencev1.CreateDeploymentRequest, diag.Diagnostics) {
	f, diags := buildDeploymentFields(ctx, m)
	if diags.HasError() {
		return nil, diags
	}
	return &inferencev1.CreateDeploymentRequest{
		Name:        f.Name,
		GatewayIds:  f.GatewayIds,
		Disabled:    f.Disabled,
		Runtime:     f.Runtime,
		Resources:   f.Resources,
		Model:       f.Model,
		Autoscaling: f.Autoscaling,
		Traffic:     f.Traffic,
		HotLoad:     f.HotLoad,
		Pd:          f.PD,
		Egress:      f.Egress,
	}, diags
}

func toUpdateRequest(ctx context.Context, m *InferenceDeploymentResourceModel) (*inferencev1.UpdateDeploymentRequest, diag.Diagnostics) {
	f, diags := buildDeploymentFields(ctx, m)
	if diags.HasError() {
		return nil, diags
	}
	return &inferencev1.UpdateDeploymentRequest{
		Id:          m.ID.ValueString(),
		Name:        f.Name,
		GatewayIds:  f.GatewayIds,
		Disabled:    f.Disabled,
		Runtime:     f.Runtime,
		Resources:   f.Resources,
		Model:       f.Model,
		Autoscaling: f.Autoscaling,
		Traffic:     f.Traffic,
		HotLoad:     f.HotLoad,
		Pd:          f.PD,
		Egress:      f.Egress,
	}, diags
}

// ensureDeploymentNested initializes each required nested attribute on the model
// if it is nil, so the model arriving from an ID-only import state is safe to
// write into. Each initializer seeds optional inner fields as null so null
// preservation checks in setFromDeployment behave correctly on first import.
func ensureDeploymentNested(m *InferenceDeploymentResourceModel) {
	if m.Runtime == nil {
		m.Runtime = &RuntimeModel{
			Version:      types.StringNull(),
			EngineConfig: types.MapNull(types.StringType),
			EngineEnv:    types.MapNull(types.StringType),
		}
	}
	if m.Resources == nil {
		m.Resources = &ResourcesModel{}
	}
	if m.Model == nil {
		m.Model = &DeploymentModelConfig{}
	}
	if m.Autoscaling == nil {
		m.Autoscaling = &AutoscalingModel{
			Priority:        types.Int64Null(),
			Concurrency:     types.Int64Null(),
			CapacityClasses: types.ListNull(types.StringType),
		}
	}
	if m.Traffic == nil {
		m.Traffic = &TrafficModel{Weight: types.Int64Null()}
	}
}

func stringMapFromProtoPreservingNull(current types.Map, values map[string]string) (types.Map, diag.Diagnostics) {
	var diagnostics diag.Diagnostics

	if current.IsNull() && len(values) == 0 {
		return types.MapNull(types.StringType), diagnostics
	}

	mapVals := make(map[string]attr.Value, len(values))
	for k, v := range values {
		mapVals[k] = types.StringValue(v)
	}
	result, diags := types.MapValue(types.StringType, mapVals)
	diagnostics.Append(diags...)
	return result, diagnostics
}

func pdFromProto(pd *inferencev1.DeploymentPD, previous *DeploymentPDModel) (*DeploymentPDModel, diag.Diagnostics) {
	var diagnostics diag.Diagnostics
	if pd == nil {
		return nil, diagnostics
	}
	as := pd.GetPrefillAutoscaling()
	concurrency := types.Int64Null()
	if as.GetConcurrency() != 0 {
		concurrency = types.Int64Value(int64(as.GetConcurrency()))
	}
	currentClaims, currentClasses := types.ListNull(types.StringType), types.ListNull(types.StringType)
	if previous != nil && previous.PrefillAutoscaling != nil {
		currentClaims = previous.PrefillAutoscaling.Claims
		currentClasses = previous.PrefillAutoscaling.CapacityClasses
	}
	claims, diags := stringListPreservingNull(currentClaims, as.GetClaims())
	diagnostics.Append(diags...)
	var classes []string
	for _, c := range as.GetCapacityClasses() {
		classes = append(classes, c.String())
	}
	classList, diags := stringListPreservingNull(currentClasses, classes)
	diagnostics.Append(diags...)
	return &DeploymentPDModel{
		PrefillResources: &ResourcesModel{
			InstanceType: types.StringValue(pd.GetPrefillResources().GetInstanceType()),
			GpuCount:     types.Int64Value(int64(pd.GetPrefillResources().GetGpuCount())),
		},
		PrefillAutoscaling: &PDPoolAutoscalingModel{
			Min:             types.Int64Value(int64(as.GetMin())),
			Max:             types.Int64Value(int64(as.GetMax())),
			Concurrency:     concurrency,
			Claims:          claims,
			CapacityClasses: classList,
		},
	}, diagnostics
}

func setRuntimeFromDeployment(m *RuntimeModel, rt *inferencev1.DeploymentRuntime) (diagnostics diag.Diagnostics) {
	m.Engine = types.StringValue(rt.GetEngine())

	if (m.Version.IsNull() || m.Version.IsUnknown()) && rt.GetVersion() == "" {
		m.Version = types.StringNull()
	} else {
		m.Version = types.StringValue(rt.GetVersion())
	}

	engineConfig, diags := stringMapFromProtoPreservingNull(m.EngineConfig, rt.GetEngineConfig())
	diagnostics.Append(diags...)
	m.EngineConfig = engineConfig

	engineEnv, diags := stringMapFromProtoPreservingNull(m.EngineEnv, rt.GetEngineEnv())
	diagnostics.Append(diags...)
	m.EngineEnv = engineEnv

	return diagnostics
}

// setFromDeployment populates all fields on the model from a proto Deployment response.
// For Optional (non-Computed) fields, null is preserved when the plan/state was null and
// the API returns the default (zero/empty) value — matching the CKS pattern for optional
// fields. Computed fields are always populated from the API response.
//
// When preserveStatusFields is true, the observed status fields (status, updated_at,
// conditions) are left untouched on the model. These fields carry UseStateForUnknown plan
// modifiers, so during Update the plan holds their prior-state values; overwriting them with
// the fresh API response would violate Terraform's plan/apply consistency check. Read always
// refreshes them (preserveStatusFields=false).
func setFromDeployment(m *InferenceDeploymentResourceModel, d *inferencev1.Deployment, preserveStatusFields bool) (diagnostics diag.Diagnostics) {
	spec := d.GetSpec()
	status := d.GetStatus()

	// Initialize required nested attributes so setFromDeployment is safe when the
	// model arrives with nil pointers (e.g. from ImportStatePassthroughID).
	ensureDeploymentNested(m)

	m.ID = types.StringValue(spec.GetId())
	m.OrganizationID = types.StringValue(spec.GetOrganizationId())
	m.Name = types.StringValue(spec.GetName())
	m.Disabled = types.BoolValue(spec.GetDisabled())
	m.SpecRevision = types.Int64Value(status.GetSpecRevision())
	m.RolloutRevision = types.Int64Value(status.GetRolloutRevision())
	egress, egressDiags := egressFromProto(spec.GetEgress())
	diagnostics.Append(egressDiags...)
	m.Egress = egress
	if h := spec.GetHotLoad(); h != nil {
		m.HotLoad = &DeploymentHotLoadModel{
			Bucket: types.StringValue(h.GetBucket()), PathPrefix: types.StringValue(h.GetPathPrefix()),
			TransitionMode: types.StringValue(h.GetTransitionMode().String()),
		}
	} else {
		m.HotLoad = nil
	}

	if !preserveStatusFields {
		m.Status = types.StringValue(status.GetStatus().String())
	}

	if status.GetCreatedAt() != nil {
		m.CreatedAt = types.StringValue(status.GetCreatedAt().AsTime().Format(time.RFC3339))
	}
	if !preserveStatusFields && status.GetUpdatedAt() != nil {
		m.UpdatedAt = types.StringValue(status.GetUpdatedAt().AsTime().Format(time.RFC3339))
	}

	// gateway_ids
	gwVals := make([]attr.Value, len(spec.GetGatewayIds()))
	for i, id := range spec.GetGatewayIds() {
		gwVals[i] = types.StringValue(id)
	}
	gwSet, diags := types.SetValue(types.StringType, gwVals)
	diagnostics.Append(diags...)
	m.GatewayIds = gwSet

	// runtime
	if rt := spec.GetRuntime(); rt != nil {
		diagnostics.Append(setRuntimeFromDeployment(m.Runtime, rt)...)
	}

	// resources
	if res := spec.GetResources(); res != nil {
		m.Resources.InstanceType = types.StringValue(res.GetInstanceType())
		m.Resources.GpuCount = types.Int64Value(int64(res.GetGpuCount()))
	}

	// model
	if mod := spec.GetModel(); mod != nil {
		m.Model.Name = types.StringValue(mod.GetName())
		m.Model.Bucket = types.StringValue(mod.GetBucket())
		m.Model.Path = types.StringValue(mod.GetPath())
	}

	// autoscaling
	if as := spec.GetAutoscaling(); as != nil {
		claims, diags := stringListPreservingNull(m.Autoscaling.Claims, as.GetClaims())
		diagnostics.Append(diags...)
		m.Autoscaling.Claims = claims
		m.Autoscaling.Min = types.Int64Value(int64(as.GetMin()))
		m.Autoscaling.Max = types.Int64Value(int64(as.GetMax()))

		if m.Autoscaling.Priority.IsNull() && as.GetPriority() == 0 {
			m.Autoscaling.Priority = types.Int64Null()
		} else {
			m.Autoscaling.Priority = types.Int64Value(int64(as.GetPriority()))
		}

		if m.Autoscaling.Concurrency.IsNull() && as.GetConcurrency() == 0 {
			m.Autoscaling.Concurrency = types.Int64Null()
		} else {
			m.Autoscaling.Concurrency = types.Int64Value(int64(as.GetConcurrency()))
		}

		if m.Autoscaling.CapacityClasses.IsNull() && len(as.GetCapacityClasses()) == 0 {
			m.Autoscaling.CapacityClasses = types.ListNull(types.StringType)
		} else {
			ccVals := make([]attr.Value, len(as.GetCapacityClasses()))
			for i, cc := range as.GetCapacityClasses() {
				ccVals[i] = types.StringValue(cc.String())
			}
			ccList, diags := types.ListValue(types.StringType, ccVals)
			diagnostics.Append(diags...)
			m.Autoscaling.CapacityClasses = ccList
		}
	}

	var pdDiags diag.Diagnostics
	m.PD, pdDiags = pdFromProto(spec.GetPd(), m.PD)
	diagnostics.Append(pdDiags...)

	// traffic block is optional; weight is computed from the API when omitted in config.
	weight := int64(0)
	if tr := spec.GetTraffic(); tr != nil {
		weight = int64(tr.GetWeight())
	}
	m.Traffic = &TrafficModel{Weight: types.Int64Value(weight)}

	// conditions
	if !preserveStatusFields {
		condList, diags := conditionsListFromStatus(status.GetConditions())
		diagnostics.Append(diags...)
		m.Conditions = condList
	}

	return diagnostics
}
