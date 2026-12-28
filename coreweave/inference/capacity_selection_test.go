package inference_test

import (
	"fmt"
	"testing"

	"github.com/coreweave/terraform-provider-coreweave/coreweave/inference"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

const (
	testClaimsKey          = "claims"
	testClaimID            = "11111111-1111-4111-8111-111111111111"
	testEmptyCase          = "empty"
	testOmittedCase        = "omitted"
	testCapacityClassesKey = "capacity_classes"
	testAutoscalingKey     = "autoscaling"
)

func TestCapacityClaimsValidation(t *testing.T) {
	t.Parallel()
	var sr resource.SchemaResponse
	inference.NewInferenceDeploymentResource().Schema(t.Context(), resource.SchemaRequest{}, &sr)
	claimsAttr := sr.Schema.Attributes[testAutoscalingKey].(schema.SingleNestedAttribute).Attributes[testClaimsKey].(schema.ListAttribute)
	many := make([]string, 13)
	for i := range many {
		many[i] = fmt.Sprintf("%08d-1111-4111-8111-111111111111", i)
	}
	for name, tc := range map[string]struct {
		claims  []string
		classes []string
		wantErr bool
	}{
		"implicit classes": {claims: []string{testClaimID}},
		"reserved":         {claims: []string{testClaimID}, classes: []string{testCapacityReserved}},
		"preemptible only": {claims: []string{testClaimID}, classes: []string{"CAPACITY_CLASS_PREEMPTIBLE"}, wantErr: true},
		"invalid UUID":     {claims: []string{"bad"}, wantErr: true},
		"duplicates":       {claims: []string{testClaimID, testClaimID}, wantErr: true},
		"too many":         {claims: many, wantErr: true},
		testEmptyCase:      {},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			claims, diags := types.ListValueFrom(t.Context(), types.StringType, tc.claims)
			if diags.HasError() {
				t.Fatal(diags)
			}
			classes, diags := types.ListValueFrom(t.Context(), types.StringType, tc.classes)
			if diags.HasError() {
				t.Fatal(diags)
			}
			pool := types.ObjectValueMust(map[string]attr.Type{testClaimsKey: types.ListType{ElemType: types.StringType}, testCapacityClassesKey: types.ListType{ElemType: types.StringType}}, map[string]attr.Value{testClaimsKey: claims, testCapacityClassesKey: classes})
			root := types.ObjectValueMust(map[string]attr.Type{testAutoscalingKey: pool.Type(t.Context())}, map[string]attr.Value{testAutoscalingKey: pool})
			raw, err := root.ToTerraformValue(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			smallSchema := schema.Schema{Attributes: map[string]schema.Attribute{testAutoscalingKey: schema.SingleNestedAttribute{Required: true, Attributes: map[string]schema.Attribute{testClaimsKey: claimsAttr, testCapacityClassesKey: schema.ListAttribute{Optional: true, ElementType: types.StringType}}}}}
			var resp validator.ListResponse
			for _, v := range claimsAttr.Validators {
				v.ValidateList(t.Context(), validator.ListRequest{Path: path.Root(testAutoscalingKey).AtName(testClaimsKey), ConfigValue: claims, Config: tfsdk.Config{Raw: raw, Schema: smallSchema}}, &resp)
			}
			if resp.Diagnostics.HasError() != tc.wantErr {
				t.Fatalf("diagnostics = %v", resp.Diagnostics)
			}
		})
	}
}
