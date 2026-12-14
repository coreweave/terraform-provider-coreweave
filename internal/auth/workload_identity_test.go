package auth_test

import (
	"context"
	"testing"
	"time"

	"github.com/coreweave/terraform-provider-coreweave/internal/auth"
	"github.com/stretchr/testify/require"
)

func TestWorkloadIdentityAcquisitionHasIndependentDeadline(t *testing.T) {
	t.Parallel()
	source, err := auth.NewWorkloadIdentityTokenSource(auth.WorkloadIdentityConfig{
		Endpoint:            "https://api.example.test",
		ServiceAccountID:    "service-account",
		ServiceAccountOrgID: "organization",
		ExchangeTimeout:     time.Millisecond,
		TokenSource: func(ctx context.Context) (string, error) {
			<-ctx.Done()
			return "", ctx.Err()
		},
	})
	require.NoError(t, err)
	t.Cleanup(source.Close)
	_, err = source.Token(t.Context())
	require.ErrorIs(t, err, context.DeadlineExceeded)
}
