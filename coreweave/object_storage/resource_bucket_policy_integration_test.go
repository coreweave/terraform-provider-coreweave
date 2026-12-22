package objectstorage_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	objectstorage "github.com/coreweave/terraform-provider-coreweave/coreweave/object_storage"
	"github.com/coreweave/terraform-provider-coreweave/internal/testutil"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

const (
	bucketPolicyTestBucket         = "tf-acc-objs-bucket-policy"
	bucketPolicyTestResource       = "coreweave_object_storage_bucket_policy.test"
	bucketPolicyTestBucketResource = "coreweave_object_storage_bucket.test_bucket"

	// bucketPolicyTestPolicy is the configured policy.
	bucketPolicyTestPolicy = `{"Version":"2012-10-17","Statement":[` +
		`{"Sid":"allow-read","Effect":"Allow","Principal":{"CW":"*"},"Action":["s3:GetObject","s3:ListBucket"],"Resource":["arn:aws:s3:::tf-acc-objs-bucket-policy","arn:aws:s3:::tf-acc-objs-bucket-policy/*"]},` +
		`{"Sid":"deny-delete","Effect":"Deny","Principal":{"CW":"*"},"Action":["s3:DeleteObject"],"Resource":["arn:aws:s3:::tf-acc-objs-bucket-policy/*"]}]}`

	// bucketPolicyTestEquivalentPolicy means the same as the configured
	// policy. Its whitespace and key order differ, and it writes two
	// single-value lists as plain strings.
	bucketPolicyTestEquivalentPolicy = `{
  "Statement": [
    {
      "Resource": ["arn:aws:s3:::tf-acc-objs-bucket-policy", "arn:aws:s3:::tf-acc-objs-bucket-policy/*"],
      "Action": ["s3:GetObject", "s3:ListBucket"],
      "Principal": {"CW": ["*"]},
      "Effect": "Allow",
      "Sid": "allow-read"
    },
    {
      "Resource": "arn:aws:s3:::tf-acc-objs-bucket-policy/*",
      "Action": "s3:DeleteObject",
      "Principal": {"CW": "*"},
      "Effect": "Deny",
      "Sid": "deny-delete"
    }
  ],
  "Version": "2012-10-17"
}`

	// bucketPolicyTestDriftedPolicy changes one action of the first
	// statement: s3:ListBucket becomes s3:PutObject.
	bucketPolicyTestDriftedPolicy = `{"Version":"2012-10-17","Statement":[` +
		`{"Sid":"allow-read","Effect":"Allow","Principal":{"CW":"*"},"Action":["s3:GetObject","s3:PutObject"],"Resource":["arn:aws:s3:::tf-acc-objs-bucket-policy","arn:aws:s3:::tf-acc-objs-bucket-policy/*"]},` +
		`{"Sid":"deny-delete","Effect":"Deny","Principal":{"CW":"*"},"Action":["s3:DeleteObject"],"Resource":["arn:aws:s3:::tf-acc-objs-bucket-policy/*"]}]}`
)

// mustParseBucketPolicy parses a policy the way the provider compares
// policies, so two documents that mean the same parse to equal values.
func mustParseBucketPolicy(t *testing.T, policy string) objectstorage.PolicyDocument {
	t.Helper()

	var document objectstorage.PolicyDocument
	if err := json.Unmarshal([]byte(policy), &document); err != nil {
		t.Fatalf("parse bucket policy %q: %v", policy, err)
	}

	return document
}

// TestObjectStorageBucketPolicyLifecycle runs a bucket policy through
// Terraform against the local S3 fake.
//
// Readback timeouts stay covered by
// resource_bucket_convergence_boundary_unit_test.go, and the policy document
// builder by data_source_bucket_policy_document_unit_test.go.
func TestObjectStorageBucketPolicyLifecycle(t *testing.T) {
	fake := newFakeObjectStorage(t, testutil.AcceptanceTestZone)
	configured := mustParseBucketPolicy(t, bucketPolicyTestPolicy)

	// stepStart is how many requests the fake had received when the current
	// step started, so a step's checks count only its own requests.
	var stepStart int
	startStep := func() { stepStart = len(fake.requests()) }
	// checkStepRequests checks the PutBucketPolicy requests the current step
	// sent, and that the fake stores the configured policy after it.
	checkStepRequests := func(wantPuts int) resource.TestCheckFunc {
		return func(_ *terraform.State) error {
			puts := 0
			for _, request := range fake.requests()[stepStart:] {
				if request.Operation != opPutBucketPolicy {
					continue
				}
				puts++
				// The write addresses the configured bucket and carries the
				// configured statements.
				if request.Bucket != bucketPolicyTestBucket {
					return fmt.Errorf("PutBucketPolicy addressed bucket %q, want %q", request.Bucket, bucketPolicyTestBucket)
				}
				var sent objectstorage.PolicyDocument
				if err := json.Unmarshal([]byte(request.Body), &sent); err != nil {
					return fmt.Errorf("PutBucketPolicy body %q is not a policy: %w", request.Body, err)
				}
				if !reflect.DeepEqual(sent, configured) {
					return fmt.Errorf("PutBucketPolicy sent %+v, want %+v", sent, configured)
				}
			}
			if puts != wantPuts {
				return fmt.Errorf("PutBucketPolicy requests in this step = %d, want %d", puts, wantPuts)
			}

			stored, exists := fake.bucket(bucketPolicyTestBucket)
			if !exists {
				return fmt.Errorf("bucket %q is missing from the fake", bucketPolicyTestBucket)
			}
			var remote objectstorage.PolicyDocument
			if err := json.Unmarshal([]byte(stored.policy), &remote); err != nil {
				return fmt.Errorf("stored policy %q is not a policy: %w", stored.policy, err)
			}
			if !reflect.DeepEqual(remote, configured) {
				return fmt.Errorf("stored policy = %+v, want %+v", remote, configured)
			}
			return nil
		}
	}
	// policyStep applies the configured policy. createBucketPolicyTestStep
	// renders the bucket and its policy and checks the policy's bucket and
	// exact policy text in state. setup, when not nil, runs before the step
	// to change the fake outside Terraform.
	bucket := objectstorage.BucketResourceModel{
		Name: types.StringValue(bucketPolicyTestBucket),
		Zone: types.StringValue(testutil.AcceptanceTestZone),
		Tags: types.MapNull(types.StringType),
	}
	policyStep := func(name string, planCheck plancheck.PlanCheck, setup func(), checks ...resource.TestCheckFunc) resource.TestStep {
		step := createBucketPolicyTestStep(t.Context(), t, bucketPolicyTestStep{
			name:         name,
			resourceName: "test",
			bucket:       bucket,
			rawPolicy:    aws.String(bucketPolicyTestPolicy),
			configPlanChecks: resource.ConfigPlanChecks{
				PreApply: []plancheck.PlanCheck{planCheck},
			},
		})
		logStepName := step.PreConfig
		step.PreConfig = func() {
			logStepName()
			startStep()
			if setup != nil {
				setup()
			}
		}
		step.Check = resource.ComposeAggregateTestCheckFunc(checks...)

		return step
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: localTestProviderFactories(t),
		Steps: []resource.TestStep{
			policyStep("apply a policy",
				plancheck.ExpectResourceAction(bucketPolicyTestResource, plancheck.ResourceActionCreate), nil,
				checkStepRequests(1),
			),
			// The remote policy is rewritten outside Terraform with the same
			// meaning. Refresh reads it, keeps the configured text in state
			// and plans no changes.
			policyStep("equivalent remote JSON",
				plancheck.ExpectEmptyPlan(),
				func() { fake.setBucketPolicy(t, bucketPolicyTestBucket, bucketPolicyTestEquivalentPolicy) },
				checkStepRequests(0),
				func(_ *terraform.State) error {
					got := requestStatuses(fake.requests()[stepStart:], bucketPolicyTestBucket, opGetBucketPolicy)
					if len(got) == 0 || got[len(got)-1] != http.StatusOK {
						return fmt.Errorf("GetBucketPolicy statuses during refresh = %v, want a read that returns %d", got, http.StatusOK)
					}
					// Terraform didn't rewrite the remote policy.
					if stored, _ := fake.bucket(bucketPolicyTestBucket); stored.policy != bucketPolicyTestEquivalentPolicy {
						return fmt.Errorf("stored policy text changed to %q", stored.policy)
					}
					return nil
				},
			),
			// An action changed outside Terraform is drift. The unchanged
			// configuration plans an update, and applying it writes the
			// configured policy back.
			policyStep("correct a remotely changed action",
				plancheck.ExpectResourceAction(bucketPolicyTestResource, plancheck.ResourceActionUpdate),
				func() { fake.setBucketPolicy(t, bucketPolicyTestBucket, bucketPolicyTestDriftedPolicy) },
				checkStepRequests(1),
			),
			{
				// Import by bucket name. Import knows only the name, so the
				// policy in the imported state comes from the fake.
				// Terraform refreshes right after importing, so this state
				// is the result of ImportState followed by Read.
				// ImportStateVerify also compares it with the state the
				// earlier steps left.
				PreConfig:                            startStep,
				ResourceName:                         bucketPolicyTestResource,
				ImportState:                          true,
				ImportStateId:                        bucketPolicyTestBucket,
				ImportStateVerify:                    true,
				ImportStateVerifyIdentifierAttribute: "bucket",
				ImportStateCheck: func(states []*terraform.InstanceState) error {
					if len(states) != 1 {
						return fmt.Errorf("imported resources = %d, want 1", len(states))
					}
					attributes := states[0].Attributes
					if got := attributes["bucket"]; got != bucketPolicyTestBucket {
						return fmt.Errorf("imported bucket = %q, want %q", got, bucketPolicyTestBucket)
					}
					var imported objectstorage.PolicyDocument
					if err := json.Unmarshal([]byte(attributes["policy"]), &imported); err != nil {
						return fmt.Errorf("imported policy %q is not a policy: %w", attributes["policy"], err)
					}
					if !reflect.DeepEqual(imported, configured) {
						return fmt.Errorf("imported policy = %+v, want %+v", imported, configured)
					}
					// Import only reads.
					return checkStepRequests(0)(nil)
				},
			},
			// Removing the policy from the configuration destroys it and
			// leaves the bucket alone.
			func() resource.TestStep {
				step := createBucketTestStep(t.Context(), t, bucketTestStep{
					TestName:     "destroy the policy and keep the bucket",
					ResourceName: "test_bucket",
					Bucket:       bucket,
					ConfigPlanChecks: resource.ConfigPlanChecks{
						PreApply: []plancheck.PlanCheck{
							plancheck.ExpectResourceAction(bucketPolicyTestResource, plancheck.ResourceActionDestroy),
							plancheck.ExpectResourceAction(bucketPolicyTestBucketResource, plancheck.ResourceActionNoop),
						},
					},
				})
				logStepName := step.PreConfig
				step.PreConfig = func() {
					logStepName()
					startStep()
				}
				step.Check = func(state *terraform.State) error {
					if _, inState := state.RootModule().Resources[bucketPolicyTestResource]; inState {
						return fmt.Errorf("%s is still in state after it was destroyed", bucketPolicyTestResource)
					}
					requests := fake.requests()[stepStart:]
					if got := requestStatuses(requests, bucketPolicyTestBucket, opDeleteBucketPolicy); len(got) != 1 || got[0] != http.StatusNoContent {
						return fmt.Errorf("DeleteBucketPolicy statuses in this step = %v, want [%d]", got, http.StatusNoContent)
					}
					if got := len(requestStatuses(requests, bucketPolicyTestBucket, opDeleteBucket)); got != 0 {
						return fmt.Errorf("DeleteBucket requests in this step = %d, want 0", got)
					}
					stored, exists := fake.bucket(bucketPolicyTestBucket)
					if !exists {
						return fmt.Errorf("bucket %q is missing from the fake after its policy was destroyed", bucketPolicyTestBucket)
					}
					if stored.policy != "" {
						return fmt.Errorf("stored policy = %q, want none", stored.policy)
					}
					return nil
				}

				return step
			}(),
		},
	})

	// The final destroy removes the bucket, with no second policy delete.
	if _, exists := fake.bucket(bucketPolicyTestBucket); exists {
		t.Errorf("bucket %q still exists in the fake after destroy", bucketPolicyTestBucket)
	}
	if got := fake.count(opDeleteBucketPolicy); got != 1 {
		t.Errorf("DeleteBucketPolicy requests = %d, want 1", got)
	}
}
