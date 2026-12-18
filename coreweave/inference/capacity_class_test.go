package inference_test

import (
	"testing"

	"github.com/coreweave/terraform-provider-coreweave/coreweave/inference"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

const testCapacityReserved = "CAPACITY_CLASS_RESERVED"

func TestCapacityClassesCompatibility(t *testing.T) {
	t.Parallel()
	var sr resource.SchemaResponse
	inference.NewInferenceDeploymentResource().Schema(t.Context(), resource.SchemaRequest{}, &sr)
	a := sr.Schema.Attributes["autoscaling"].(schema.SingleNestedAttribute).Attributes["capacity_classes"].(schema.ListAttribute)
	for name, tc := range map[string]struct {
		value   string
		wantErr bool
	}{
		"reserved":    {testCapacityReserved, false},
		"legacy":      {"CAPACITY_CLASS_ON_DEMAND", false},
		"preemptible": {"CAPACITY_CLASS_PREEMPTIBLE", false},
		"unknown":     {"CAPACITY_CLASS_OTHER", true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			value, diags := types.ListValueFrom(t.Context(), types.StringType, []string{tc.value})
			if diags.HasError() {
				t.Fatal(diags)
			}
			var resp validator.ListResponse
			for _, v := range a.Validators {
				v.ValidateList(t.Context(), validator.ListRequest{ConfigValue: value}, &resp)
			}
			if resp.Diagnostics.HasError() != tc.wantErr {
				t.Fatalf("diagnostics = %v", resp.Diagnostics)
			}
		})
	}
}
