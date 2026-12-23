package inference_test

import (
	"testing"

	v1 "buf.build/gen/go/coreweave/inference/protocolbuffers/go/coreweave/inference/v1alpha1"
	"github.com/coreweave/terraform-provider-coreweave/coreweave/inference"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

func TestDeploymentRevisions(t *testing.T) {
	t.Parallel()
	for name, preserve := range map[string]bool{"read": false, "update": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := &inference.InferenceDeploymentResourceModel{SpecRevision: types.Int64Value(1), RolloutRevision: types.Int64Value(1)}
			d := &v1.Deployment{Status: &v1.DeploymentStatus{SpecRevision: 9, RolloutRevision: 7}}
			if diags := inference.SetFromDeployment(m, d, preserve); diags.HasError() {
				t.Fatal(diags)
			}
			if m.SpecRevision.ValueInt64() != 9 || m.RolloutRevision.ValueInt64() != 7 {
				t.Fatalf("revisions=%v/%v", m.SpecRevision, m.RolloutRevision)
			}
		})
	}
}
