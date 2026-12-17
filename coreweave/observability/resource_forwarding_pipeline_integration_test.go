package observability_test

import (
	"context"
	"fmt"
	"regexp"
	"testing"
	"time"

	clusterv1beta1 "buf.build/gen/go/coreweave/telemetry-relay/protocolbuffers/go/coreweave/telemetryrelay/svc/cluster/v1beta1"
	typesv1beta1 "buf.build/gen/go/coreweave/telemetry-relay/protocolbuffers/go/coreweave/telemetryrelay/types/v1beta1"
	"github.com/coreweave/terraform-provider-coreweave/coreweave"
	"github.com/coreweave/terraform-provider-coreweave/coreweave/observability/internal/model"
	"github.com/coreweave/terraform-provider-coreweave/internal/provider"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/retry"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
	"github.com/stretchr/testify/require"
)

func TestForwardingPipelineIntegration(t *testing.T) {
	service := startRelay(t)
	defer service.checkEmpty(t)

	t.Run("invalid_config", testForwardingPipelineInvalidConfig)
	t.Run("lifecycle", service.testForwardingPipelineLifecycle)
}

func testForwardingPipelineInvalidConfig(t *testing.T) {
	token := testToken(t)
	resourceName := "invalid_config"

	valid := func() *model.ForwardingPipeline {
		return &model.ForwardingPipeline{
			Slug:            types.StringValue(slugify("pipe-invalid", token)),
			SourceSlug:      types.StringValue(logsStreams[0]),
			DestinationSlug: types.StringValue(slugify("pipe-invalid-ep", token)),
			Enabled:         types.BoolValue(true),
			ZoneSlugs:       types.SetNull(types.StringType),
		}
	}

	cases := []struct {
		name        string
		model       *model.ForwardingPipeline
		expectError *regexp.Regexp
	}{
		{
			name: "slug too short",
			model: with(valid(), func(p *model.ForwardingPipeline) {
				p.Slug = types.StringValue("ab")
			}),
			expectError: regexp.MustCompile(`(?s)slug.*at least 3`),
		},
		{
			// The server canonicalises zone slugs, so an uppercase value would
			// never match what comes back and the plan would never converge.
			name: "uppercase zone slug",
			model: with(valid(), func(p *model.ForwardingPipeline) {
				p.ZoneSlugs = zoneSlugSet(t, "US-EAST-04A")
			}),
			expectError: regexp.MustCompile(`(?s)zone_slugs.*lowercase`),
		},
		{
			// An explicit empty set reads as "no zones" but means "all zones" to
			// the server, and reads back as null. Reject it and make the user omit
			// the attribute.
			name: "empty zone_slugs set",
			model: with(valid(), func(p *model.ForwardingPipeline) {
				p.ZoneSlugs = types.SetValueMust(types.StringType, []attr.Value{})
			}),
			expectError: regexp.MustCompile(`(?s)zone_slugs.*at least 1`),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
				Steps: []resource.TestStep{
					{
						Config:      renderForwardingPipelineResource(t, resourceName, tc.model, nil),
						PlanOnly:    true,
						ExpectError: tc.expectError,
					},
				},
			})
		})
	}
}

func (s *relayService) testForwardingPipelineLifecycle(t *testing.T) {
	token := testToken(t)

	t.Run("crud", func(t *testing.T) {
		defer s.checkReads(t)
		resourceName := "lifecycle"
		fullResourceName := fmt.Sprintf("%s.%s", pipelineResourceName, resourceName)

		streamSlug := lifecycleCrudStream

		endpointSlug := slugify("lifecycle-ep", token)
		endpoint := createHTTPSEndpoint(t, endpointSlug)

		secondEndpointSlug := slugify("lifecycle-ep2", token)

		pipelineSlug := slugify("lifecycle-pipeline", token)
		pipeline := &model.ForwardingPipeline{
			Slug:            types.StringValue(pipelineSlug),
			SourceSlug:      types.StringValue(streamSlug),
			DestinationSlug: types.StringValue(endpointSlug),
			Enabled:         types.BoolNull(),
			ZoneSlugs:       types.SetNull(types.StringType),
		}

		resource.UnitTest(t, resource.TestCase{
			ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
			Steps: []resource.TestStep{
				{
					PreConfig: func() { t.Log("Step 1: Create pipeline (enabled)") },
					Config:    renderForwardingPipelineResource(t, resourceName, pipeline, endpoint),
					ConfigPlanChecks: resource.ConfigPlanChecks{
						PreApply: []plancheck.PlanCheck{
							plancheck.ExpectResourceAction(fullResourceName, plancheck.ResourceActionCreate),
						},
					},
					ConfigStateChecks: []statecheck.StateCheck{
						statecheck.ExpectKnownValue(fullResourceName, tfjsonpath.New("enabled"), knownvalue.Bool(true)),
						statecheck.ExpectKnownValue(fullResourceName, tfjsonpath.New("state"), knownvalue.StringExact(typesv1beta1.ForwardingPipelineState_FORWARDING_PIPELINE_STATE_ACTIVE.String())),
					},
				},
				{
					PreConfig: func() { t.Log("Step 2: No-op (verify idempotency)") },
					Config:    renderForwardingPipelineResource(t, resourceName, pipeline, endpoint),
					ConfigPlanChecks: resource.ConfigPlanChecks{
						PreApply: []plancheck.PlanCheck{
							plancheck.ExpectResourceAction(fullResourceName, plancheck.ResourceActionNoop),
						},
					},
				},
				{
					ResourceName:      fullResourceName,
					ImportState:       true,
					ImportStateId:     pipelineSlug,
					ImportStateVerify: true,
					// The resource has no id attribute; slug is the identity the
					// import passthrough reads, so verification has to match on it.
					ImportStateVerifyIdentifierAttribute: "slug",
				},
				{
					// UpdatePipeline accepts a new destination, so repointing is an
					// in-place update. Forcing replacement would leave a window with
					// no pipeline at all.
					// Holds the pipeline's Terraform address steady and keeps the
					// original endpoint in the config. Renaming the address while
					// holding the slug would put two addresses on one server object,
					// and dropping the old endpoint would have Terraform delete it
					// mid-repoint; both were tried and both fail.
					PreConfig: func() { t.Log("Repoint destination in place (no replacement)") },
					Config: renderForwardingPipelineResource(t, resourceName,
						with(pipeline, func(p *model.ForwardingPipeline) {
							p.DestinationSlug = types.StringValue(secondEndpointSlug)
						}),
						endpoint, createHTTPSEndpoint(t, secondEndpointSlug)),
					ConfigPlanChecks: resource.ConfigPlanChecks{
						PreApply: []plancheck.PlanCheck{
							plancheck.ExpectResourceAction(fullResourceName, plancheck.ResourceActionUpdate),
						},
					},
				},
			},
		})
	})

	// zone_slugs is OPTIONAL and IMMUTABLE in the proto and UpdatePipeline
	// hard-rejects a change, so an edit must plan as a replacement. Both steps
	// apply: that proves the replacement actually happens, where a PlanOnly
	// step would only prove it was planned and would pass even if the apply
	// then failed. us-lab-01a is the only registered lab zone, so the edit
	// removes the scope rather than swapping it for another zone.
	t.Run("zone_slugs_requires_replace", func(t *testing.T) {
		resourceName := "zone_slugs"
		fullResourceName := fmt.Sprintf("%s.%s", pipelineResourceName, resourceName)

		endpointSlug := slugify("zones-ep", token)
		endpoint := createHTTPSEndpoint(t, endpointSlug)

		pipeline := &model.ForwardingPipeline{
			Slug:            types.StringValue(slugify("zones-pipeline", token)),
			SourceSlug:      types.StringValue(lifecycleZoneReplaceStream),
			DestinationSlug: types.StringValue(endpointSlug),
			Enabled:         types.BoolValue(true),
			ZoneSlugs:       zoneSlugSet(t, testLabZoneSlug),
		}

		resource.UnitTest(t, resource.TestCase{
			ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
			Steps: []resource.TestStep{
				{
					PreConfig: func() { t.Log("create a zone-scoped pipeline") },
					Config:    renderForwardingPipelineResource(t, resourceName, pipeline, endpoint),
					ConfigStateChecks: []statecheck.StateCheck{
						statecheck.ExpectKnownValue(fullResourceName, tfjsonpath.New("zone_slugs"),
							knownvalue.SetExact([]knownvalue.Check{knownvalue.StringExact(testLabZoneSlug)})),
					},
				},
				{
					PreConfig: func() { t.Log("removing zone_slugs replaces the pipeline") },
					Config: renderForwardingPipelineResource(t, resourceName, with(pipeline, func(p *model.ForwardingPipeline) {
						p.ZoneSlugs = types.SetNull(types.StringType)
					}), endpoint),
					ConfigPlanChecks: resource.ConfigPlanChecks{
						PreApply: []plancheck.PlanCheck{
							plancheck.ExpectResourceAction(fullResourceName, plancheck.ResourceActionReplace),
						},
					},
					ConfigStateChecks: []statecheck.StateCheck{
						statecheck.ExpectKnownValue(fullResourceName, tfjsonpath.New("zone_slugs"), knownvalue.Null()),
					},
				},
			},
		})
	})

	// slug is the Ref: changing it is a different object. PlanOnly, so no
	// second pipeline is created.
	t.Run("slug_requires_replace", func(t *testing.T) {
		resourceName := "slug_replace"
		fullResourceName := fmt.Sprintf("%s.%s", pipelineResourceName, resourceName)

		endpointSlug := slugify("slugrep-ep", token)
		endpoint := createHTTPSEndpoint(t, endpointSlug)

		pipeline := &model.ForwardingPipeline{
			Slug:            types.StringValue(slugify("slugrep-pipeline", token)),
			SourceSlug:      types.StringValue(lifecycleSlugReplaceStream),
			DestinationSlug: types.StringValue(endpointSlug),
			Enabled:         types.BoolValue(true),
			ZoneSlugs:       types.SetNull(types.StringType),
		}

		resource.UnitTest(t, resource.TestCase{
			ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
			Steps: []resource.TestStep{
				{
					PreConfig: func() { t.Log("create the pipeline") },
					Config:    renderForwardingPipelineResource(t, resourceName, pipeline, endpoint),
				},
				{
					PreConfig: func() { t.Log("changing slug plans a replacement") },
					Config: renderForwardingPipelineResource(t, resourceName, with(pipeline, func(p *model.ForwardingPipeline) {
						p.Slug = types.StringValue(slugify("slugrep-pipeline-2", token))
					}), endpoint),
					PlanOnly:           true,
					ExpectNonEmptyPlan: true,
					ConfigPlanChecks: resource.ConfigPlanChecks{
						PostApplyPreRefresh: []plancheck.PlanCheck{
							plancheck.ExpectResourceAction(fullResourceName, plancheck.ResourceActionReplace),
						},
						PostApplyPostRefresh: []plancheck.PlanCheck{
							plancheck.ExpectResourceAction(fullResourceName, plancheck.ResourceActionReplace),
						},
					},
				},
			},
		})
	})

	// Out-of-band delete must plan a re-create. Before Read learned to call
	// RemoveResource on NotFound, refresh surfaced an error the user could not
	// act on.
	t.Run("disappears", func(t *testing.T) {
		resourceName := "disappears"
		fullResourceName := fmt.Sprintf("%s.%s", pipelineResourceName, resourceName)

		endpointSlug := slugify("gone-ep", token)
		endpoint := createHTTPSEndpoint(t, endpointSlug)

		pipelineSlug := slugify("gone-pipeline", token)
		pipeline := &model.ForwardingPipeline{
			Slug:            types.StringValue(pipelineSlug),
			SourceSlug:      types.StringValue(lifecycleDisappearsStream),
			DestinationSlug: types.StringValue(endpointSlug),
			Enabled:         types.BoolValue(true),
			ZoneSlugs:       types.SetNull(types.StringType),
		}

		resource.UnitTest(t, resource.TestCase{
			ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
			Steps: []resource.TestStep{
				{
					PreConfig: func() { t.Log("create the pipeline to be deleted out of band") },
					Config:    renderForwardingPipelineResource(t, resourceName, pipeline, endpoint),
				},
				{
					PreConfig: func() {
						t.Log("delete the pipeline behind Terraform's back")
						const deleteTimeout = 5 * time.Minute
						ctx, cancel := context.WithTimeout(t.Context(), deleteTimeout)
						defer cancel()

						client := testClient(t)
						ref := &typesv1beta1.ForwardingPipelineRef{Slug: pipelineSlug}
						_, err := client.DeletePipeline(ctx, &clusterv1beta1.DeletePipelineRequest{Ref: ref})
						require.NoError(t, err)

						// DeletePipeline starts a workflow. Wait for its result before Terraform refreshes.
						err = retry.RetryContext(ctx, deleteTimeout, func() *retry.RetryError {
							_, err := client.GetPipeline(ctx, &clusterv1beta1.GetPipelineRequest{Ref: ref})
							if coreweave.IsNotFoundError(err) {
								return nil
							}
							if err != nil {
								return retry.NonRetryableError(err)
							}
							return retry.RetryableError(fmt.Errorf("pipeline %q still exists", pipelineSlug))
						})
						require.NoError(t, err, "waiting for pipeline %q to disappear", pipelineSlug)
					},
					Config: renderForwardingPipelineResource(t, resourceName, pipeline, endpoint),
					ConfigPlanChecks: resource.ConfigPlanChecks{
						PreApply: []plancheck.PlanCheck{
							plancheck.ExpectResourceAction(fullResourceName, plancheck.ResourceActionCreate),
						},
					},
				},
			},
		})
	})

	t.Run("invalid_stream", func(t *testing.T) {
		resourceName := "invalid_stream"

		endpointSlug := slugify("badstream-ep", token)
		endpoint := createHTTPSEndpoint(t, endpointSlug)

		pipeline := &model.ForwardingPipeline{
			Slug:            types.StringValue(slugify("pipe-badstream", token)),
			SourceSlug:      types.StringValue("nonexistent-stream"),
			DestinationSlug: types.StringValue(endpointSlug),
			Enabled:         types.BoolValue(true),
			ZoneSlugs:       types.SetNull(types.StringType),
		}

		resource.UnitTest(t, resource.TestCase{
			ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
			Steps: []resource.TestStep{
				{
					PreConfig: func() { t.Log("Testing pipeline creation with invalid stream") },
					Config:    renderForwardingPipelineResource(t, resourceName, pipeline, endpoint),
					// Anchored on the offending slug rather than the server's
					// wording, so this still passes if the server rephrases the
					// rejection. The bare alternation it replaced passed on any
					// failure at all, including ones unrelated to the stream.
					ExpectError: regexp.MustCompile(`(?s)(?i)nonexistent-stream`),
				},
			},
		})
	})
}
