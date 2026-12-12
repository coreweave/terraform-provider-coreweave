package objectstorage_test

import (
	"fmt"
	"net/http"
	"slices"
	"testing"

	"github.com/coreweave/terraform-provider-coreweave/internal/provider"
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
		ProtoV6ProviderFactories: provider.LocalTestProtoV6ProviderFactories(localTestPollInterval),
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
					if got := fake.count(opGetBucketPolicy); got < 2 {
						return fmt.Errorf("GetBucketPolicy requests = %d, want at least 2 after InvalidRegion", got)
					}
					if got := fake.count(opGetBucketVersioning); got < 2 {
						return fmt.Errorf("GetBucketVersioning requests = %d, want at least 2 after InvalidRegion", got)
					}
					return nil
				},
			),
		}},
	})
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
