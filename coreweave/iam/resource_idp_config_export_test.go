package iam

import (
	"time"

	"github.com/hashicorp/terraform-plugin-framework/resource"
)

// NewIDPConfigResourceWithReadBackPolicy exposes read-back timing only to tests.
func NewIDPConfigResourceWithReadBackPolicy(timeout, initialDelay, maxDelay time.Duration) resource.Resource {
	return newIDPConfigResource(createReadBackPolicy{
		timeout:      timeout,
		initialDelay: initialDelay,
		maxDelay:     maxDelay,
	})
}
