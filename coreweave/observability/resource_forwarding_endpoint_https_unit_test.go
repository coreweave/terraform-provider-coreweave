package observability_test

import (
	"embed"
	"testing"
	"time"

	typesv1beta1 "buf.build/gen/go/coreweave/telemetry-relay/protocolbuffers/go/coreweave/telemetryrelay/types/v1beta1"
	"github.com/coreweave/terraform-provider-coreweave/coreweave/observability"
	"github.com/coreweave/terraform-provider-coreweave/coreweave/observability/internal/model"
	"github.com/coreweave/terraform-provider-coreweave/coreweave/observability/internal/testfixture"
	fwresource "github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

var (
	//go:embed testdata
	httpsEndpointTestdata embed.FS
)

// TestForwardingEndpointHTTPS is the umbrella for every HTTPS forwarding
// endpoint test, so `go test -run TestForwardingEndpointHTTPS
// ./coreweave/observability` reaches all of them. Unit subtests run anywhere;
// the rest need TF_ACC=1 plus COREWEAVE_API_ENDPOINT and COREWEAVE_API_TOKEN.
//
// HTTPS endpoints are database-only server-side — no connector is provisioned
// and CheckEndpoint performs no connectivity test — so these are safe to run
// against any org, including one with a production cluster footprint.
//
// Only this function and the pure-unit subtests call t.Parallel().
// resource.ParallelTest calls it internally, so a subtest that calls both
// panics with "t.Parallel called multiple times".
func TestForwardingEndpointHTTPS(t *testing.T) {
	t.Parallel()

	assert.Equal(t, testfixture.HTTPSEndpointResourceName, testfixture.ResourceName(observability.NewForwardingEndpointHTTPSResource()))

	t.Run("schema", func(t *testing.T) {
		t.Parallel()

		ctx := t.Context()
		schemaResponse := &fwresource.SchemaResponse{}

		observability.NewForwardingEndpointHTTPSResource().Schema(ctx, fwresource.SchemaRequest{}, schemaResponse)
		assert.False(t, schemaResponse.Diagnostics.HasError(), "Schema request returned errors: %v", schemaResponse.Diagnostics)

		diagnostics := schemaResponse.Schema.ValidateImplementation(ctx)
		assert.False(t, diagnostics.HasError(), "Schema implementation is invalid: %v", diagnostics)
	})

	t.Run("render", func(t *testing.T) {
		t.Parallel()

		t.Run("basic endpoint", func(t *testing.T) {
			t.Parallel()

			endpoint := &model.ForwardingEndpointHTTPS{
				ForwardingEndpointCore: model.ForwardingEndpointCore{
					Slug:        types.StringValue("test-https-endpoint"),
					DisplayName: types.StringValue("Test HTTPS Endpoint"),
				},
				Endpoint: types.StringValue("https://example.com/telemetry"),
			}

			expectedHCL, err := httpsEndpointTestdata.ReadFile("testdata/hcl_endpoint_https_basic.tf")
			require.NoError(t, err)

			hcl := testfixture.RenderHTTPSEndpointResource("test", endpoint)
			assert.Equal(t, string(expectedHCL), hcl)
		})

		t.Run("with TLS", func(t *testing.T) {
			t.Parallel()

			endpoint := &model.ForwardingEndpointHTTPS{
				ForwardingEndpointCore: model.ForwardingEndpointCore{
					Slug:        types.StringValue("test-https-tls"),
					DisplayName: types.StringValue("Test HTTPS with TLS"),
				},
				Endpoint: types.StringValue("https://example.com/telemetry"),
				TLS: &model.TLSConfig{
					CertificateAuthorityData: types.StringValue("LS0tLS1CRUdJTi=="),
				},
			}

			expectedHCL, err := httpsEndpointTestdata.ReadFile("testdata/hcl_endpoint_https_with_tls.tf")
			require.NoError(t, err)

			hcl := testfixture.RenderHTTPSEndpointResource("test_tls", endpoint)
			assert.Equal(t, string(expectedHCL), hcl)
		})
	})

	// round_trip pins the Set/ToMsg mapping for the fields the schema exposes,
	// including the null-vs-empty choices that decide whether a plan is clean.
	t.Run("round_trip", func(t *testing.T) {
		t.Parallel()

		created := timestamppb.New(time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC))
		updated := timestamppb.New(time.Date(2026, 10, 2, 12, 0, 0, 0, time.UTC))

		endpointMsg := func(mutate func(*typesv1beta1.ForwardingEndpointSpec, *typesv1beta1.ForwardingEndpointStatus)) *typesv1beta1.ForwardingEndpoint {
			spec := &typesv1beta1.ForwardingEndpointSpec{DisplayName: "Test HTTPS Endpoint"}
			spec.SetHttps(&typesv1beta1.HTTPSConfig{Endpoint: "https://example.com/telemetry"})

			status := &typesv1beta1.ForwardingEndpointStatus{
				CreatedAt: created,
				UpdatedAt: updated,
				State:     typesv1beta1.ForwardingEndpointState_FORWARDING_ENDPOINT_STATE_CONNECTED,
			}

			if mutate != nil {
				mutate(spec, status)
			}

			return &typesv1beta1.ForwardingEndpoint{
				Ref:    &typesv1beta1.ForwardingEndpointRef{Slug: "test-https-endpoint"},
				Spec:   spec,
				Status: status,
			}
		}

		t.Run("spec and status populate the model", func(t *testing.T) {
			t.Parallel()

			var endpoint model.ForwardingEndpointHTTPS
			require.False(t, endpoint.Set(endpointMsg(nil)).HasError())

			assert.Equal(t, "test-https-endpoint", endpoint.Slug.ValueString())
			assert.Equal(t, "Test HTTPS Endpoint", endpoint.DisplayName.ValueString())
			assert.Equal(t, "https://example.com/telemetry", endpoint.Endpoint.ValueString())
			assert.Equal(t, typesv1beta1.ForwardingEndpointState_FORWARDING_ENDPOINT_STATE_CONNECTED.String(), endpoint.State.ValueString())
			assert.Equal(t, "2026-10-01T12:00:00Z", endpoint.CreatedAt.ValueString())
			assert.Equal(t, "2026-10-02T12:00:00Z", endpoint.UpdatedAt.ValueString())
		})

		t.Run("an absent state_message reads as null", func(t *testing.T) {
			t.Parallel()

			var endpoint model.ForwardingEndpointHTTPS
			require.False(t, endpoint.Set(endpointMsg(nil)).HasError())

			assert.True(t, endpoint.StateMessage.IsNull())
		})

		t.Run("an empty state_message is distinct from an absent one", func(t *testing.T) {
			t.Parallel()

			msg := endpointMsg(func(_ *typesv1beta1.ForwardingEndpointSpec, status *typesv1beta1.ForwardingEndpointStatus) {
				status.StateMessage = proto.String("")
			})

			var endpoint model.ForwardingEndpointHTTPS
			require.False(t, endpoint.Set(msg).HasError())

			assert.False(t, endpoint.StateMessage.IsNull())
			assert.Equal(t, "", endpoint.StateMessage.ValueString())
		})

		// UNSPECIFIED is "never configured", which is Terraform's null. NONE is
		// explicitly uncompressed and has to survive the round trip as a value.
		t.Run("unspecified compression reads as null", func(t *testing.T) {
			t.Parallel()

			var endpoint model.ForwardingEndpointHTTPS
			require.False(t, endpoint.Set(endpointMsg(nil)).HasError())

			assert.True(t, endpoint.Compression.IsNull())

			msg, diags := endpoint.ToMsg()
			require.False(t, diags.HasError())
			assert.Equal(t, typesv1beta1.HTTPSConfig_COMPRESSION_TYPE_UNSPECIFIED, msg.GetSpec().GetHttps().GetCompression())
		})

		t.Run("explicit no compression round-trips as a value", func(t *testing.T) {
			t.Parallel()

			msg := endpointMsg(func(spec *typesv1beta1.ForwardingEndpointSpec, _ *typesv1beta1.ForwardingEndpointStatus) {
				spec.SetHttps(&typesv1beta1.HTTPSConfig{
					Endpoint:    "https://example.com/telemetry",
					Compression: typesv1beta1.HTTPSConfig_COMPRESSION_TYPE_NONE,
				})
			})

			var endpoint model.ForwardingEndpointHTTPS
			require.False(t, endpoint.Set(msg).HasError())
			assert.Equal(t, typesv1beta1.HTTPSConfig_COMPRESSION_TYPE_NONE.String(), endpoint.Compression.ValueString())

			out, diags := endpoint.ToMsg()
			require.False(t, diags.HasError())
			assert.Equal(t, typesv1beta1.HTTPSConfig_COMPRESSION_TYPE_NONE, out.GetSpec().GetHttps().GetCompression())
		})

		// The server never returns credentials, so this pair is the only
		// evidence any were set, and credentials_version must stay untouched
		// because it belongs to the configuration.
		t.Run("credential bookkeeping comes from status alone", func(t *testing.T) {
			t.Parallel()

			msg := endpointMsg(func(_ *typesv1beta1.ForwardingEndpointSpec, status *typesv1beta1.ForwardingEndpointStatus) {
				status.CredentialsConfigured = true
				status.CredentialsUpdatedAt = updated
			})

			endpoint := model.ForwardingEndpointHTTPS{
				ForwardingEndpointCore: model.ForwardingEndpointCore{
					CredentialsVersion: types.Int64Value(7),
				},
			}
			require.False(t, endpoint.Set(msg).HasError())

			assert.True(t, endpoint.CredentialsConfigured.ValueBool())
			assert.Equal(t, "2026-10-02T12:00:00Z", endpoint.CredentialsUpdatedAt.ValueString())
			assert.Equal(t, int64(7), endpoint.CredentialsVersion.ValueInt64())
			assert.Nil(t, endpoint.Credentials, "the API never returns credentials")
		})

		t.Run("an endpoint of the wrong config type is refused", func(t *testing.T) {
			t.Parallel()

			spec := &typesv1beta1.ForwardingEndpointSpec{DisplayName: "Test S3 Endpoint"}
			spec.SetS3(&typesv1beta1.S3Config{Uri: "s3://my-telemetry-bucket", Region: "us-east-1"})

			var endpoint model.ForwardingEndpointHTTPS
			diags := endpoint.Set(&typesv1beta1.ForwardingEndpoint{
				Ref:    &typesv1beta1.ForwardingEndpointRef{Slug: "test-s3-endpoint"},
				Spec:   spec,
				Status: &typesv1beta1.ForwardingEndpointStatus{},
			})

			assert.True(t, diags.HasError())
		})

		t.Run("tls survives the round trip", func(t *testing.T) {
			t.Parallel()

			msg := endpointMsg(func(spec *typesv1beta1.ForwardingEndpointSpec, _ *typesv1beta1.ForwardingEndpointStatus) {
				spec.SetHttps(&typesv1beta1.HTTPSConfig{
					Endpoint: "https://example.com/telemetry",
					Tls:      &typesv1beta1.TLSConfig{CertificateAuthorityData: "LS0tLS1CRUdJTi=="},
				})
			})

			var endpoint model.ForwardingEndpointHTTPS
			require.False(t, endpoint.Set(msg).HasError())
			require.NotNil(t, endpoint.TLS)
			assert.Equal(t, "LS0tLS1CRUdJTi==", endpoint.TLS.CertificateAuthorityData.ValueString())

			out, diags := endpoint.ToMsg()
			require.False(t, diags.HasError())
			assert.Equal(t, "LS0tLS1CRUdJTi==", out.GetSpec().GetHttps().GetTls().GetCertificateAuthorityData())
		})

		t.Run("a nil model converts to a nil message", func(t *testing.T) {
			t.Parallel()

			var endpoint *model.ForwardingEndpointHTTPS
			msg, diags := endpoint.ToMsg()

			assert.False(t, diags.HasError())
			assert.Nil(t, msg)
		})
	})
}
