package objectstorage_test

import (
	"testing"

	objectstorage "github.com/coreweave/terraform-provider-coreweave/coreweave/object_storage"
	"github.com/coreweave/terraform-provider-coreweave/internal/testutil"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
)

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
