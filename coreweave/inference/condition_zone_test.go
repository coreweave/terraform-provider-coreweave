package inference_test

import (
	"testing"

	v1 "buf.build/gen/go/coreweave/inference/protocolbuffers/go/coreweave/inference/v1alpha1"
	"github.com/coreweave/terraform-provider-coreweave/coreweave/inference"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
)

const testZoneWest = "US-WEST-04A"
const testConditionReady = "Ready"

func TestInferenceConditionZone(t *testing.T) {
	t.Parallel()
	for name, r := range map[string]resource.Resource{
		"deployment":     inference.NewInferenceDeploymentResource(),
		"gateway":        inference.NewInferenceGatewayResource(),
		"capacity claim": inference.NewInferenceCapacityClaimResource(),
		"hot load":       inference.NewInferenceHotLoadResource(),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var sr resource.SchemaResponse
			r.Schema(t.Context(), resource.SchemaRequest{}, &sr)
			cond := sr.Schema.Attributes["conditions"].(schema.ListNestedAttribute)
			if zone, ok := cond.NestedObject.Attributes["zone"].(schema.StringAttribute); !ok || !zone.Computed {
				t.Fatal("zone missing from conditions schema")
			}
		})
	}
	for name, zone := range map[string]string{"global": "", "zone": testZoneWest} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var m inference.InferenceDeploymentResourceModel
			d := &v1.Deployment{Status: &v1.DeploymentStatus{Conditions: []*v1.Condition{{Type: testConditionReady, Zone: zone}}}}
			if diags := inference.SetFromDeployment(&m, d, false); diags.HasError() {
				t.Fatal(diags)
			}
			var conditions []inference.ConditionModel
			if diags := m.Conditions.ElementsAs(t.Context(), &conditions, false); diags.HasError() {
				t.Fatal(diags)
			}
			if len(conditions) != 1 || conditions[0].Zone.ValueString() != zone {
				t.Fatalf("conditions=%v", conditions)
			}
		})
	}
}
