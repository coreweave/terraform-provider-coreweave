package objectstorage

import (
	"context"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/resource"
)

// WithLocalTestTiming shortens an Object Storage resource's waits to interval
// for Terraform tests against a local fake, and returns the resource. S3
// convergence waits sleep for interval whatever delay the production backoff
// or readback confirmation asks for, and the bucket resource polls at
// interval. Timeouts, attempt order and the S3 client's own retry backoff are
// unchanged. Other resources are returned as they are.
func WithLocalTestTiming(r resource.Resource, interval time.Duration) resource.Resource {
	wait := func(ctx context.Context, _ time.Duration) error {
		return waitForS3Backoff(ctx, interval)
	}

	switch r := r.(type) {
	case *BucketResource:
		r.postCreateOptions.wait = wait
		r.pollInterval = interval
	case *BucketPolicyResource:
		r.bucketPropagationOptions.wait = wait
	case *BucketVersioningResource:
		r.bucketPropagationOptions.wait = wait
	case *BucketLifecycleResource:
		r.bucketPropagationOptions.wait = wait
	case *BucketInventoryResource:
		r.bucketPropagationOptions.wait = wait
	}

	return r
}
