package inference_test

import (
	"testing"

	"github.com/coreweave/terraform-provider-coreweave/coreweave/inference"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

func TestCapacityClaimSingleZone(t *testing.T) {
	t.Parallel()
	var sr resource.SchemaResponse
	inference.NewInferenceCapacityClaimResource().Schema(t.Context(), resource.SchemaRequest{}, &sr)
	a := sr.Schema.Attributes["resources"].(schema.SingleNestedAttribute).Attributes["zones"].(schema.SetAttribute)
	for name, tc := range map[string]struct {
		zones   []string
		wantErr bool
	}{
		testEmptyCase: {zones: []string{}, wantErr: true},
		"one":         {zones: []string{testZoneWest}},
		"multiple":    {zones: []string{testZoneWest, "US-EAST-01A"}, wantErr: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			v, d := types.SetValueFrom(t.Context(), types.StringType, tc.zones)
			if d.HasError() {
				t.Fatal(d)
			}
			var resp validator.SetResponse
			for _, val := range a.Validators {
				val.ValidateSet(t.Context(), validator.SetRequest{ConfigValue: v}, &resp)
			}
			if resp.Diagnostics.HasError() != tc.wantErr {
				t.Fatalf("diagnostics=%v", resp.Diagnostics)
			}
		})
	}
}
