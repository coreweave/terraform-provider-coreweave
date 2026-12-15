package objectstorage_test

import (
	"fmt"
	"net/http"
	"slices"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

const (
	postCreateTestBucket = "tf-acc-objs-post-create-invalid-region"
	postCreateTestZone   = "US-EAST-04A"
	postCreateTestPolicy = `{"Version":"2012-10-17","Statement":[{"Sid":"allow-all","Effect":"Allow","Principal":{"CW":"*"},"Action":["s3:*"],"Resource":["arn:aws:s3:::tf-acc-objs-post-create-invalid-region"]}]}`
)

func TestObjectStoragePostCreateInvalidRegion(t *testing.T) {
	fake := newFakeObjectStorage(t, postCreateTestZone)
	// A new bucket briefly answers its first child request in each phase with
	// InvalidRegion while its location propagates.
	for _, operation := range []string{opPutBucketPolicy, opGetBucketPolicy, opPutBucketVersioning, opGetBucketVersioning} {
		fake.failNext(operation, 1, http.StatusBadRequest, "InvalidRegion", "Region does not match")
	}

	config := fmt.Sprintf(`
resource "coreweave_object_storage_bucket" "test" {
  name = %q
  zone = %q
}

resource "coreweave_object_storage_bucket_versioning" "test" {
  bucket = coreweave_object_storage_bucket.test.name

  versioning_configuration {
    status = "Enabled"
  }
}

resource "coreweave_object_storage_bucket_policy" "test" {
  bucket = coreweave_object_storage_bucket.test.name
  policy = %q
}
`, postCreateTestBucket, postCreateTestZone, postCreateTestPolicy)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: localTestProviderFactories(t),
		Steps: []resource.TestStep{{
			Config: config,
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr("coreweave_object_storage_bucket.test", "name", postCreateTestBucket),
				resource.TestCheckResourceAttr("coreweave_object_storage_bucket_versioning.test", "versioning_configuration.status", "Enabled"),
				resource.TestCheckResourceAttr("coreweave_object_storage_bucket_policy.test", "bucket", postCreateTestBucket),
				func(_ *terraform.State) error {
					if fake.count(opHeadBucket) == 0 {
						return fmt.Errorf("HeadBucket requests = 0, want readiness barrier before child resources")
					}
					if childMutationBeforeBucketReady(fake.requests()) {
						return fmt.Errorf("child resource mutation occurred before a successful HeadBucket")
					}
					if got := fake.count(opPutBucketPolicy); got != 2 {
						return fmt.Errorf("PutBucketPolicy requests = %d, want 2", got)
					}
					if got := fake.count(opPutBucketVersioning); got != 2 {
						return fmt.Errorf("PutBucketVersioning requests = %d, want 2", got)
					}
					// Each readback must fail once with InvalidRegion, then
					// confirm with two matching reads. Later refreshes may read
					// again.
					wantReadback := []int{http.StatusBadRequest, http.StatusOK, http.StatusOK}
					for _, operation := range []string{opGetBucketPolicy, opGetBucketVersioning} {
						got := requestStatuses(fake.requests(), postCreateTestBucket, operation)
						if len(got) < len(wantReadback) || !slices.Equal(got[:len(wantReadback)], wantReadback) {
							return fmt.Errorf("%s statuses = %v, want them to start with %v", operation, got, wantReadback)
						}
					}
					return nil
				},
			),
		}},
	})
}

// requestStatuses returns the HTTP statuses the fake returned for operation on
// bucket, in arrival order.
func requestStatuses(requests []fakeS3Request, bucket, operation string) []int {
	var statuses []int
	for _, request := range requests {
		if request.Bucket == bucket && request.Operation == operation {
			statuses = append(statuses, request.Status)
		}
	}

	return statuses
}

// childMutationBeforeBucketReady reports whether a policy or versioning write
// arrived before the first successful HeadBucket, which is the provider's
// readiness barrier for child resources.
func childMutationBeforeBucketReady(requests []fakeS3Request) bool {
	ready := slices.IndexFunc(requests, func(request fakeS3Request) bool {
		return request.Operation == opHeadBucket && request.Status == http.StatusOK
	})
	if ready < 0 {
		ready = len(requests)
	}

	return slices.ContainsFunc(requests[:ready], func(request fakeS3Request) bool {
		return request.Operation == opPutBucketPolicy || request.Operation == opPutBucketVersioning
	})
}
