package inference

import (
	"context"
	"github.com/hashicorp/terraform-plugin-framework-validators/listvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"regexp"
)

var claimUUIDPattern = regexp.MustCompile(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

func capacityClaimsAttribute() schema.ListAttribute {
	return schema.ListAttribute{
		Optional: true, ElementType: types.StringType,
		MarkdownDescription: "Capacity claim UUIDs for reserved capacity, in preference order. At most 12 unique IDs. When capacity classes are specified, they must include `CAPACITY_CLASS_RESERVED`. Omit to use any available reserved capacity.",
		Validators: []validator.List{listvalidator.SizeAtMost(12), listvalidator.UniqueValues(),
			listvalidator.ValueStringsAre(stringvalidator.RegexMatches(claimUUIDPattern, "must be a UUID")), claimsRequireReserved{}},
	}
}

type claimsRequireReserved struct{}

func (claimsRequireReserved) Description(context.Context) string {
	return "Claims require reserved capacity when capacity classes are specified."
}
func (v claimsRequireReserved) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}
func (claimsRequireReserved) ValidateList(ctx context.Context, req validator.ListRequest, resp *validator.ListResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() || len(req.ConfigValue.Elements()) == 0 {
		return
	}
	var classes types.List
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, req.Path.ParentPath().AtName("capacity_classes"), &classes)...)
	if resp.Diagnostics.HasError() || classes.IsNull() || classes.IsUnknown() || len(classes.Elements()) == 0 {
		return
	}
	for _, c := range classes.Elements() {
		if c.IsUnknown() || c.Equal(types.StringValue("CAPACITY_CLASS_RESERVED")) {
			return
		}
	}
	resp.Diagnostics.AddAttributeError(req.Path, "Claims require reserved capacity", "capacity_classes must include CAPACITY_CLASS_RESERVED when claims are specified.")
}

func stringListPreservingNull(current types.List, values []string) (types.List, diag.Diagnostics) {
	if current.IsNull() && len(values) == 0 {
		return types.ListNull(types.StringType), nil
	}
	return types.ListValueFrom(context.Background(), types.StringType, values)
}
