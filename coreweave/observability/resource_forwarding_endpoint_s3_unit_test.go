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
	"google.golang.org/protobuf/types/known/timestamppb"
)

//go:embed testdata
var s3EndpointTestdata embed.FS

// TestForwardingEndpointS3 is the umbrella for every S3 forwarding endpoint
// test. Like HTTPS, S3 endpoints are database-only records server-side, so
// these are safe against any org.
//
// Only this function and the pure-unit subtests call t.Parallel();
// resource.ParallelTest calls it internally.
func TestForwardingEndpointS3(t *testing.T) {
	t.Parallel()

	t.Run("schema", func(t *testing.T) {
		t.Parallel()

		ctx := t.Context()
		schemaResponse := &fwresource.SchemaResponse{}
		endpoint := observability.NewForwardingEndpointS3Resource()
		require.Equal(t, testfixture.S3EndpointResourceName, testfixture.ResourceName(endpoint))

		endpoint.Schema(ctx, fwresource.SchemaRequest{}, schemaResponse)
		assert.False(t, schemaResponse.Diagnostics.HasError(), "Schema request returned errors: %v", schemaResponse.Diagnostics)

		diagnostics := schemaResponse.Schema.ValidateImplementation(ctx)
		assert.False(t, diagnostics.HasError(), "Schema implementation is invalid: %v", diagnostics)
	})

	t.Run("render", func(t *testing.T) {
		t.Parallel()

		endpoint := &model.ForwardingEndpointS3{
			ForwardingEndpointCore: model.ForwardingEndpointCore{
				Slug:        types.StringValue("test-s3-endpoint"),
				DisplayName: types.StringValue("Test S3 Endpoint"),
			},
			URI:    types.StringValue("s3://my-telemetry-bucket"),
			Region: types.StringValue("us-east-1"),
		}

		expectedHCL, err := s3EndpointTestdata.ReadFile("testdata/hcl_endpoint_s3_basic.tf")
		require.NoError(t, err)

		hcl := testfixture.RenderS3EndpointResource("test", endpoint)
		assert.Equal(t, string(expectedHCL), hcl)
	})

	// round_trip pins the Set/ToMsg mapping. The shared status fields are
	// covered by the HTTPS suite; this asserts the S3 config and the guards
	// that keep the two endpoint types from reading each other's records.
	t.Run("round_trip", func(t *testing.T) {
		t.Parallel()

		created := timestamppb.New(time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC))

		s3Msg := func() *typesv1beta1.ForwardingEndpoint {
			spec := &typesv1beta1.ForwardingEndpointSpec{DisplayName: "Test S3 Endpoint"}
			spec.SetS3(&typesv1beta1.S3Config{
				Uri:    "s3://my-telemetry-bucket/prefix",
				Region: "us-east-1",
			})

			return &typesv1beta1.ForwardingEndpoint{
				Ref:  &typesv1beta1.ForwardingEndpointRef{Slug: "test-s3-endpoint"},
				Spec: spec,
				Status: &typesv1beta1.ForwardingEndpointStatus{
					CreatedAt: created,
					State:     typesv1beta1.ForwardingEndpointState_FORWARDING_ENDPOINT_STATE_CONNECTED,
				},
			}
		}

		t.Run("spec and status populate the model", func(t *testing.T) {
			t.Parallel()

			var endpoint model.ForwardingEndpointS3
			require.False(t, endpoint.Set(s3Msg()).HasError())

			assert.Equal(t, "test-s3-endpoint", endpoint.Slug.ValueString())
			assert.Equal(t, "Test S3 Endpoint", endpoint.DisplayName.ValueString())
			assert.Equal(t, "s3://my-telemetry-bucket/prefix", endpoint.URI.ValueString())
			assert.Equal(t, "us-east-1", endpoint.Region.ValueString())
			assert.Equal(t, "2026-10-01T12:00:00Z", endpoint.CreatedAt.ValueString())
			assert.True(t, endpoint.UpdatedAt.IsNull(), "an endpoint never updated has no updated_at")
		})

		t.Run("uri and region survive the round trip", func(t *testing.T) {
			t.Parallel()

			var endpoint model.ForwardingEndpointS3
			require.False(t, endpoint.Set(s3Msg()).HasError())

			out, diags := endpoint.ToMsg()
			require.False(t, diags.HasError())

			s3 := out.GetSpec().GetS3()
			assert.Equal(t, "s3://my-telemetry-bucket/prefix", s3.GetUri())
			assert.Equal(t, "us-east-1", s3.GetRegion())
		})

		t.Run("an endpoint of the wrong config type is refused", func(t *testing.T) {
			t.Parallel()

			spec := &typesv1beta1.ForwardingEndpointSpec{DisplayName: "Test HTTPS Endpoint"}
			spec.SetHttps(&typesv1beta1.HTTPSConfig{Endpoint: "https://example.com/telemetry"})

			var endpoint model.ForwardingEndpointS3
			diags := endpoint.Set(&typesv1beta1.ForwardingEndpoint{
				Ref:    &typesv1beta1.ForwardingEndpointRef{Slug: "test-https-endpoint"},
				Spec:   spec,
				Status: &typesv1beta1.ForwardingEndpointStatus{},
			})

			assert.True(t, diags.HasError())
		})

		// The session token is optional, so an omitted one must not reach the
		// message as an empty string.
		t.Run("an omitted session token is absent from the message", func(t *testing.T) {
			t.Parallel()

			credentials := &model.S3Credentials{
				AccessKeyID:     types.StringValue("AKIAIOSFODNN7EXAMPLE"),
				SecretAccessKey: types.StringValue("secret"),
				SessionToken:    types.StringNull(),
			}

			msg := credentials.ToMsg()
			assert.Equal(t, "AKIAIOSFODNN7EXAMPLE", msg.GetAccessKeyId())
			assert.Empty(t, msg.GetSessionToken())
		})

		t.Run("a set session token reaches the message", func(t *testing.T) {
			t.Parallel()

			credentials := &model.S3Credentials{
				AccessKeyID:     types.StringValue("AKIAIOSFODNN7EXAMPLE"),
				SecretAccessKey: types.StringValue("secret"),
				SessionToken:    types.StringValue("token"),
			}

			assert.Equal(t, "token", credentials.ToMsg().GetSessionToken())
		})

		t.Run("a nil model converts to a nil message", func(t *testing.T) {
			t.Parallel()

			var endpoint *model.ForwardingEndpointS3
			msg, diags := endpoint.ToMsg()

			assert.False(t, diags.HasError())
			assert.Nil(t, msg)
		})
	})
}
