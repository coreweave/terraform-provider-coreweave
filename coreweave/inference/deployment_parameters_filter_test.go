package inference

import (
	"context"
	"slices"
	"testing"

	v1connect "buf.build/gen/go/coreweave/inference/connectrpc/go/v2/coreweave/inference/v1alpha1/inferencev1alpha1connect"
	v1 "buf.build/gen/go/coreweave/inference/protocolbuffers/go/coreweave/inference/v1alpha1"
	"github.com/coreweave/terraform-provider-coreweave/coreweave"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

const testParametersOmittedCase = "omitted"

type filteredParametersClient struct {
	v1connect.DeploymentServiceClient
	request *v1.GetDeploymentParametersRequest
}

func (c *filteredParametersClient) GetDeploymentParameters(_ context.Context, req *v1.GetDeploymentParametersRequest) (*v1.GetDeploymentParametersResponse, error) {
	c.request = req
	return &v1.GetDeploymentParametersResponse{GatewayIds: req.GatewayIds}, nil
}

func TestDeploymentParametersGatewayFilter(t *testing.T) {
	t.Parallel()
	for name, ids := range map[string][]string{testParametersOmittedCase: nil, testParametersEmptyCase: {}, "selected": {"11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222"}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := &filteredParametersClient{}
			d := &InferenceDeploymentParametersDataSource{client: &coreweave.InferenceClient{DeploymentServiceClient: c}}
			var sr datasource.SchemaResponse
			d.Schema(t.Context(), datasource.SchemaRequest{}, &sr)
			typ := sr.Schema.Type().TerraformType(t.Context()).(tftypes.Object)
			values := map[string]tftypes.Value{}
			for k, v := range typ.AttributeTypes {
				values[k] = tftypes.NewValue(v, nil)
			}
			if ids != nil {
				v := make([]tftypes.Value, len(ids))
				for i, id := range ids {
					v[i] = tftypes.NewValue(tftypes.String, id)
				}
				values["gateway_ids_filter"] = tftypes.NewValue(typ.AttributeTypes["gateway_ids_filter"], v)
			}
			raw := tftypes.NewValue(typ, values)
			req := datasource.ReadRequest{Config: tfsdk.Config{Raw: raw, Schema: sr.Schema}}
			resp := datasource.ReadResponse{State: tfsdk.State{Schema: sr.Schema}}
			d.Read(t.Context(), req, &resp)
			if resp.Diagnostics.HasError() {
				t.Fatal(resp.Diagnostics)
			}
			if !slices.Equal(c.request.GatewayIds, ids) {
				t.Fatalf("request=%v, want %v", c.request, ids)
			}
			var state InferenceDeploymentParametersDataSourceModel
			if diags := resp.State.Get(t.Context(), &state); diags.HasError() {
				t.Fatal(diags)
			}
			if state.GatewayIDsFilter.IsNull() != (ids == nil) {
				t.Fatalf("filter changed null/empty semantics: %v", state.GatewayIDsFilter)
			}
		})
	}
}
