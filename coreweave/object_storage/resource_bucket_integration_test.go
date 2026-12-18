package objectstorage_test

import (
	"fmt"
	"maps"
	"net/http"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

const (
	bucketLifecycleTestBucket = "tf-acc-objs-bucket-lifecycle"
	// bucketLifecycleTestZone differs from the fake's default zone, so the
	// zone in state can only come from the provider's create request.
	bucketLifecycleTestZone  = "US-WEST-01A"
	bucketLifecycleFakeZone  = "US-EAST-04A"
	bucketLifecycleResource  = "coreweave_object_storage_bucket.test"
	bucketLifecycleTagsCount = "tags.%"
)

func bucketLifecycleConfig(tags map[string]string) string {
	var tagLines strings.Builder
	for key, value := range tags {
		fmt.Fprintf(&tagLines, "    %s = %q\n", key, value)
	}

	return fmt.Sprintf(`
resource "coreweave_object_storage_bucket" "test" {
  name = %q
  zone = %q

  tags = {
%s  }
}
`, bucketLifecycleTestBucket, bucketLifecycleTestZone, tagLines.String())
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

	tags := map[string]string{"team": "cloud-api", "env": "test"}
	config := bucketLifecycleConfig(tags)

	checkTaggedBucketState := resource.ComposeAggregateTestCheckFunc(
		resource.TestCheckResourceAttr(bucketLifecycleResource, "name", bucketLifecycleTestBucket),
		resource.TestCheckResourceAttr(bucketLifecycleResource, "zone", bucketLifecycleTestZone),
		resource.TestCheckResourceAttr(bucketLifecycleResource, bucketLifecycleTagsCount, "2"),
		resource.TestCheckResourceAttr(bucketLifecycleResource, "tags.team", "cloud-api"),
		resource.TestCheckResourceAttr(bucketLifecycleResource, "tags.env", "test"),
	)

	// refreshStart is how many requests the fake had received when the
	// refresh step started.
	var refreshStart int

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: localTestProviderFactories(t),
		Steps: []resource.TestStep{
			{
				// Apply a tagged bucket.
				Config: config,
				Check: resource.ComposeAggregateTestCheckFunc(
					checkTaggedBucketState,
					func(_ *terraform.State) error {
						// The provider asked for this name and zone.
						stored, exists := fake.bucket(bucketLifecycleTestBucket)
						if !exists {
							return fmt.Errorf("bucket %q was not created in the fake", bucketLifecycleTestBucket)
						}
						if stored.zone != bucketLifecycleTestZone {
							return fmt.Errorf("requested zone = %q, want %q", stored.zone, bucketLifecycleTestZone)
						}
						if got := fake.count(opCreateBucket); got != 1 {
							return fmt.Errorf("CreateBucket requests = %d, want 1", got)
						}

						// The provider wrote the configured tags once.
						if !maps.Equal(stored.tags, tags) {
							return fmt.Errorf("stored tags = %v, want %v", stored.tags, tags)
						}
						if got := fake.count(opPutBucketTagging); got != 1 {
							return fmt.Errorf("PutBucketTagging requests = %d, want 1", got)
						}
						return nil
					},
				),
			},
			{
				// Refresh reads the name, zone and tags back from the fake,
				// and the same configuration plans no changes.
				PreConfig: func() { refreshStart = len(fake.requests()) },
				Config:    config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					checkTaggedBucketState,
					func(_ *terraform.State) error {
						// Refresh read the tags during this step. Create also
						// reads them, so earlier requests don't count.
						got := requestStatuses(fake.requests()[refreshStart:], bucketLifecycleTestBucket, opGetBucketTagging)
						if len(got) == 0 || got[len(got)-1] != http.StatusOK {
							return fmt.Errorf("GetBucketTagging statuses during refresh = %v, want a read that returns %d", got, http.StatusOK)
						}
						// The no-op step wrote nothing.
						if got := fake.count(opPutBucketTagging); got != 1 {
							return fmt.Errorf("PutBucketTagging requests = %d after an empty plan, want 1", got)
						}
						return nil
					},
				),
			},
		},
	})

	// Destroy removes the bucket.
	if _, exists := fake.bucket(bucketLifecycleTestBucket); exists {
		t.Errorf("bucket %q still exists in the fake after destroy", bucketLifecycleTestBucket)
	}
}
