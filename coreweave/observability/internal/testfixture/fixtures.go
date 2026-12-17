// Package testfixture contains the fixtures used by Telemetry Relay provider tests.
package testfixture

import (
	"context"
	cryptorand "crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"testing"
	"time"

	clusterv1beta1 "buf.build/gen/go/coreweave/telemetry-relay/protocolbuffers/go/coreweave/telemetryrelay/svc/cluster/v1beta1"
	typesv1beta1 "buf.build/gen/go/coreweave/telemetry-relay/protocolbuffers/go/coreweave/telemetryrelay/types/v1beta1"
	"github.com/coreweave/terraform-provider-coreweave/coreweave"
	"github.com/coreweave/terraform-provider-coreweave/internal/provider"
	"github.com/coreweave/terraform-provider-coreweave/internal/testutil"
	fwdatasource "github.com/hashicorp/terraform-plugin-framework/datasource"
	fwprovider "github.com/hashicorp/terraform-plugin-framework/provider"
	fwresource "github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/stretchr/testify/require"
)

const (
	AcceptanceTestPrefix = "tf-acc-tc-"

	HTTPSEndpointResourceName = "coreweave_observability_telemetry_relay_endpoint_https"
	S3EndpointResourceName    = "coreweave_observability_telemetry_relay_endpoint_s3"
	PipelineResourceName      = "coreweave_observability_telemetry_relay_pipeline"

	// Endpoint URL used by acceptance tests. buf.validate requires the https://
	// scheme, and the host must survive two independent server-side SSRF
	// checks, one at endpoint creation and one at connector build. Both
	// reject loopback, private, link-local, multicast and carrier-grade-NAT
	// targets, and both treat a name that does not resolve as a failure, so a
	// .test or .invalid host is rejected outright.
	//
	// 192.0.2.1 is TEST-NET-1 (RFC 5737). It takes the literal-IP branch in the
	// first check and is absent from the second's reserved-block list, so it
	// passes both, and unlike example.com it is guaranteed never to route
	// anywhere -- no risk of a test POSTing records at a live host.
	// Connections to it hang until timeout rather than returning a status, so
	// it exercises endpoint lifecycle only, never delivery.
	TestHTTPSEndpointURL = "https://192.0.2.1/ingest"

	// Endpoint slugs are capped at 32 characters by buf.validate; the pipeline
	// matrix generates names from stream and endpoint type and has to shorten
	// them to fit.
	EndpointSlugMaxTestLength = 32

	// The lab zone every test operates in. Must be lowercase: the API
	// canonicalises, so an uppercase value would never match on read-back.
	//
	// us-lab-01a is the only registered lab zone. us-lab-01b and us-lab-02a
	// are known zone names but are not registered, so CreatePipeline rejects
	// them with INVALID_ZONE. The zone_slugs subtests therefore prove
	// replacement by adding and removing this one zone rather than by swapping
	// between two.
	TestLabZoneSlug = "us-lab-01a"

	// A self-signed CA, used only to exercise the tls attribute's round-trip.
	TestCACertificateData = "LS0tLS1CRUdJTiBDRVJUSUZJQ0FURS0tLS0tCk1JSUJURENDQWZPZ0F3SUJBZ0lVZmRLdDdHWU9hRDZuL2pvb3A3OEVoT3Y3YkFvd0NnWUlLb1pJemowRUF3SXcKSERFYU1CZ0dBMVVFQXd3UlkyOXlaWGRsWVhabFkyRXRjbTl2ZEMwd0hoY05NalF4TVRFek1EQTBNVEExV2hjTgpNalV4TVRFek1EQTBNVEExV2pBY01Sb3dHQVlEVlFRRERCRmpiM0psZDJWaGRtVmpZUzF5YjI5ME1Ea1ZNQk1HCkJ5cUdTTTQ5QWdFR0NDcUdTTTQ5QXdFSEEwSUFCUElIdUMyQklIdlFyUlV0bjdodFFnY1NGRDlDbEs0U3BLN0sKaEhWaS9RQm9naVREMC9yMWRqRkViYmZHOW9DTzFodHpXWjd4aE1CRUY4NFJ2TlhtdWNlamdZWXdnWU13RGdZRApWUjBQQVFIL0JBUURBZ0VHTUJJR0ExVWRFd0VCL3dRSU1BWUJBZjhDQVFBd0hRWURWUjBPQkJZRUZOckZjS1dJClVOcWdXcWNxWk5FSVRzOVJuZGh4TUI4R0ExVWRJd1FZTUJhQUZOckZjS1dJVU5xZ1dxY3FaTkVJVHM5Um5kaHgKTUJrR0ExVWRFUVFTTUJDQ0RuZGxkR2h2YjJ0ekxuTjJZekFLQmdncWhrak9QUVFEQWdOSEFEQkVBaUJlM3NsYQpTWjc5bmxQeWJlYVY4NXp5VW9VQ1hVWjNvTnhjN1lZc3N0WDFuZ0lnSUhYQ0xEZUZWKzF2Mlk1RzdwN3N0VTRCClA0VTlScHlyVzhMWnhRdWhFYjQ9Ci0tLS0tRU5EIENFUlRJRklDQVRFLS0tLS0K"
)

// SetAccEnvDefaults is the PreCheck for every acceptance test in this package.
//
// testutil.SetEnvDefaults defaults COREWEAVE_API_ENDPOINT to a private address
// that resolves from one network only. Everywhere else a local run spends the
// first test step retrying it and fails on a context deadline that never names
// the variable to set. Default to QA instead, which is where these tests run.
//
// Both calls only fill unset variables, so an explicit COREWEAVE_API_ENDPOINT
// still wins, and CI — which sets it for every suite — is unaffected. The token
// still has to come from the environment; testutil's "test" placeholder gets a
// 401 from QA, which at least says what is wrong.
func SetAccEnvDefaults() {
	if _, ok := os.LookupEnv(provider.CoreweaveApiEndpointEnvVar); !ok {
		_ = os.Setenv(provider.CoreweaveApiEndpointEnvVar, "https://api.qa.coreweave.com")
	}
	testutil.SetEnvDefaults()
}

// With copies value and applies fn to the copy.
func With[T any](value *T, fn func(*T)) *T {
	v := *value
	fn(&v)
	return &v
}

// TestToken returns a crypto-random token for test resource names. The suites
// create many resources concurrently in one shared organization, where the
// previous rand.IntN(100) suffix collided often enough to see.
func TestToken(t *testing.T) string {
	t.Helper()

	var b [3]byte
	_, err := cryptorand.Read(b[:])
	require.NoError(t, err, "reading entropy for a test token")

	return hex.EncodeToString(b[:])
}

// Slugify creates a test resource slug with the acceptance test prefix and random suffix.
func Slugify(name, token string) string {
	return fmt.Sprintf("%s%s-%s", AcceptanceTestPrefix, name, token)
}

// TestClient builds an API client for acceptance checks and out-of-band operations.
func TestClient(t *testing.T) *coreweave.Client {
	t.Helper()

	SetAccEnvDefaults()
	client, err := provider.BuildClient(t.Context(), provider.CoreweaveProviderModel{}, "", "")
	require.NoError(t, err, "failed to build API client")
	return client
}

// credentialTimestampCheck reads the API directly because Terraform state
// stores credential timestamps at whole-second precision.
type credentialTimestampCheck struct {
	t     *testing.T
	slug  string
	check func(time.Time) error
}

func (c credentialTimestampCheck) CheckState(ctx context.Context, _ statecheck.CheckStateRequest, resp *statecheck.CheckStateResponse) {
	result, err := TestClient(c.t).GetEndpoint(ctx, &clusterv1beta1.GetEndpointRequest{
		Ref: &typesv1beta1.ForwardingEndpointRef{Slug: c.slug},
	})
	if err != nil {
		resp.Error = fmt.Errorf("getting endpoint %q to check credentials_updated_at: %w", c.slug, err)
		return
	}
	timestamp := result.GetEndpoint().GetStatus().GetCredentialsUpdatedAt()
	if err := timestamp.CheckValid(); err != nil {
		resp.Error = fmt.Errorf("endpoint %q has an invalid or missing credentials_updated_at: %w", c.slug, err)
		return
	}
	resp.Error = c.check(timestamp.AsTime())
}

func CaptureCredentialsUpdatedAt(t *testing.T, slug string, out *time.Time) statecheck.StateCheck {
	t.Helper()

	return credentialTimestampCheck{t: t, slug: slug, check: func(value time.Time) error {
		*out = value
		return nil
	}}
}

func ExpectCredentialsUpdatedAt(t *testing.T, slug string, before *time.Time, rotated bool) statecheck.StateCheck {
	t.Helper()

	return credentialTimestampCheck{t: t, slug: slug, check: func(after time.Time) error {
		if rotated && !after.After(*before) {
			return fmt.Errorf("endpoint %q credentials_updated_at is %s, expected it to advance from %s", slug, after, *before)
		}
		if !rotated && !after.Equal(*before) {
			return fmt.Errorf("endpoint %q credentials_updated_at changed from %s to %s during PRESERVE", slug, *before, after)
		}
		return nil
	}}
}

type TestStepOption func(*resource.TestStep)

func TestStepOptionPlanOnly(v bool) TestStepOption {
	return func(step *resource.TestStep) {
		step.PlanOnly = v
	}
}

func TestStepOptionExpectNonEmptyPlan(v bool) TestStepOption {
	return func(step *resource.TestStep) {
		step.ExpectNonEmptyPlan = v
	}
}

// ResourceName returns the resource name for the given resource using resource+provider metadata.
func ResourceName(resource fwresource.Resource) string {
	// note: this may only be done within the test package, to avoid circular imports.
	providerMetadataResp := new(fwprovider.MetadataResponse)
	new(provider.CoreweaveProvider).Metadata(context.Background(), fwprovider.MetadataRequest{}, providerMetadataResp)

	metadataResp := new(fwresource.MetadataResponse)
	resource.Metadata(context.Background(), fwresource.MetadataRequest{ProviderTypeName: providerMetadataResp.TypeName}, metadataResp)
	return metadataResp.TypeName
}

// DatasourceName returns the datasource name for the given datasource using datasource+provider metadata.
// This is useful for programmatically constructing datasource names that are definitionally correct.
func DatasourceName(datasource fwdatasource.DataSource) string {
	providerMetadataResp := new(fwprovider.MetadataResponse)
	new(provider.CoreweaveProvider).Metadata(context.Background(), fwprovider.MetadataRequest{}, providerMetadataResp)

	metadataResp := new(fwdatasource.MetadataResponse)
	datasource.Metadata(context.Background(), fwdatasource.MetadataRequest{ProviderTypeName: providerMetadataResp.TypeName}, metadataResp)
	return metadataResp.TypeName
}
