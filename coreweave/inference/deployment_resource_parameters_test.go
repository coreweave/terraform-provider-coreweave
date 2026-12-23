package inference

import (
	"testing"

	v1 "buf.build/gen/go/coreweave/inference/protocolbuffers/go/coreweave/inference/v1alpha1"
)

const testParametersEmptyCase = "empty"
const testParametersZoneWest = "US-WEST-04A"

func TestDeploymentZoneInstanceTypesValue(t *testing.T) {
	t.Parallel()
	for name, in := range map[string]map[string]*v1.DeploymentResourceParameters_ZoneInstanceTypes{
		testParametersEmptyCase: nil,
		"multiple zones": {
			testParametersZoneWest: {InstanceTypes: []*v1.DeploymentResourceParameters_InstanceType{{InstanceType: "gb200-4x", PreemptibleCapacityAvailability: v1.DeploymentResourceParameters_PREEMPTIBLE_CAPACITY_AVAILABILITY_HIGH}}},
			"US-EAST-01A":          {InstanceTypes: []*v1.DeploymentResourceParameters_InstanceType{{InstanceType: "gb200-4x", PreemptibleCapacityAvailability: v1.DeploymentResourceParameters_PREEMPTIBLE_CAPACITY_AVAILABILITY_LOW}, {InstanceType: "h100-8x"}}},
			"US-WEST-01A":          {},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got, d := deploymentZoneInstanceTypesValue(in)
			if d.HasError() {
				t.Fatal(d)
			}
			type instance struct {
				InstanceType string `tfsdk:"instance_type"`
				Availability string `tfsdk:"preemptible_capacity_availability"`
			}
			type zone struct {
				Instances []instance `tfsdk:"instance_types"`
			}
			var zones map[string]zone
			if d := got.ElementsAs(t.Context(), &zones, false); d.HasError() {
				t.Fatal(d)
			}
			if got.IsNull() || len(zones) != len(in) {
				t.Fatalf("zones = %v", got)
			}
			for z, params := range in {
				found := map[string]string{}
				for _, it := range zones[z].Instances {
					found[it.InstanceType] = it.Availability
				}
				if len(found) != len(params.GetInstanceTypes()) {
					t.Fatalf("zone %s = %v", z, found)
				}
				for _, it := range params.GetInstanceTypes() {
					if found[it.InstanceType] != it.PreemptibleCapacityAvailability.String() {
						t.Errorf("availability lost in zone %s: %v", z, found)
					}
				}
			}
		})
	}
}
