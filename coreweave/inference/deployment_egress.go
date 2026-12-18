package inference

import (
	"context"
	"net/netip"

	v1 "buf.build/gen/go/coreweave/inference/protocolbuffers/go/coreweave/inference/v1alpha1"
	"github.com/hashicorp/terraform-plugin-framework-nettypes/cidrtypes"
	"github.com/hashicorp/terraform-plugin-framework-validators/setvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/objectdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/setdefault"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

type DeploymentEgressModel struct {
	Mode                       types.String `tfsdk:"mode"`
	AllowedDestinationIPRanges types.Set    `tfsdk:"allowed_destination_ip_ranges"`
}

const (
	deploymentEgressModeKey   = "mode"
	deploymentEgressRangesKey = "allowed_destination_ip_ranges"
)

var deploymentEgressAttrTypes = map[string]attr.Type{
	deploymentEgressModeKey:   types.StringType,
	deploymentEgressRangesKey: types.SetType{ElemType: cidrtypes.IPPrefixType{}},
}

func deploymentEgressAttribute() schema.SingleNestedAttribute {
	return schema.SingleNestedAttribute{
		Optional: true,
		Computed: true,
		Default: objectdefault.StaticValue(types.ObjectValueMust(deploymentEgressAttrTypes, map[string]attr.Value{
			deploymentEgressModeKey:   types.StringValue("MODE_OPEN"),
			deploymentEgressRangesKey: types.SetValueMust(cidrtypes.IPPrefixType{}, []attr.Value{}),
		})),
		MarkdownDescription: "External network access policy. Defaults to `MODE_OPEN`; removing this object resets the policy to open. Platform-blocked destinations remain blocked in every mode. Changes apply in place.",
		Validators:          []validator.Object{egressRangesMatchMode{}},
		Attributes: map[string]schema.Attribute{
			deploymentEgressModeKey:   schema.StringAttribute{Required: true, MarkdownDescription: "External egress mode: `MODE_OPEN`, `MODE_CLOSED`, or `MODE_ALLOW_LIST`.", Validators: []validator.String{stringvalidator.OneOf("MODE_OPEN", "MODE_CLOSED", "MODE_ALLOW_LIST")}},
			deploymentEgressRangesKey: schema.SetAttribute{Optional: true, Computed: true, Default: setdefault.StaticValue(types.SetValueMust(cidrtypes.IPPrefixType{}, []attr.Value{})), ElementType: cidrtypes.IPPrefixType{}, MarkdownDescription: "Up to 50 unique IPv4 or IPv6 CIDR prefixes. Required and non-empty for `MODE_ALLOW_LIST`; must be empty for other modes.", Validators: []validator.Set{setvalidator.SizeAtMost(50), setvalidator.ValueStringsAre(deploymentEgressCIDRValidator{})}},
		},
	}
}

type egressRangesMatchMode struct{}

func (egressRangesMatchMode) Description(context.Context) string {
	return "Destination IP ranges must be non-empty exactly when mode is MODE_ALLOW_LIST."
}
func (v egressRangesMatchMode) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}
func (egressRangesMatchMode) ValidateObject(_ context.Context, req validator.ObjectRequest, resp *validator.ObjectResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	attrs := req.ConfigValue.Attributes()
	mode := attrs[deploymentEgressModeKey].(types.String)
	ranges := attrs[deploymentEgressRangesKey].(types.Set)
	if mode.IsUnknown() || mode.IsNull() || ranges.IsUnknown() {
		return
	}
	if (mode.ValueString() == "MODE_ALLOW_LIST") != (len(ranges.Elements()) > 0) {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid egress destinations", "allowed_destination_ip_ranges must be non-empty exactly when mode is MODE_ALLOW_LIST.")
	}
}

func egressToProto(ctx context.Context, m *DeploymentEgressModel) (*v1.DeploymentEgress, diag.Diagnostics) {
	var diags diag.Diagnostics
	// The update API preserves omitted policies. Send OPEN explicitly so removing the Terraform block resets the policy.
	result := &v1.DeploymentEgress{Mode: v1.DeploymentEgress_MODE_OPEN}
	if m == nil {
		return result, diags
	}
	mode, ok := v1.DeploymentEgress_Mode_value[m.Mode.ValueString()]
	if !ok || mode == 0 {
		diags.AddError("Invalid egress mode", "Use MODE_OPEN, MODE_CLOSED, or MODE_ALLOW_LIST.")
		return nil, diags
	}
	result.Mode = v1.DeploymentEgress_Mode(mode)
	if !m.AllowedDestinationIPRanges.IsNull() && !m.AllowedDestinationIPRanges.IsUnknown() {
		var ranges []cidrtypes.IPPrefix
		diags.Append(m.AllowedDestinationIPRanges.ElementsAs(ctx, &ranges, false)...)
		for _, r := range ranges {
			result.AllowedDestinationIpRanges = append(result.AllowedDestinationIpRanges, r.ValueString())
		}
	}
	return result, diags
}

func egressFromProto(p *v1.DeploymentEgress) (*DeploymentEgressModel, diag.Diagnostics) {
	var diags diag.Diagnostics
	mode := p.GetMode()
	if mode == v1.DeploymentEgress_MODE_UNSPECIFIED {
		mode = v1.DeploymentEgress_MODE_OPEN
	}
	// Canonical defaults keep imported and pre-egress deployments consistent with configuration defaults.
	ranges := types.SetValueMust(cidrtypes.IPPrefixType{}, []attr.Value{})

	if len(p.GetAllowedDestinationIpRanges()) > 0 {
		vals := make([]attr.Value, len(p.GetAllowedDestinationIpRanges()))
		for i, r := range p.GetAllowedDestinationIpRanges() {
			vals[i] = cidrtypes.NewIPPrefixValue(r)
		}
		var d diag.Diagnostics
		ranges, d = types.SetValue(cidrtypes.IPPrefixType{}, vals)
		diags.Append(d...)
	}
	return &DeploymentEgressModel{Mode: types.StringValue(mode.String()), AllowedDestinationIPRanges: ranges}, diags
}

type deploymentEgressCIDRValidator struct{}

func (deploymentEgressCIDRValidator) Description(context.Context) string {
	return "must be an IPv4 or IPv6 CIDR prefix"
}
func (v deploymentEgressCIDRValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}
func (deploymentEgressCIDRValidator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	if _, err := netip.ParsePrefix(req.ConfigValue.ValueString()); err != nil {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid IP CIDR String Value", err.Error())
	}
}
