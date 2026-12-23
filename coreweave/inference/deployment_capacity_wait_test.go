package inference

import (
	"errors"
	"testing"

	v1 "buf.build/gen/go/coreweave/inference/protocolbuffers/go/coreweave/inference/v1alpha1"
	"github.com/coreweave/terraform-provider-coreweave/coreweave"
)

func TestDeploymentApplyWhileWaitingForCapacity(t *testing.T) {
	t.Parallel()
	waiting := &v1.Condition{
		Type: "WaitingForCapacity", Status: v1.Condition_STATUS_TRUE, Reason: "InsufficientCapacity",
		Message: "Waiting for GPU capacity: needs 8 gb200-4x GPUs", Zone: testParametersZoneWest,
	}
	for name, tc := range map[string]struct {
		status    v1.Status
		applied   v1.Condition_Status
		wantState string
		wantErr   error
	}{
		"create completes after resources applied": {status: v1.Status_STATUS_CREATING, applied: v1.Condition_STATUS_TRUE, wantState: resourcesAppliedState},
		"update completes after resources applied": {status: v1.Status_STATUS_UPDATING, applied: v1.Condition_STATUS_TRUE, wantState: resourcesAppliedState},
		"create waits for resources":               {status: v1.Status_STATUS_CREATING, applied: v1.Condition_STATUS_FALSE, wantState: v1.Status_STATUS_CREATING.String()},
		"update waits for resources":               {status: v1.Status_STATUS_UPDATING, applied: v1.Condition_STATUS_FALSE, wantState: v1.Status_STATUS_UPDATING.String()},
		"terminal failure still fails":             {status: v1.Status_STATUS_FAILED, applied: v1.Condition_STATUS_TRUE, wantState: v1.Status_STATUS_FAILED.String(), wantErr: errDeploymentFailed},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			deployment := deploymentWith(tc.status,
				cond(conditionTypeResourcesApplied, tc.applied),
				cond("Ready", v1.Condition_STATUS_FALSE),
				waiting,
			)
			r := &InferenceDeploymentResource{client: &coreweave.InferenceClient{DeploymentServiceClient: stubDeploymentServiceClient{getResp: &v1.GetDeploymentResponse{Deployment: deployment}}}}
			_, state, err := r.resourcesAppliedRefresh(t.Context(), "deployment-id")()
			if state != tc.wantState || !errors.Is(err, tc.wantErr) {
				t.Fatalf("refresh=(%s,%v), want (%s,%v)", state, err, tc.wantState, tc.wantErr)
			}
			var model InferenceDeploymentResourceModel
			if diags := setFromDeployment(&model, deployment, false); diags.HasError() {
				t.Fatal(diags)
			}
			var conditions []ConditionModel
			if diags := model.Conditions.ElementsAs(t.Context(), &conditions, false); diags.HasError() {
				t.Fatal(diags)
			}
			if len(conditions) != 3 {
				t.Fatalf("conditions=%v", conditions)
			}
			got := conditions[2]
			if got.Type.ValueString() != waiting.Type || got.Status.ValueString() != waiting.Status.String() || got.Reason.ValueString() != waiting.Reason || got.Message.ValueString() != waiting.Message || got.Zone.ValueString() != waiting.Zone {
				t.Fatalf("waiting-for-capacity condition lost during refresh: %+v", got)
			}
		})
	}
}
