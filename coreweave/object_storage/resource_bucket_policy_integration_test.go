package objectstorage_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"regexp"
	"slices"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	objectstorage "github.com/coreweave/terraform-provider-coreweave/coreweave/object_storage"
	"github.com/coreweave/terraform-provider-coreweave/internal/testutil"
	"github.com/hashicorp/terraform-plugin-framework/attr"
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

	// bucketPolicyTestDocumentPolicy is the JSON the data source emits for
	// bucketPolicyTestDocument. It is written by hand, so the test doesn't
	// take the data source's own builder as the expectation. The data
	// source writes a single-value action or resource as a plain string.
	bucketPolicyTestDocumentPolicy = `{"Version":"2012-10-17","Statement":[` +
		`{"Sid":"allow-read","Effect":"Allow","Principal":{"CW":["*"]},"Action":["s3:GetObject","s3:ListBucket"],"Resource":["arn:aws:s3:::tf-acc-objs-bucket-policy","arn:aws:s3:::tf-acc-objs-bucket-policy/*"]},` +
		`{"Sid":"deny-list-outside-projects","Effect":"Deny","Principal":{"CW":["*"]},"Action":"s3:ListBucket","Resource":"arn:aws:s3:::tf-acc-objs-bucket-policy","Condition":{"StringNotEquals":{"s3:prefix":["projects"]}}}]}`
)

// bucketPolicyTestDocument is a representative input of the
// coreweave_object_storage_bucket_policy_document data source: two
// statements with different effects, several actions and resources, a
// principal and a condition.
func bucketPolicyTestDocument() *objectstorage.BucketPolicyDocumentModel {
	stringList := func(values ...string) types.List {
		elements := make([]attr.Value, len(values))
		for i, value := range values {
			elements[i] = types.StringValue(value)
		}
		return types.ListValueMust(types.StringType, elements)
	}
	anyCoreWeavePrincipal := types.MapValueMust(types.ListType{ElemType: types.StringType}, map[string]attr.Value{
		"CW": stringList("*"),
	})
	bucketARN := "arn:aws:s3:::" + bucketPolicyTestBucket

	return &objectstorage.BucketPolicyDocumentModel{
		Version: types.StringValue("2012-10-17"),
		Statement: []objectstorage.StatementModel{
			{
				Sid:       types.StringValue("allow-read"),
				Effect:    types.StringValue("Allow"),
				Action:    stringList("s3:GetObject", "s3:ListBucket"),
				Resource:  stringList(bucketARN, bucketARN+"/*"),
				Principal: anyCoreWeavePrincipal,
			},
			{
				Sid:       types.StringValue("deny-list-outside-projects"),
				Effect:    types.StringValue("Deny"),
				Action:    stringList("s3:ListBucket"),
				Resource:  stringList(bucketARN),
				Principal: anyCoreWeavePrincipal,
				Condition: types.MapValueMust(types.MapType{ElemType: types.StringType}, map[string]attr.Value{
					"StringNotEquals": types.MapValueMust(types.StringType, map[string]attr.Value{
						"s3:prefix": types.StringValue("projects"),
					}),
				}),
			},
		},
	}
}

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

	// steps tracks the requests of the current step, so a step's checks
	// count only its own requests.
	steps := &fakeS3Steps{fake: fake}
	// deniedStepStart is how many requests the fake had received when the
	// denied-read step started.
	var deniedStepStart int
	// checkStepRequests checks the PutBucketPolicy requests the current step
	// sent, and that the fake stores the wanted policy after it.
	//
	// A write body is compared with want as plain JSON, so a field the
	// provider adds or drops fails the check even when PolicyDocument
	// doesn't know the field. The stored policy is compared by meaning,
	// because a step may have rewritten it as equivalent JSON.
	checkStepRequests := func(want string, wantPuts int) resource.TestCheckFunc {
		return func(_ *terraform.State) error {
			var wantJSON any
			if err := json.Unmarshal([]byte(want), &wantJSON); err != nil {
				return fmt.Errorf("wanted policy %q is not JSON: %w", want, err)
			}
			puts := 0
			for _, request := range steps.requests() {
				if request.Operation != opPutBucketPolicy {
					continue
				}
				puts++
				if request.Bucket != bucketPolicyTestBucket {
					return fmt.Errorf("PutBucketPolicy addressed bucket %q, want %q", request.Bucket, bucketPolicyTestBucket)
				}
				var sentJSON any
				if err := json.Unmarshal([]byte(request.Body), &sentJSON); err != nil {
					return fmt.Errorf("PutBucketPolicy body %q is not JSON: %w", request.Body, err)
				}
				if !reflect.DeepEqual(sentJSON, wantJSON) {
					return fmt.Errorf("PutBucketPolicy sent %s, want %s", request.Body, want)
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
			if wantPolicy := mustParseBucketPolicy(t, want); !reflect.DeepEqual(remote, wantPolicy) {
				return fmt.Errorf("stored policy = %+v, want %+v", remote, wantPolicy)
			}
			return nil
		}
	}
	// firstPolicyReadFails checks that the step's first GetBucketPolicy,
	// which is the read Terraform's refresh sends, got a 404 with the wanted
	// S3 error code. A missing policy and a missing bucket both answer 404,
	// so only the code tells which of the two the provider handled.
	firstPolicyReadFails := func(wantCode string) resource.TestCheckFunc {
		return func(_ *terraform.State) error {
			for _, request := range steps.requests() {
				if request.Bucket != bucketPolicyTestBucket || request.Operation != opGetBucketPolicy {
					continue
				}
				if request.Status != http.StatusNotFound || request.ErrorCode != wantCode {
					return fmt.Errorf("first GetBucketPolicy in this step returned %d %s, want %d %s",
						request.Status, request.ErrorCode, http.StatusNotFound, wantCode)
				}
				return nil
			}
			return fmt.Errorf("this step sent no GetBucketPolicy")
		}
	}
	// policyStep applies the configured policy. createBucketPolicyTestStep
	// renders the bucket and its policy and checks the policy's bucket and
	// exact policy text in state.
	bucket := objectstorage.BucketResourceModel{
		Name: types.StringValue(bucketPolicyTestBucket),
		Zone: types.StringValue(testutil.AcceptanceTestZone),
		Tags: types.MapNull(types.StringType),
	}
	policyStep := func(name string, planChecks []plancheck.PlanCheck, setup func(), checks ...resource.TestCheckFunc) resource.TestStep {
		return steps.inStep(createBucketPolicyTestStep(t.Context(), t, bucketPolicyTestStep{
			name:         name,
			resourceName: "test",
			bucket:       bucket,
			rawPolicy:    aws.String(bucketPolicyTestPolicy),
			configPlanChecks: resource.ConfigPlanChecks{
				PreApply: planChecks,
			},
		}), setup, checks...)
	}
	// expectActions expects the plan to hold these actions for the policy
	// and for its bucket.
	expectActions := func(policy, bucket plancheck.ResourceActionType) []plancheck.PlanCheck {
		return []plancheck.PlanCheck{
			plancheck.ExpectResourceAction(bucketPolicyTestResource, policy),
			plancheck.ExpectResourceAction(bucketPolicyTestBucketResource, bucket),
		}
	}
	expectEmptyPlan := []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}
	// failedReadStep runs the unchanged configuration after setup makes the
	// policy unreadable, and expects Terraform to stop with an error that
	// matches pattern. A step that errors as expected runs no checks; the
	// step after it checks that the policy is still in state.
	//
	// The error stops the step during refresh, before any plan check runs.
	// The empty-plan check matters only if the error doesn't happen: the
	// step then fails on the missing error, whatever the plan holds.
	failedReadStep := func(name, pattern string, setup func()) resource.TestStep {
		step := policyStep(name, expectEmptyPlan, setup)
		step.ExpectError = regexp.MustCompile(pattern)

		return step
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: localTestProviderFactories(t),
		Steps: []resource.TestStep{
			policyStep("apply a policy",
				expectActions(plancheck.ResourceActionCreate, plancheck.ResourceActionCreate), nil,
				checkStepRequests(bucketPolicyTestPolicy, 1),
			),
			// The remote policy is rewritten outside Terraform with the same
			// meaning. Refresh reads it, keeps the configured text in state
			// and plans no changes.
			policyStep("equivalent remote JSON",
				expectEmptyPlan,
				func() { fake.setBucketPolicy(t, bucketPolicyTestBucket, bucketPolicyTestEquivalentPolicy) },
				checkStepRequests(bucketPolicyTestPolicy, 0),
				func(_ *terraform.State) error {
					got := requestStatuses(steps.requests(), bucketPolicyTestBucket, opGetBucketPolicy)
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
			{
				// An action changed outside Terraform is drift. Refresh
				// alone stores the remote policy in state as it is and
				// writes nothing, so the plan that follows isn't empty.
				PreConfig: func() {
					steps.begin()
					fake.setBucketPolicy(t, bucketPolicyTestBucket, bucketPolicyTestDriftedPolicy)
				},
				RefreshState:       true,
				ExpectNonEmptyPlan: true,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(bucketPolicyTestResource, "policy", bucketPolicyTestDriftedPolicy),
					func(_ *terraform.State) error {
						if got := len(requestStatuses(steps.requests(), bucketPolicyTestBucket, opPutBucketPolicy)); got != 0 {
							return fmt.Errorf("PutBucketPolicy requests during refresh = %d, want 0", got)
						}
						return nil
					},
				),
			},
			// The unchanged configuration then plans an update, and
			// applying it writes the configured policy back.
			policyStep("correct a remotely changed action",
				expectActions(plancheck.ResourceActionUpdate, plancheck.ResourceActionNoop), nil,
				checkStepRequests(bucketPolicyTestPolicy, 1),
			),
			{
				// Import by bucket name. Import knows only the name, so the
				// policy in the imported state comes from the fake.
				// Terraform refreshes right after importing, so this state
				// is the result of ImportState followed by Read.
				// ImportStateVerify also compares it with the state the
				// earlier steps left.
				PreConfig:                            steps.begin,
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
					return checkStepRequests(bucketPolicyTestPolicy, 0)(nil)
				},
			},
			// The policy is deleted outside Terraform. Refresh gets
			// NoSuchBucketPolicy and drops the policy from state without an
			// error, so the unchanged configuration plans to create it. The
			// bucket is untouched.
			policyStep("recreate a policy deleted remotely",
				expectActions(plancheck.ResourceActionCreate, plancheck.ResourceActionNoop),
				func() { fake.setBucketPolicy(t, bucketPolicyTestBucket, "") },
				firstPolicyReadFails("NoSuchBucketPolicy"),
				checkStepRequests(bucketPolicyTestPolicy, 1),
			),
			// The bucket is deleted outside Terraform. The policy read gets
			// NoSuchBucket and the policy drops from state the same way.
			// The bucket drops from state too, so both are created again.
			policyStep("recreate a policy whose bucket was deleted remotely",
				expectActions(plancheck.ResourceActionCreate, plancheck.ResourceActionCreate),
				func() { fake.deleteBucket(t, bucketPolicyTestBucket) },
				firstPolicyReadFails("NoSuchBucket"),
				checkStepRequests(bucketPolicyTestPolicy, 1),
			),
			// A denied read doesn't mean the policy is gone. Refresh reports
			// the error. CoreWeave Object Storage answers a denied request
			// with 403, code Forbidden and message AccessDenied.
			failedReadStep("report a denied read",
				`(?s)S3 GetBucketPolicy failed on bucket.*AccessDenied`,
				func() {
					deniedStepStart = len(fake.requests())
					fake.failNext(opGetBucketPolicy, http.StatusForbidden, "Forbidden", "AccessDenied")
				},
			),
			// A remote document that isn't a policy is reported too. This
			// step reads the policy at all only because the denied read
			// left it in state.
			failedReadStep("report a malformed remote policy",
				`Failed to normalize S3 Bucket Policy`,
				func() {
					// The denied step can't run checks, so its requests are
					// checked here, before this step sends any: the denied
					// read was its only policy read, with no retry.
					denied := fake.requests()[deniedStepStart:]
					if got := requestStatuses(denied, bucketPolicyTestBucket, opGetBucketPolicy); !slices.Equal(got, []int{http.StatusForbidden}) {
						t.Errorf("GetBucketPolicy statuses in the denied step = %v, want [%d]", got, http.StatusForbidden)
					}
					fake.setBucketPolicy(t, bucketPolicyTestBucket, `{"Version":`)
				},
			),
			// The policy is still in state after both failed reads. Once the
			// remote policy is readable again, Terraform plans no changes
			// and doesn't write it again.
			//
			// Terraform itself keeps the saved state when a read reports an
			// error, so this step can't tell what state the provider
			// returned with the error. TestBucketPolicyFailedReadKeepsState
			// checks that directly.
			policyStep("keep the policy in state after failed reads",
				expectEmptyPlan,
				func() { fake.setBucketPolicy(t, bucketPolicyTestBucket, bucketPolicyTestPolicy) },
				checkStepRequests(bucketPolicyTestPolicy, 0),
			),
			// The policy now comes from the policy document data source.
			// createBucketPolicyTestStep renders the data source and checks
			// that state holds its JSON. The write carries exactly the JSON
			// the document describes, and the plan after the apply is empty.
			steps.inStep(createBucketPolicyTestStep(t.Context(), t, bucketPolicyTestStep{
				name:         "apply a policy built by the policy document data source",
				resourceName: "test",
				bucket:       bucket,
				policyDoc:    bucketPolicyTestDocument(),
				configPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(bucketPolicyTestResource, plancheck.ResourceActionUpdate),
					},
				},
			}), nil, checkStepRequests(bucketPolicyTestDocumentPolicy, 1)),
			// Removing the policy from the configuration destroys it and
			// leaves the bucket alone.
			steps.inStep(createBucketTestStep(t.Context(), t, bucketTestStep{
				TestName:     "destroy the policy and keep the bucket",
				ResourceName: "test_bucket",
				Bucket:       bucket,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(bucketPolicyTestResource, plancheck.ResourceActionDestroy),
						plancheck.ExpectResourceAction(bucketPolicyTestBucketResource, plancheck.ResourceActionNoop),
					},
				},
			}), nil, func(state *terraform.State) error {
				if _, inState := state.RootModule().Resources[bucketPolicyTestResource]; inState {
					return fmt.Errorf("%s is still in state after it was destroyed", bucketPolicyTestResource)
				}
				requests := steps.requests()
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
			}),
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
