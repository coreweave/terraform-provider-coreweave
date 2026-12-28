package inference

import (
	v1 "buf.build/gen/go/coreweave/inference/protocolbuffers/go/coreweave/inference/v1alpha1"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

const (
	deploymentInstanceTypeKey  = "instance_type"
	deploymentAvailabilityKey  = "preemptible_capacity_availability"
	deploymentInstanceTypesKey = "instance_types"
)

var deploymentInstanceTypeAttrTypes = map[string]attr.Type{
	deploymentInstanceTypeKey: types.StringType,
	deploymentAvailabilityKey: types.StringType,
}
var deploymentZoneAttrTypes = map[string]attr.Type{
	deploymentInstanceTypesKey: types.SetType{ElemType: types.ObjectType{AttrTypes: deploymentInstanceTypeAttrTypes}},
}

func deploymentZoneInstanceTypesAttribute() schema.MapNestedAttribute {
	return schema.MapNestedAttribute{Computed: true, MarkdownDescription: "Available instance types grouped by zone, filtered by gateways and organization quotas. Preemptible availability is advisory and does not guarantee admission or scheduling.", NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
		deploymentInstanceTypesKey: schema.SetNestedAttribute{Computed: true, MarkdownDescription: "Instance types offered in this zone.", NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
			deploymentInstanceTypeKey: schema.StringAttribute{Computed: true, MarkdownDescription: "Instance type ID."},
			deploymentAvailabilityKey: schema.StringAttribute{Computed: true, MarkdownDescription: "Advisory preemptible capacity availability: `PREEMPTIBLE_CAPACITY_AVAILABILITY_UNSPECIFIED`, `PREEMPTIBLE_CAPACITY_AVAILABILITY_LOW`, `PREEMPTIBLE_CAPACITY_AVAILABILITY_MEDIUM`, or `PREEMPTIBLE_CAPACITY_AVAILABILITY_HIGH`. Unspecified means availability could not be determined."},
		}}},
	}}}
}

func deploymentZoneInstanceTypesValue(in map[string]*v1.DeploymentResourceParameters_ZoneInstanceTypes) (types.Map, diag.Diagnostics) {
	var diagnostics diag.Diagnostics
	zones := make(map[string]attr.Value, len(in))
	instanceType := types.ObjectType{AttrTypes: deploymentInstanceTypeAttrTypes}
	for zone, params := range in {
		vals := make([]attr.Value, len(params.GetInstanceTypes()))
		for i, it := range params.GetInstanceTypes() {
			v, d := types.ObjectValue(deploymentInstanceTypeAttrTypes, map[string]attr.Value{deploymentInstanceTypeKey: types.StringValue(it.GetInstanceType()), deploymentAvailabilityKey: types.StringValue(it.GetPreemptibleCapacityAvailability().String())})
			diagnostics.Append(d...)
			vals[i] = v
		}
		instances, d := types.SetValue(instanceType, vals)
		diagnostics.Append(d...)
		v, d := types.ObjectValue(deploymentZoneAttrTypes, map[string]attr.Value{deploymentInstanceTypesKey: instances})
		diagnostics.Append(d...)
		zones[zone] = v
	}
	result, d := types.MapValue(types.ObjectType{AttrTypes: deploymentZoneAttrTypes}, zones)
	diagnostics.Append(d...)
	return result, diagnostics
}
