package testutil

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/coreweave/terraform-provider-coreweave/coreweave"
	"github.com/coreweave/terraform-provider-coreweave/internal/provider"
)

// NewSweepClient returns a client only after its caller matches the configured sweep identity.
func NewSweepClient(ctx context.Context) (*coreweave.Client, coreweave.CallerIdentity, error) {
	orgID := strings.TrimSpace(os.Getenv("TEST_ACC_SWEEP_ORGANIZATION_ID"))
	principalID := strings.TrimSpace(os.Getenv("TEST_ACC_SWEEP_PRINCIPAL_ID"))
	if orgID == "" || principalID == "" {
		return nil, coreweave.CallerIdentity{}, errors.New("set both TEST_ACC_SWEEP_ORGANIZATION_ID and TEST_ACC_SWEEP_PRINCIPAL_ID before sweeping")
	}

	SetEnvDefaults()
	client, err := provider.BuildClient(ctx, provider.CoreweaveProviderModel{}, "", "")
	if err != nil {
		return nil, coreweave.CallerIdentity{}, fmt.Errorf("build sweep client: %w", err)
	}
	identity, err := client.GetCallerIdentity(ctx)
	if err != nil {
		return nil, coreweave.CallerIdentity{}, fmt.Errorf("verify sweep identity: %w", err)
	}
	if identity.OrganizationID != orgID {
		return nil, coreweave.CallerIdentity{}, errors.New("sweep caller organization does not match TEST_ACC_SWEEP_ORGANIZATION_ID")
	}
	if identity.PrincipalID != principalID {
		return nil, coreweave.CallerIdentity{}, errors.New("sweep caller principal does not match TEST_ACC_SWEEP_PRINCIPAL_ID")
	}
	return client, identity, nil
}
