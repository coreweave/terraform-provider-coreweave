package objectstorage_test

import (
	"encoding/xml"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"testing"

	objectstorage "github.com/coreweave/terraform-provider-coreweave/coreweave/object_storage"
	"github.com/coreweave/terraform-provider-coreweave/internal/testutil"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

const (
	bucketVersioningTestBucket         = "tf-acc-objs-bucket-versioning"
	bucketVersioningTestResource       = "coreweave_object_storage_bucket_versioning.test"
	bucketVersioningTestBucketResource = "coreweave_object_storage_bucket.test_bucket"
	bucketVersioningTestStatusAttr     = "versioning_configuration.status"

	versioningEnabled   = "Enabled"
	versioningSuspended = "Suspended"
)

// TestObjectStorageBucketVersioningLifecycle runs bucket versioning through
// Terraform against the local S3 fake.
//
// Readback timeouts stay covered by
// resource_bucket_convergence_boundary_unit_test.go.
func TestObjectStorageBucketVersioningLifecycle(t *testing.T) {
	fake := newFakeObjectStorage(t, testutil.AcceptanceTestZone)

	// steps tracks the requests of the current step, so a step's checks
	// count only its own requests.
	steps := &fakeS3Steps{fake: fake}
	// checkStepRequests checks the PutBucketVersioning requests the current
	// step sent, and that the fake stores status after it. Every write must
	// address the bucket, carry status and succeed.
	checkStepRequests := func(status string, wantPuts int) resource.TestCheckFunc {
		return func(_ *terraform.State) error {
			puts := 0
			for _, request := range steps.requests() {
				if request.Operation != opPutBucketVersioning {
					continue
				}
				puts++
				if request.Bucket != bucketVersioningTestBucket {
					return fmt.Errorf("PutBucketVersioning addressed bucket %q, want %q", request.Bucket, bucketVersioningTestBucket)
				}
				var sent struct {
					Status string `xml:"Status"`
				}
				if err := xml.Unmarshal([]byte(request.Body), &sent); err != nil {
					return fmt.Errorf("PutBucketVersioning body %q is not XML: %w", request.Body, err)
				}
				if sent.Status != status {
					return fmt.Errorf("PutBucketVersioning sent status %q, want %q", sent.Status, status)
				}
				if request.Status != http.StatusOK {
					return fmt.Errorf("PutBucketVersioning returned %d, want %d", request.Status, http.StatusOK)
				}
			}
			if puts != wantPuts {
				return fmt.Errorf("PutBucketVersioning requests in this step = %d, want %d", puts, wantPuts)
			}

			stored, exists := fake.bucket(bucketVersioningTestBucket)
			if !exists {
				return fmt.Errorf("bucket %q is missing from the fake", bucketVersioningTestBucket)
			}
			if stored.versioning != status {
				return fmt.Errorf("stored versioning status = %q, want %q", stored.versioning, status)
			}
			return nil
		}
	}
	// versioningStep applies a versioning status.
	// createBucketVersioningTestStep renders the bucket and its versioning,
	// and checks the versioning's bucket and status in state.
	bucket := objectstorage.BucketResourceModel{
		Name: types.StringValue(bucketVersioningTestBucket),
		Zone: types.StringValue(testutil.AcceptanceTestZone),
		Tags: types.MapNull(types.StringType),
	}
	versioningStep := func(name, status string, planChecks []plancheck.PlanCheck, setup func(), checks ...resource.TestCheckFunc) resource.TestStep {
		return steps.inStep(createBucketVersioningTestStep(t.Context(), t, bucketVersioningTestConfig{
			name:             name,
			resourceName:     "test",
			bucket:           bucket,
			bucketVersioning: objectstorage.VersioningConfigurationModel{Status: types.StringValue(status)},
			configPlanChecks: resource.ConfigPlanChecks{
				PreApply: planChecks,
			},
		}), setup, checks...)
	}
	// expectActions expects the plan to hold these actions for the
	// versioning and for its bucket.
	expectActions := func(versioning, bucket plancheck.ResourceActionType) []plancheck.PlanCheck {
		return []plancheck.PlanCheck{
			plancheck.ExpectResourceAction(bucketVersioningTestResource, versioning),
			plancheck.ExpectResourceAction(bucketVersioningTestBucketResource, bucket),
		}
	}

	expectEmptyPlan := []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}
	// destroyStep removes the versioning from the configuration and keeps
	// the bucket, in state and in the fake.
	destroyStep := func(name string, setup func(), checks ...resource.TestCheckFunc) resource.TestStep {
		checks = append([]resource.TestCheckFunc{func(state *terraform.State) error {
			if _, inState := state.RootModule().Resources[bucketVersioningTestResource]; inState {
				return fmt.Errorf("%s is still in state after it was destroyed", bucketVersioningTestResource)
			}
			if got := len(requestStatuses(steps.requests(), bucketVersioningTestBucket, opDeleteBucket)); got != 0 {
				return fmt.Errorf("DeleteBucket requests in this step = %d, want 0", got)
			}
			if _, exists := fake.bucket(bucketVersioningTestBucket); !exists {
				return fmt.Errorf("bucket %q is missing from the fake after its versioning was destroyed", bucketVersioningTestBucket)
			}
			return nil
		}}, checks...)

		return steps.inStep(createBucketTestStep(t.Context(), t, bucketTestStep{
			TestName:     name,
			ResourceName: "test_bucket",
			Bucket:       bucket,
			ConfigPlanChecks: resource.ConfigPlanChecks{
				PreApply: expectActions(plancheck.ResourceActionDestroy, plancheck.ResourceActionNoop),
			},
		}), setup, checks...)
	}
	// deniedStepStart is how many requests the fake had received when the
	// denied-read step started.
	var deniedStepStart int

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: localTestProviderFactories(t),
		Steps: []resource.TestStep{
			versioningStep("enable versioning", versioningEnabled,
				expectActions(plancheck.ResourceActionCreate, plancheck.ResourceActionCreate), nil,
				checkStepRequests(versioningEnabled, 1),
			),
			versioningStep("suspend versioning", versioningSuspended,
				expectActions(plancheck.ResourceActionUpdate, plancheck.ResourceActionNoop), nil,
				checkStepRequests(versioningSuspended, 1),
			),
			// The unchanged configuration refreshes to the same status,
			// plans no changes and writes nothing.
			versioningStep("refresh a matching configuration", versioningSuspended,
				expectEmptyPlan, nil,
				checkStepRequests(versioningSuspended, 0),
				func(_ *terraform.State) error {
					got := requestStatuses(steps.requests(), bucketVersioningTestBucket, opGetBucketVersioning)
					if len(got) == 0 || slices.ContainsFunc(got, func(status int) bool { return status != http.StatusOK }) {
						return fmt.Errorf("GetBucketVersioning statuses during refresh = %v, want only %d", got, http.StatusOK)
					}
					return nil
				},
			),
			{
				// A status changed outside Terraform is drift. Refresh alone
				// stores the remote status in state and writes nothing, so
				// the plan that follows isn't empty.
				PreConfig: func() {
					steps.begin()
					fake.setBucketVersioning(t, bucketVersioningTestBucket, versioningEnabled)
				},
				RefreshState:       true,
				ExpectNonEmptyPlan: true,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(bucketVersioningTestResource, bucketVersioningTestStatusAttr, versioningEnabled),
					checkStepRequests(versioningEnabled, 0),
				),
			},
			// The unchanged configuration then plans an update, and
			// applying it writes the configured status back.
			versioningStep("correct a remotely changed status", versioningSuspended,
				expectActions(plancheck.ResourceActionUpdate, plancheck.ResourceActionNoop), nil,
				checkStepRequests(versioningSuspended, 1),
			),
			{
				// Import by bucket name. Import knows only the name, so the
				// status in the imported state comes from the fake.
				// ImportStateVerify also compares it with the state the
				// earlier steps left.
				PreConfig:                            steps.begin,
				ResourceName:                         bucketVersioningTestResource,
				ImportState:                          true,
				ImportStateId:                        bucketVersioningTestBucket,
				ImportStateVerify:                    true,
				ImportStateVerifyIdentifierAttribute: "bucket",
				ImportStateCheck: func(states []*terraform.InstanceState) error {
					if len(states) != 1 {
						return fmt.Errorf("imported resources = %d, want 1", len(states))
					}
					attributes := states[0].Attributes
					if got := attributes["bucket"]; got != bucketVersioningTestBucket {
						return fmt.Errorf("imported bucket = %q, want %q", got, bucketVersioningTestBucket)
					}
					if got := attributes[bucketVersioningTestStatusAttr]; got != versioningSuspended {
						return fmt.Errorf("imported status = %q, want %q", got, versioningSuspended)
					}
					// Import only reads.
					return checkStepRequests(versioningSuspended, 0)(nil)
				},
			},
			// A failed read is reported with the S3 error. CoreWeave Object
			// Storage answers a denied request with 403, code Forbidden and
			// message AccessDenied. A step that errors as expected runs no
			// checks, so the next step checks this step's requests.
			//
			// The error stops the step during refresh, before any plan
			// check runs. The empty-plan check matters only if the error
			// doesn't happen: the step then fails on the missing error.
			func() resource.TestStep {
				step := versioningStep("report a denied read", versioningSuspended, expectEmptyPlan, func() {
					deniedStepStart = len(fake.requests())
					fake.failNext(opGetBucketVersioning, http.StatusForbidden, "Forbidden", "AccessDenied")
				})
				step.ExpectError = regexp.MustCompile(`(?s)S3 GetBucketVersioning failed on bucket.*AccessDenied`)

				return step
			}(),
			// The versioning is still in state after the failed read. Once
			// the status is readable again, Terraform plans no changes and
			// writes nothing.
			versioningStep("keep the versioning in state after a failed read", versioningSuspended,
				expectEmptyPlan,
				func() {
					// The denied read was the denied step's only versioning
					// request: no retry and no write.
					denied := fake.requests()[deniedStepStart:]
					if got := requestStatuses(denied, bucketVersioningTestBucket, opGetBucketVersioning); !slices.Equal(got, []int{http.StatusForbidden}) {
						t.Errorf("GetBucketVersioning statuses in the denied step = %v, want [%d]", got, http.StatusForbidden)
					}
					if got := len(requestStatuses(denied, bucketVersioningTestBucket, opPutBucketVersioning)); got != 0 {
						t.Errorf("PutBucketVersioning requests in the denied step = %d, want 0", got)
					}
				},
				checkStepRequests(versioningSuspended, 0),
			),
			// Versioning is enabled again, so the destroy that follows has
			// to change the status.
			versioningStep("enable versioning again", versioningEnabled,
				expectActions(plancheck.ResourceActionUpdate, plancheck.ResourceActionNoop), nil,
				checkStepRequests(versioningEnabled, 1),
			),
			// S3 can't return a bucket to the unversioned state, so destroy
			// suspends versioning. The bucket stays.
			destroyStep("destroy the versioning and keep the bucket", nil,
				checkStepRequests(versioningSuspended, 1),
			),
			versioningStep("enable versioning on the kept bucket", versioningEnabled,
				expectActions(plancheck.ResourceActionCreate, plancheck.ResourceActionNoop), nil,
				checkStepRequests(versioningEnabled, 1),
			),
			// The bucket is gone when the destroy's write arrives: the
			// write gets NoSuchBucket. Destroy reports no error and the
			// versioning leaves state. The fake fails only that one write,
			// so its bucket is still there for the checks and the cleanup.
			destroyStep("destroy the versioning when its bucket is gone",
				func() {
					fake.failNext(opPutBucketVersioning, http.StatusNotFound, "NoSuchBucket", "The specified bucket does not exist")
				},
				func(_ *terraform.State) error {
					var writes []fakeS3Request
					for _, request := range steps.requests() {
						if request.Operation == opPutBucketVersioning {
							writes = append(writes, request)
						}
					}
					if len(writes) != 1 || writes[0].Status != http.StatusNotFound || writes[0].ErrorCode != "NoSuchBucket" {
						return fmt.Errorf("PutBucketVersioning requests in this step = %+v, want one that returned %d NoSuchBucket", writes, http.StatusNotFound)
					}
					return nil
				},
			),
		},
	})

	// The versioning was out of state before the final destroy, which
	// removes the bucket and sends no further versioning write: enable,
	// suspend, correct, enable, destroy, enable, destroy.
	if _, exists := fake.bucket(bucketVersioningTestBucket); exists {
		t.Errorf("bucket %q still exists in the fake after destroy", bucketVersioningTestBucket)
	}
	if got := fake.count(opPutBucketVersioning); got != 7 {
		t.Errorf("PutBucketVersioning requests = %d, want 7", got)
	}
}

// TestObjectStorageBucketVersioningUnversionedBucket imports the versioning
// of a bucket that never had versioning turned on.
//
// It records a known provider defect. The status attribute's documentation
// allows Disabled only for an unversioned bucket. S3 reports no status at all
// for such a bucket, and the provider stores that as an empty status, so a
// configuration that says Disabled never matches the state and always plans
// an update. When the defect is fixed, the plan becomes empty: update this
// test then.
func TestObjectStorageBucketVersioningUnversionedBucket(t *testing.T) {
	const bucket = "tf-acc-objs-bucket-unversioned"

	fake := newFakeObjectStorage(t, testutil.AcceptanceTestZone)
	// The bucket exists outside Terraform and is unversioned.
	fake.addBucket(t, bucket, testutil.AcceptanceTestZone, nil)

	config := objectstorage.MustRenderBucketVersioningResource(t.Context(), "test", &objectstorage.BucketVersioningResourceModel{
		Bucket:                  types.StringValue(fmt.Sprintf("%q", bucket)),
		VersioningConfiguration: objectstorage.VersioningConfigurationModel{Status: types.StringValue("Disabled")},
	})

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: localTestProviderFactories(t),
		Steps: []resource.TestStep{
			{
				// The fake answers as CoreWeave Object Storage does for an
				// unversioned bucket: 200 with no status.
				Config:             config,
				ResourceName:       bucketVersioningTestResource,
				ImportState:        true,
				ImportStateId:      bucket,
				ImportStatePersist: true,
				ImportStateCheck: func(states []*terraform.InstanceState) error {
					if len(states) != 1 {
						return fmt.Errorf("imported resources = %d, want 1", len(states))
					}
					attributes := states[0].Attributes
					if got := attributes["bucket"]; got != bucket {
						return fmt.Errorf("imported bucket = %q, want %q", got, bucket)
					}
					// Known defect: the status is empty, which a Disabled
					// configuration doesn't match. A null status has no key
					// here, so the key must be present.
					if got, present := attributes[bucketVersioningTestStatusAttr]; !present || got != "" {
						return fmt.Errorf("imported status = %q (present: %t), want an explicitly empty status", got, present)
					}
					requests := fake.requests()
					if got := requestStatuses(requests, bucket, opGetBucketVersioning); len(got) == 0 || slices.ContainsFunc(got, func(status int) bool { return status != http.StatusOK }) {
						return fmt.Errorf("GetBucketVersioning statuses during import = %v, want only %d", got, http.StatusOK)
					}
					if got := len(requestStatuses(requests, bucket, opPutBucketVersioning)); got != 0 {
						return fmt.Errorf("PutBucketVersioning requests during import = %d, want 0", got)
					}
					return nil
				},
			},
			{
				// Known defect: a Disabled configuration, which the
				// documentation allows for this bucket, plans an update of
				// the imported state instead of no changes.
				// The plan is not applied. A plan-only step runs no Check.
				Config:             config,
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PostApplyPostRefresh: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(bucketVersioningTestResource, plancheck.ResourceActionUpdate),
					},
				},
			},
		},
	})

	// The final destroy sends the only write, and leaves the bucket, which
	// Terraform never managed.
	if got := fake.count(opPutBucketVersioning); got != 1 {
		t.Errorf("PutBucketVersioning requests = %d, want 1", got)
	}
	if _, exists := fake.bucket(bucket); !exists {
		t.Errorf("bucket %q is missing from the fake after destroy", bucket)
	}
}
