package objectstorage_test

import (
	"fmt"
	"maps"
	"net/http"
	"testing"

	objectstorage "github.com/coreweave/terraform-provider-coreweave/coreweave/object_storage"
	"github.com/coreweave/terraform-provider-coreweave/internal/testutil"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

const (
	bucketLifecycleTestBucket = "tf-acc-objs-bucket-lifecycle"
	// bucketLifecycleTestZone differs from the fake's default zone, so the
	// zone in state can only come from the provider's create request.
	bucketLifecycleTestZone = "US-WEST-01A"
	bucketLifecycleFakeZone = "US-EAST-04A"
	// bucketLifecycleUnmanagedBucket exists in the fake but not in the
	// Terraform configuration.
	bucketLifecycleUnmanagedBucket = "tf-acc-objs-bucket-unmanaged"
	bucketLifecycleResource        = "coreweave_object_storage_bucket.test"
	bucketLifecycleTagsCount       = "tags.%"
)

// bucketLifecycleModel returns the test bucket with tags. Nil tags leave the
// tags attribute out, and an empty map sets it to an empty map.
func bucketLifecycleModel(tags map[string]string) objectstorage.BucketResourceModel {
	model := objectstorage.BucketResourceModel{
		Name: types.StringValue(bucketLifecycleTestBucket),
		Zone: types.StringValue(bucketLifecycleTestZone),
		Tags: types.MapNull(types.StringType),
	}
	if tags != nil {
		values := make(map[string]attr.Value, len(tags))
		for key, value := range tags {
			values[key] = types.StringValue(value)
		}
		model.Tags = types.MapValueMust(types.StringType, values)
	}

	return model
}

// TestObjectStorageBucketLifecycle runs a tagged bucket through Terraform
// against the local S3 fake.
//
// Ambiguous creates and keeping the bucket identity when readiness times out
// are covered at the Go boundary by TestCreateBucketSafely,
// TestCreateBucketSafelyReconcilesHTTPAttemptTimeout and
// TestBucketCreateRetainsIdentityWhenReadinessTimesOut, so this test doesn't
// repeat them.
func TestObjectStorageBucketLifecycle(t *testing.T) {
	fake := newFakeObjectStorage(t, bucketLifecycleFakeZone)

	// A bucket Terraform doesn't manage shares the account for the whole
	// test. No step may touch it.
	unmanagedTags := map[string]string{"owner": "someone-else"}
	fake.addBucket(t, bucketLifecycleUnmanagedBucket, bucketLifecycleTestZone, unmanagedTags)

	var (
		initialTags = map[string]string{"team": "cloud-api", "env": "test"}
		// changedTags changes one value, removes one key and adds one key.
		changedTags = map[string]string{"team": "platform", "owner": "storage"}
		driftedTags = map[string]string{"team": "changed-outside-terraform", "extra": "unmanaged"}
	)

	// stepStart is how many requests the fake had received when the current
	// step started. Every step sets it in PreConfig, so a step's checks count
	// only its own requests.
	var stepStart int
	startStep := func() { stepStart = len(fake.requests()) }
	// checkStepRequests checks how many requests for each tagging write
	// operation the current step sent, and the tags the fake stores after it.
	checkStepRequests := func(wantPuts, wantDeletes int, wantStored map[string]string) resource.TestCheckFunc {
		return func(_ *terraform.State) error {
			requests := fake.requests()[stepStart:]
			if got := len(requestStatuses(requests, bucketLifecycleTestBucket, opPutBucketTagging)); got != wantPuts {
				return fmt.Errorf("PutBucketTagging requests in this step = %d, want %d", got, wantPuts)
			}
			if got := len(requestStatuses(requests, bucketLifecycleTestBucket, opDeleteBucketTagging)); got != wantDeletes {
				return fmt.Errorf("DeleteBucketTagging requests in this step = %d, want %d", got, wantDeletes)
			}

			stored, exists := fake.bucket(bucketLifecycleTestBucket)
			if !exists {
				return fmt.Errorf("bucket %q is missing from the fake", bucketLifecycleTestBucket)
			}
			if !maps.Equal(stored.tags, wantStored) {
				return fmt.Errorf("stored tags = %v, want %v", stored.tags, wantStored)
			}
			return nil
		}
	}
	// bucketStep applies the bucket with tags. createBucketTestStep renders
	// the configuration and checks the name, zone and tags in state.
	// setup, when not nil, runs before the step to change the fake outside
	// Terraform. checks run after the apply.
	bucketStep := func(name string, tags map[string]string, planCheck plancheck.PlanCheck, setup func(), checks ...resource.TestCheckFunc) resource.TestStep {
		step := createBucketTestStep(t.Context(), t, bucketTestStep{
			TestName:     name,
			ResourceName: "test",
			Bucket:       bucketLifecycleModel(tags),
			ConfigPlanChecks: resource.ConfigPlanChecks{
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
	expectAction := func(action plancheck.ResourceActionType) plancheck.PlanCheck {
		return plancheck.ExpectResourceAction(bucketLifecycleResource, action)
	}
	addTagsOutsideTerraform := func() {
		fake.setBucketTags(t, bucketLifecycleTestBucket, driftedTags)
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: localTestProviderFactories(t),
		Steps: []resource.TestStep{
			bucketStep("apply a tagged bucket", initialTags, expectAction(plancheck.ResourceActionCreate), nil,
				checkStepRequests(1, 0, initialTags),
				func(_ *terraform.State) error {
					// The provider asked for this name and zone.
					stored, _ := fake.bucket(bucketLifecycleTestBucket)
					if stored.zone != bucketLifecycleTestZone {
						return fmt.Errorf("requested zone = %q, want %q", stored.zone, bucketLifecycleTestZone)
					}
					if got := fake.count(opCreateBucket); got != 1 {
						return fmt.Errorf("CreateBucket requests = %d, want 1", got)
					}
					return nil
				},
			),
			// Refresh reads the name, zone and tags back from the fake, and
			// the same configuration plans no changes.
			bucketStep("refresh to an empty plan", initialTags, plancheck.ExpectEmptyPlan(), nil,
				checkStepRequests(0, 0, initialTags),
				func(_ *terraform.State) error {
					// Refresh read the tags during this step. Create also
					// reads them, so earlier requests don't count.
					got := requestStatuses(fake.requests()[stepStart:], bucketLifecycleTestBucket, opGetBucketTagging)
					if len(got) == 0 || got[len(got)-1] != http.StatusOK {
						return fmt.Errorf("GetBucketTagging statuses during refresh = %v, want a read that returns %d", got, http.StatusOK)
					}
					return nil
				},
			),
			// One write replaces the whole tag set.
			bucketStep("change the tags", changedTags, expectAction(plancheck.ResourceActionUpdate), nil,
				checkStepRequests(1, 0, changedTags),
			),
			// Tags changed outside Terraform are drift. Refresh reads them,
			// so the unchanged configuration plans an update, and applying
			// it restores the configured tags.
			bucketStep("restore tags after remote drift", changedTags, expectAction(plancheck.ResourceActionUpdate), addTagsOutsideTerraform,
				checkStepRequests(1, 0, changedTags),
			),
			{
				// Import by bucket name. Import knows only the name, so the
				// zone and tags in the imported state come from the fake.
				// Terraform refreshes right after importing, so this state
				// is the result of ImportState followed by Read.
				// ImportStateVerify also compares it with the state the
				// earlier steps left.
				PreConfig:                            startStep,
				ResourceName:                         bucketLifecycleResource,
				ImportState:                          true,
				ImportStateId:                        bucketLifecycleTestBucket,
				ImportStateVerify:                    true,
				ImportStateVerifyIdentifierAttribute: "name",
				ImportStateCheck: func(states []*terraform.InstanceState) error {
					if len(states) != 1 {
						return fmt.Errorf("imported resources = %d, want 1", len(states))
					}
					want := map[string]string{
						"name":                   bucketLifecycleTestBucket,
						"zone":                   bucketLifecycleTestZone,
						bucketLifecycleTagsCount: fmt.Sprint(len(changedTags)),
					}
					for key, value := range changedTags {
						want["tags."+key] = value
					}
					// The tag count rules out tags beyond the wanted ones.
					for key, value := range want {
						if got := states[0].Attributes[key]; got != value {
							return fmt.Errorf("imported %s = %q, want %q", key, got, value)
						}
					}
					// Import only reads.
					return checkStepRequests(0, 0, changedTags)(nil)
				},
			},
			// The provider deletes the tag set and keeps an empty map in
			// state.
			bucketStep("clear the tags with an empty map", map[string]string{}, expectAction(plancheck.ResourceActionUpdate), nil,
				checkStepRequests(0, 1, nil),
			),
			// Tags added outside Terraform to a bucket configured without
			// any are drift too, and applying removes them.
			bucketStep("remove tags added outside Terraform", map[string]string{}, expectAction(plancheck.ResourceActionUpdate), addTagsOutsideTerraform,
				checkStepRequests(0, 1, nil),
			),
			// The bucket has tags again, added outside Terraform, so the
			// provider must delete them. State drops the attribute.
			bucketStep("leave the tags attribute out", nil, expectAction(plancheck.ResourceActionUpdate), addTagsOutsideTerraform,
				checkStepRequests(0, 1, nil),
			),
			{
				// A bucket deleted outside Terraform drops from state on
				// refresh. The refresh doesn't create it again, so the plan
				// that follows still wants to.
				PreConfig: func() {
					startStep()
					fake.deleteBucket(t, bucketLifecycleTestBucket)
				},
				RefreshState:       true,
				ExpectNonEmptyPlan: true,
				Check: func(state *terraform.State) error {
					if _, inState := state.RootModule().Resources[bucketLifecycleResource]; inState {
						return fmt.Errorf("%s is still in state after its bucket was deleted", bucketLifecycleResource)
					}
					if _, exists := fake.bucket(bucketLifecycleTestBucket); exists {
						return fmt.Errorf("refresh created bucket %q again", bucketLifecycleTestBucket)
					}
					return nil
				},
			},
			// The same configuration then plans a create, and applying it
			// creates the bucket again.
			bucketStep("create the bucket again", nil, expectAction(plancheck.ResourceActionCreate), nil,
				checkStepRequests(0, 0, nil),
				func(_ *terraform.State) error {
					if got := len(requestStatuses(fake.requests()[stepStart:], bucketLifecycleTestBucket, opCreateBucket)); got != 1 {
						return fmt.Errorf("CreateBucket requests in this step = %d, want 1", got)
					}
					return nil
				},
			),
		},
	})

	// Destroy sends one DeleteBucket, and it deletes the managed bucket.
	if _, exists := fake.bucket(bucketLifecycleTestBucket); exists {
		t.Errorf("bucket %q still exists in the fake after destroy", bucketLifecycleTestBucket)
	}
	if got := fake.count(opDeleteBucket); got != 1 {
		t.Errorf("DeleteBucket requests = %d, want 1", got)
	}
	if got := requestStatuses(fake.requests(), bucketLifecycleTestBucket, opDeleteBucket); len(got) != 1 || got[0] != http.StatusNoContent {
		t.Errorf("managed bucket DeleteBucket statuses = %v, want [%d]", got, http.StatusNoContent)
	}

	// Nothing in the test, destroy included, addressed the unmanaged bucket.
	for _, request := range fake.requests() {
		if request.Bucket == bucketLifecycleUnmanagedBucket {
			t.Errorf("%s request addressed the unmanaged bucket %q", request.Operation, bucketLifecycleUnmanagedBucket)
		}
	}
	unmanaged, exists := fake.bucket(bucketLifecycleUnmanagedBucket)
	if !exists {
		t.Fatalf("unmanaged bucket %q is missing from the fake after destroy", bucketLifecycleUnmanagedBucket)
	}
	if !maps.Equal(unmanaged.tags, unmanagedTags) {
		t.Errorf("unmanaged bucket tags = %v, want %v", unmanaged.tags, unmanagedTags)
	}
}

// Exercise the actual cross-zone replacement against a local S3 endpoint.
func TestBucketZoneReplacement(t *testing.T) {
	fake := newFakeObjectStorage(t, testutil.AcceptanceTestZone)
	step := func(zone string, action plancheck.ResourceActionType) resource.TestStep {
		return createBucketTestStep(t.Context(), t, bucketTestStep{
			TestName:     "bucket in " + zone,
			ResourceName: "test",
			Bucket: objectstorage.BucketResourceModel{
				Name: types.StringValue("tf-acc-objs-zone-replacement"),
				Zone: types.StringValue(zone),
				Tags: types.MapValueMust(types.StringType, map[string]attr.Value{}),
			},
			ConfigPlanChecks: resource.ConfigPlanChecks{
				PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("coreweave_object_storage_bucket.test", action),
				},
			},
		})
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: localTestProviderFactories(t),
		Steps: []resource.TestStep{
			step(testutil.AcceptanceTestZone, plancheck.ResourceActionCreate),
			step("US-EAST-02A", plancheck.ResourceActionDestroyBeforeCreate),
		},
	})
	if fake.count(opCreateBucket) != 2 || fake.count(opDeleteBucket) != 2 {
		t.Fatalf("expected replacement and cleanup, got %s", fake.summary())
	}
}
