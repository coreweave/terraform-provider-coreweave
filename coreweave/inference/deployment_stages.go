package inference

import (
	"context"

	v1 "buf.build/gen/go/coreweave/inference/protocolbuffers/go/coreweave/inference/v1alpha1"
	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

type DeploymentStagesModel struct {
	Decode   *DeploymentStageModel `tfsdk:"decode"`
	Prefill  *DeploymentStageModel `tfsdk:"prefill"`
	Priority types.Int64           `tfsdk:"priority"`
}

type DeploymentStageModel struct {
	Resources    *ResourcesModel         `tfsdk:"resources"`
	Autoscaling  *PDPoolAutoscalingModel `tfsdk:"autoscaling"`
	EngineConfig types.Map               `tfsdk:"engine_config"`
	EngineEnv    types.Map               `tfsdk:"engine_env"`
}

func deploymentPriorityAttribute() schema.Int64Attribute {
	return schema.Int64Attribute{
		Optional:            true,
		MarkdownDescription: "Priority for cross-deployment scaling, from 1 to 100. Omit or set to 0 to leave unset. Higher values win when there is contention.",
		Validators: []validator.Int64{
			int64validator.Between(0, 100),
		},
	}
}

func poolResourcesAttribute() schema.SingleNestedAttribute {
	return schema.SingleNestedAttribute{
		Required:            true,
		MarkdownDescription: "GPU resource configuration for the worker pool.",
		Attributes: map[string]schema.Attribute{
			deploymentInstanceTypeKey: schema.StringAttribute{
				Required:            true,
				MarkdownDescription: "The instance type to use for workers.",
				Validators: []validator.String{
					stringvalidator.LengthAtLeast(1),
				},
			},
			"gpu_count": schema.Int64Attribute{
				Required:            true,
				MarkdownDescription: "Number of GPUs per instance. Must be one of: 1, 2, 4, 8, 16, 32, 64. Values above 16 require an enabled organization.",
				Validators: []validator.Int64{
					int64validator.OneOf(1, 2, 4, 8, 16, 32, 64),
				},
			},
		},
	}
}

func poolAutoscalingAttribute() schema.SingleNestedAttribute {
	return schema.SingleNestedAttribute{
		Required:            true,
		MarkdownDescription: "Autoscaling for this worker pool. Capacity classes and claims are independent per pool.",
		Attributes: map[string]schema.Attribute{
			"capacity_classes": capacityClassesAttribute(),
			"claims":           capacityClaimsAttribute(),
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
			"concurrency": schema.Int64Attribute{
				Optional:            true,
				MarkdownDescription: "Concurrency per instance target (≥1).",
				Validators: []validator.Int64{
					int64validator.AtLeast(1),
				},
			},
		},
	}
}

func deploymentStagesAttribute() schema.SingleNestedAttribute {
	return schema.SingleNestedAttribute{
		Optional:            true,
		MarkdownDescription: "Alternative to top-level resources, autoscaling and pd for dynamo-vllm. Decode alone runs aggregated serving. Add prefill for disaggregated serving. Runtime engine and version are shared. Runtime engine_config and engine_env apply only to the frontend.",
		Attributes: map[string]schema.Attribute{
			"decode":   deploymentStageAttribute(true),
			"prefill":  deploymentStageAttribute(false),
			"priority": deploymentPriorityAttribute(),
		},
	}
}

func deploymentStageAttribute(required bool) schema.SingleNestedAttribute {
	return schema.SingleNestedAttribute{
		Required: required,
		Optional: !required,
		Attributes: map[string]schema.Attribute{
			deploymentResourcesKey:   poolResourcesAttribute(),
			deploymentAutoscalingKey: poolAutoscalingAttribute(),
			"engine_config":          schema.MapAttribute{Optional: true, ElementType: types.StringType, MarkdownDescription: "Engine arguments for this worker stage."},
			"engine_env":             schema.MapAttribute{Optional: true, ElementType: types.StringType, MarkdownDescription: "Environment variables for this worker stage."},
		},
	}
}

func engineMapsToProto(ctx context.Context, config, env types.Map, outConfig, outEnv *map[string]string) diag.Diagnostics {
	var diags diag.Diagnostics
	if !config.IsNull() && !config.IsUnknown() {
		diags.Append(config.ElementsAs(ctx, outConfig, false)...)
	}
	if !env.IsNull() && !env.IsUnknown() {
		diags.Append(env.ElementsAs(ctx, outEnv, false)...)
	}
	return diags
}

func stagesToProto(ctx context.Context, m *DeploymentStagesModel) (*v1.DeploymentStages, diag.Diagnostics) {
	var diags diag.Diagnostics
	stage := func(pool *DeploymentStageModel) *v1.DeploymentStage {
		if pool == nil {
			return nil
		}
		scaling, d := poolAutoscalingToProto(ctx, pool.Autoscaling)
		diags.Append(d...)
		result := &v1.DeploymentStage{Resources: resourcesToProto(pool.Resources), Autoscaling: scaling}
		diags.Append(engineMapsToProto(ctx, pool.EngineConfig, pool.EngineEnv, &result.EngineConfig, &result.EngineEnv)...)
		return result
	}
	result := &v1.DeploymentStages{
		Decode:   stage(m.Decode),
		Prefill:  stage(m.Prefill),
		Priority: uint32(m.Priority.ValueInt64()), //nolint:gosec
	}
	return result, diags
}

func stagesFromProto(s *v1.DeploymentStages, previous *DeploymentStagesModel) (*DeploymentStagesModel, diag.Diagnostics) {
	if s == nil {
		return nil, nil
	}
	if previous == nil {
		previous = &DeploymentStagesModel{}
	}
	var diags diag.Diagnostics
	stage := func(pool *v1.DeploymentStage, prior *DeploymentStageModel) *DeploymentStageModel {
		if pool == nil {
			return nil
		}
		if prior == nil {
			prior = &DeploymentStageModel{}
		}
		scaling, d := poolAutoscalingFromProto(pool.GetAutoscaling(), prior.Autoscaling)
		diags.Append(d...)
		config, d := stringMapFromProtoPreservingNull(prior.EngineConfig, pool.GetEngineConfig())
		diags.Append(d...)
		env, d := stringMapFromProtoPreservingNull(prior.EngineEnv, pool.GetEngineEnv())
		diags.Append(d...)
		return &DeploymentStageModel{Resources: resourcesFromProto(pool.GetResources()), Autoscaling: scaling, EngineConfig: config, EngineEnv: env}
	}
	result := &DeploymentStagesModel{
		Decode:   stage(s.GetDecode(), previous.Decode),
		Prefill:  stage(s.GetPrefill(), previous.Prefill),
		Priority: types.Int64Null(),
	}
	if s.GetPriority() != 0 || !previous.Priority.IsNull() {
		result.Priority = types.Int64Value(int64(s.GetPriority()))
	}
	return result, diags
}
