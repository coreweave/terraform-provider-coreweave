//go:build nonblocking

package observability_test

import (
	"testing"

	"github.com/coreweave/terraform-provider-coreweave/internal/testutil"
)

func TestNonBlockingAcceptance(t *testing.T) {
	t.Run("relay_pipeline", func(t *testing.T) {
		testutil.NonBlockingAcceptance(t)
		testRelayPipeline(t)
	})
	t.Run("relay_credentials", func(t *testing.T) {
		testutil.NonBlockingAcceptance(t)
		testRelayCredentials(t)
	})
	t.Run("relay_s3", func(t *testing.T) {
		testutil.NonBlockingAcceptance(t)
		testRelayS3(t)
	})
}
