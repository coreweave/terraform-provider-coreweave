package observability_test

import (
	"embed"
	"fmt"
	"strings"
	"testing"

	typesv1beta1 "buf.build/gen/go/coreweave/telemetry-relay/protocolbuffers/go/coreweave/telemetryrelay/types/v1beta1"
	"buf.build/go/protovalidate"
	"github.com/coreweave/terraform-provider-coreweave/coreweave/observability"
	"github.com/coreweave/terraform-provider-coreweave/coreweave/observability/internal/model"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	fwresource "github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var (
	//go:embed testdata
	testdata embed.FS

	pipelineResourceName string = resourceName(observability.NewForwardingPipelineResource())
)

var (
	metricsStreams = []string{
		"metrics-customer-cluster",
		"metrics-platform",
	}

	logsStreams = []string{
		"logs-audit-caios",
		"logs-audit-console",
		"logs-audit-kube-api",
		"logs-customer-cluster",
		"logs-events",
		"logs-journald",
	}

	lifecycleCrudStream        = "logs-audit-kube-api"
	lifecycleSlugReplaceStream = "logs-customer-cluster"
	lifecycleZoneReplaceStream = "logs-events"
	lifecycleDisappearsStream  = "logs-journald"
)

func createHTTPSEndpoint(t *testing.T, slug string) *model.ForwardingEndpointHTTPS {
	t.Helper()
	return &model.ForwardingEndpointHTTPS{
		ForwardingEndpointCore: model.ForwardingEndpointCore{
			Slug:        types.StringValue(slug),
			DisplayName: types.StringValue(fmt.Sprintf("Test HTTPS Endpoint - %s", slug)),
		},
		Endpoint: types.StringValue(testHTTPSEndpointURL),
	}
}

func createS3Endpoint(t *testing.T, slug string) *model.ForwardingEndpointS3 {
	t.Helper()
	return &model.ForwardingEndpointS3{
		ForwardingEndpointCore: model.ForwardingEndpointCore{
			Slug:        types.StringValue(slug),
			DisplayName: types.StringValue(fmt.Sprintf("Test S3 Endpoint - %s", slug)),
		},
		URI:         types.StringValue("s3://tf-acc-telemetry-bucket"),
		Region:      types.StringValue("us-east-1"),
		Credentials: fixtureS3Credentials(),
	}
}

// renderForwardingPipelineResource renders HCL for a forwarding pipeline with
// an optional endpoint dependency. When an endpoint is supplied the
// destination is a resource traversal, which is what creates the dependency
// edge CreatePipeline's synchronous existence check needs.
// renderForwardingPipelineResource renders a pipeline together with the
// endpoints the config needs.
//
// destination_slug is always written as a reference to whichever rendered
// endpoint carries that slug, never as a literal. The reference is what gives
// Terraform the dependency edge, and without it the pipeline is updated before
// its new destination exists — which the server reports as
// TELEMETRYRELAY_PIPELINE_HAS_INVALID_STREAM even though the missing resource
// is the endpoint.
//
// Pass extraEndpoints to keep an endpoint in the config that the pipeline no
// longer points at. Dropping one instead has Terraform destroy it during the
// repoint, and the server refuses to delete an endpoint that any pipeline
// still references.
func renderForwardingPipelineResource(t *testing.T, resourceName string, pipeline *model.ForwardingPipeline, endpoint any, extraEndpoints ...any) string {
	t.Helper()
	var parts []string

	// slug -> the rendered address destination_slug can reference.
	addressBySlug := map[string]string{}

	render := func(name string, ep any) {
		switch ep := ep.(type) {
		case *model.ForwardingEndpointHTTPS:
			parts = append(parts, renderHTTPSEndpointResource(name, ep))
			addressBySlug[ep.Slug.ValueString()] = fmt.Sprintf("%s.%s", httpsEndpointResourceName, name)
		case *model.ForwardingEndpointS3:
			parts = append(parts, renderS3EndpointResource(name, ep))
			addressBySlug[ep.Slug.ValueString()] = fmt.Sprintf("%s.%s", s3EndpointResourceName, name)
		default:
			t.Fatalf("Unknown endpoint type: %T", ep)
		}
	}

	if endpoint != nil {
		render(resourceName, endpoint)
	}
	for i, extra := range extraEndpoints {
		render(fmt.Sprintf("%s_extra_%d", resourceName, i), extra)
	}

	var hcl strings.Builder
	fmt.Fprintf(&hcl, "resource %q %q {\n", pipelineResourceName, resourceName)
	fmt.Fprintf(&hcl, "  slug             = %q\n", pipeline.Slug.ValueString())
	fmt.Fprintf(&hcl, "  source_slug      = %q\n", pipeline.SourceSlug.ValueString())

	if address, ok := addressBySlug[pipeline.DestinationSlug.ValueString()]; ok {
		fmt.Fprintf(&hcl, "  destination_slug = %s.slug\n", address)
	} else {
		fmt.Fprintf(&hcl, "  destination_slug = %q\n", pipeline.DestinationSlug.ValueString())
	}

	if !pipeline.Enabled.IsNull() {
		fmt.Fprintf(&hcl, "  enabled          = %t\n", pipeline.Enabled.ValueBool())
	}

	if !pipeline.ZoneSlugs.IsNull() {
		quoted := make([]string, 0, len(pipeline.ZoneSlugs.Elements()))
		for _, element := range pipeline.ZoneSlugs.Elements() {
			zone, ok := element.(types.String)
			if !ok {
				t.Fatalf("zone_slugs element is %T, want types.String", element)
			}
			quoted = append(quoted, fmt.Sprintf("%q", zone.ValueString()))
		}
		fmt.Fprintf(&hcl, "  zone_slugs       = [%s]\n", strings.Join(quoted, ", "))
	}

	hcl.WriteString("}\n")

	parts = append(parts, hcl.String())

	return strings.Join(parts, "\n")
}

// zoneSlugSet is a convenience for building the zone_slugs fixture value.
func zoneSlugSet(t *testing.T, zones ...string) types.Set {
	t.Helper()

	value, diags := types.SetValueFrom(t.Context(), types.StringType, zones)
	require.False(t, diags.HasError(), "failed to build zone_slugs: %v", diags)
	return value
}

func TestForwardingPipeline(t *testing.T) {
	t.Parallel()

	t.Run("schema", testForwardingPipelineSchema)
	t.Run("model_to_msg", testForwardingPipelineModelToMsg)
	t.Run("round_trip", testForwardingPipelineRoundTrip)
	t.Run("render", testRenderForwardingPipelineResource)
	t.Run("ref_to_msg", testForwardingPipelineRefToMsg)
	t.Run("spec_to_msg", testForwardingPipelineSpecToMsg)
}

// runForwardingPipelineAcceptanceTest deliberately uses resource.Test: all
// callers execute below sequential t.Run calls, which prevents their connector
// testForwardingPipelineSchema validates the resource schema
func testForwardingPipelineSchema(t *testing.T) {
	t.Parallel()

	ctx := t.Context()

	schemaResponse := new(fwresource.SchemaResponse)
	observability.NewForwardingPipelineResource().Schema(ctx, fwresource.SchemaRequest{}, schemaResponse)
	assert.False(t, schemaResponse.Diagnostics.HasError(), "Schema request returned errors: %v", schemaResponse.Diagnostics)

	diagnostics := schemaResponse.Schema.ValidateImplementation(ctx)
	assert.False(t, diagnostics.HasError(), "Schema implementation is invalid: %v", diagnostics)
}

// testForwardingPipelineModelToMsg validates the full model conversion and protovalidation
func testForwardingPipelineModelToMsg(t *testing.T) {
	t.Parallel()

	base := func() *model.ForwardingPipeline {
		return &model.ForwardingPipeline{
			Slug:            types.StringValue("test-pipeline"),
			SourceSlug:      types.StringValue("test-stream"),
			DestinationSlug: types.StringValue("test-endpoint"),
			Enabled:         types.BoolValue(true),
			ZoneSlugs:       types.SetNull(types.StringType),
		}
	}

	tests := []struct {
		name              string
		input             *model.ForwardingPipeline
		expectedZoneSlugs []string
		wantErr           bool
	}{
		{
			name:  "nil input returns nil",
			input: nil,
		},
		{
			name:  "valid model creates valid message",
			input: base(),
		},
		{
			name: "disabled pipeline is valid",
			input: with(base(), func(p *model.ForwardingPipeline) {
				p.Enabled = types.BoolValue(false)
			}),
		},
		{
			name: "omitted enabled sends true",
			input: with(base(), func(p *model.ForwardingPipeline) {
				p.Enabled = types.BoolNull()
			}),
		},
		{
			name: "zone_slugs are carried through",
			input: with(base(), func(p *model.ForwardingPipeline) {
				p.ZoneSlugs = zoneSlugSet(t, "us-east-04a", "us-west-01a")
			}),
			expectedZoneSlugs: []string{"us-east-04a", "us-west-01a"},
		},
		{
			// buf.validate marks zone_slugs repeated.unique. Terraform dedupes a
			// set written in HCL, but types.Set in Go does not, so ToMsg can still
			// emit duplicates and protovalidate is what catches them.
			name: "duplicate zone_slugs fail protovalidate",
			input: with(base(), func(p *model.ForwardingPipeline) {
				p.ZoneSlugs = types.SetValueMust(types.StringType, []attr.Value{
					types.StringValue("us-east-04a"),
					types.StringValue("us-east-04a"),
				})
			}),
			expectedZoneSlugs: []string{"us-east-04a", "us-east-04a"},
			wantErr:           true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			msg, diags := tt.input.ToMsg(t.Context())
			assert.False(t, diags.HasError(), "ToMsg returned diagnostics: %v", diags)

			if tt.input == nil {
				assert.Nil(t, msg)
				return
			}

			require.NotNil(t, msg)
			assert.Equal(t, tt.input.Slug.ValueString(), msg.GetRef().GetSlug())
			assert.Equal(t, tt.input.SourceSlug.ValueString(), msg.GetSpec().GetSource().GetSlug())
			assert.Equal(t, tt.input.DestinationSlug.ValueString(), msg.GetSpec().GetDestination().GetSlug())
			assert.Equal(t, tt.input.Enabled.IsNull() || tt.input.Enabled.ValueBool(), msg.GetSpec().GetEnabled())
			assert.ElementsMatch(t, tt.expectedZoneSlugs, msg.GetSpec().GetZoneSlugs())

			err := protovalidate.Validate(msg)
			if tt.wantErr {
				assert.Error(t, err, "Expected validation error but got none")
			} else {
				assert.NoError(t, err, "Message failed protovalidation: %v", err)
			}
		})
	}
}

func testForwardingPipelineRoundTrip(t *testing.T) {
	t.Parallel()

	ctx := t.Context()

	pipeline := &typesv1beta1.ForwardingPipeline{
		Ref: &typesv1beta1.ForwardingPipelineRef{Slug: "round-trip"},
		Spec: &typesv1beta1.ForwardingPipelineSpec{
			Source:      &typesv1beta1.TelemetryStreamRef{Slug: "logs-journald"},
			Destination: &typesv1beta1.ForwardingEndpointRef{Slug: "sink"},
			Enabled:     true,
		},
		Status: &typesv1beta1.ForwardingPipelineStatus{
			State: typesv1beta1.ForwardingPipelineState_FORWARDING_PIPELINE_STATE_ACTIVE,
		},
	}

	t.Run("import reads enabled", func(t *testing.T) {
		t.Parallel()

		m := &model.ForwardingPipeline{Enabled: types.BoolNull()}
		require.False(t, m.Set(ctx, pipeline).HasError())
		assert.True(t, m.Enabled.ValueBool())
	})

	t.Run("configured enabled reflects the server", func(t *testing.T) {
		t.Parallel()

		m := &model.ForwardingPipeline{Enabled: types.BoolValue(false)}
		require.False(t, m.Set(ctx, pipeline).HasError())
		assert.True(t, m.Enabled.ValueBool())
	})

	t.Run("empty zone_slugs read back as null", func(t *testing.T) {
		t.Parallel()

		m := &model.ForwardingPipeline{}
		require.False(t, m.Set(ctx, pipeline).HasError())
		assert.True(t, m.ZoneSlugs.IsNull(),
			"empty means all zones; an empty set would assert the opposite")
	})

	t.Run("populated zone_slugs round-trip", func(t *testing.T) {
		t.Parallel()

		withZones := &typesv1beta1.ForwardingPipeline{
			Ref: pipeline.GetRef(),
			Spec: &typesv1beta1.ForwardingPipelineSpec{
				Source:      pipeline.GetSpec().GetSource(),
				Destination: pipeline.GetSpec().GetDestination(),
				ZoneSlugs:   []string{"us-east-04a"},
			},
			Status: pipeline.GetStatus(),
		}

		m := &model.ForwardingPipeline{}
		require.False(t, m.Set(ctx, withZones).HasError())
		require.False(t, m.ZoneSlugs.IsNull())

		msg, diags := m.ToMsg(ctx)
		require.False(t, diags.HasError())
		assert.Equal(t, []string{"us-east-04a"}, msg.GetSpec().GetZoneSlugs())
	})
}

// testRenderForwardingPipelineResource tests the HCL rendering behavior:
// when an endpoint is provided, destination uses a resource reference (traversal),
// otherwise it uses a literal slug string.
func testRenderForwardingPipelineResource(t *testing.T) {
	t.Parallel()

	t.Run("without_endpoint_uses_literal_slug", func(t *testing.T) {
		t.Parallel()

		pipeline := &model.ForwardingPipeline{
			Slug:            types.StringValue("test-pipeline"),
			SourceSlug:      types.StringValue("test-stream"),
			DestinationSlug: types.StringValue("test-endpoint"),
			Enabled:         types.BoolValue(true),
		}

		exampleHCLPipelineUsesLiterals, err := testdata.ReadFile("testdata/hcl_pipeline_uses_literals.tf")
		require.NoError(t, err)

		hcl := renderForwardingPipelineResource(t, "test", pipeline, nil)
		assert.Equal(t, string(exampleHCLPipelineUsesLiterals), hcl)
	})

	t.Run("with_endpoint_uses_resource_reference", func(t *testing.T) {
		t.Parallel()

		pipeline := &model.ForwardingPipeline{
			Slug:            types.StringValue("test-pipeline"),
			SourceSlug:      types.StringValue("test-stream"),
			DestinationSlug: types.StringValue("test-endpoint"),
			Enabled:         types.BoolValue(true),
		}
		endpoint := createHTTPSEndpoint(t, "test-endpoint")

		exampleHCLEndpointUsesReferences, err := testdata.ReadFile("testdata/hcl_pipeline_uses_references.tf")
		require.NoError(t, err)

		hcl := renderForwardingPipelineResource(t, "test", pipeline, endpoint)
		assert.Equal(t, string(exampleHCLEndpointUsesReferences), hcl)
	})
}

// testForwardingPipelineRefToMsg validates the ref model conversion
func testForwardingPipelineRefToMsg(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		input    *model.ForwardingPipelineRef
		expected *typesv1beta1.ForwardingPipelineRef
		wantErr  bool
	}{
		{
			name:     "nil input returns nil",
			input:    nil,
			expected: nil,
		},
		{
			name: "valid input converts correctly",
			input: &model.ForwardingPipelineRef{
				Slug: types.StringValue("example-pipeline"),
			},
			expected: &typesv1beta1.ForwardingPipelineRef{
				Slug: "example-pipeline",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			msg := tt.input.ToMsg()
			assert.Equal(t, tt.expected, msg)
		})
	}
}

// testForwardingPipelineSpecToMsg validates the spec model conversion
func testForwardingPipelineSpecToMsg(t *testing.T) {
	t.Parallel()

	specBase := func() *model.ForwardingPipelineSpec {
		return &model.ForwardingPipelineSpec{
			Enabled: types.BoolValue(true),
			Source: model.TelemetryStreamRef{
				Slug: types.StringValue("example-stream"),
			},
			Destination: model.ForwardingEndpointRef{
				Slug: types.StringValue("example-destination"),
			},
		}
	}
	outputBase := func() *typesv1beta1.ForwardingPipelineSpec {
		return &typesv1beta1.ForwardingPipelineSpec{
			Enabled: true,
			Source: &typesv1beta1.TelemetryStreamRef{
				Slug: "example-stream",
			},
			Destination: &typesv1beta1.ForwardingEndpointRef{
				Slug: "example-destination",
			},
		}
	}

	tests := []struct {
		name     string
		input    *model.ForwardingPipelineSpec
		expected *typesv1beta1.ForwardingPipelineSpec
		wantErr  bool
	}{
		{
			name:     "nil input returns nil",
			input:    nil,
			expected: nil,
		},
		{
			name:     "valid input converts correctly",
			input:    specBase(),
			expected: outputBase(),
		},
		{
			name: "enabled false converts correctly",
			input: with(specBase(), func(s *model.ForwardingPipelineSpec) {
				s.Enabled = types.BoolValue(false)
			}),
			expected: with(outputBase(), func(s *typesv1beta1.ForwardingPipelineSpec) {
				s.Enabled = false
			}),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			msg := tt.input.ToMsg()
			assert.Equal(t, tt.expected, msg)
		})
	}
}

// testForwardingPipelineInvalidConfig asserts the plan-time validators reject
// what the API would otherwise only reject at apply. Nothing is created, so

func TestLabPipelineScope(t *testing.T) {
	t.Parallel()
	config := labPipelineConfig(t, "abcdef")
	require.Regexp(t, `zone_slugs\s*=\s*\["us-lab-01a"\]`, config)
	require.Contains(t, config, "logs-events")
}
