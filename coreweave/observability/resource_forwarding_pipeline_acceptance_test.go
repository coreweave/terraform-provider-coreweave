package observability_test

import (
	"context"
	"fmt"
	"github.com/coreweave/terraform-provider-coreweave/coreweave/observability/internal/testfixture"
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

// TestForwardingPipelineAcceptance runs the pipeline cases against a live API.
// They need an organization whose registered clusters are lab-only, and they run
// serially; both constraints are explained on TestForwardingPipeline in
// resource_forwarding_pipeline_unit_test.go, the umbrella this suite shares a prefix
// with.
func TestForwardingPipelineAcceptance(t *testing.T) {
	t.Parallel()

	t.Run("invalid_config", testForwardingPipelineInvalidConfig)
	t.Run("lifecycle", testForwardingPipelineLifecycle)
}

// runForwardingPipelineAcceptanceTest runs one pipeline case serially, which is
// what stops concurrent connector mutations from triggering Kafka rebalances in
// one another's status checks.
func runForwardingPipelineAcceptanceTest(t *testing.T, testCase resource.TestCase) {
	t.Helper()

	//nolint:forbidigo // serial Kafka Connect constraint, see TestForwardingPipelineAcceptance
	resource.Test(t, testCase)
}

// testForwardingPipelineInvalidConfig covers configurations rejected before any
// API call is made, so these are safe against any organization.
func testForwardingPipelineInvalidConfig(t *testing.T) {
	token := testfixture.TestToken(t)
	resourceName := "invalid_config"

	valid := func() *model.ForwardingPipeline {
		return &model.ForwardingPipeline{
			Slug:            types.StringValue(testfixture.Slugify("pipe-invalid", token)),
			SourceSlug:      types.StringValue(logsStreams[0]),
			DestinationSlug: types.StringValue(testfixture.Slugify("pipe-invalid-ep", token)),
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
			model: testfixture.With(valid(), func(p *model.ForwardingPipeline) {
				p.Slug = types.StringValue("ab")
			}),
			expectError: regexp.MustCompile(`(?s)slug.*at least 3`),
		},
		{
			// The server canonicalises zone slugs, so an uppercase value would
			// never match what comes back and the plan would never converge.
			name: "uppercase zone slug",
			model: testfixture.With(valid(), func(p *model.ForwardingPipeline) {
				p.ZoneSlugs = zoneSlugSet(t, "US-EAST-04A")
			}),
			expectError: regexp.MustCompile(`(?s)zone_slugs.*lowercase`),
		},
		{
			// An explicit empty set reads as "no zones" but means "all zones" to
			// the server, and reads back as null. Reject it and make the user omit
			// the attribute.
			name: "empty zone_slugs set",
			model: testfixture.With(valid(), func(p *model.ForwardingPipeline) {
				p.ZoneSlugs = types.SetValueMust(types.StringType, []attr.Value{})
			}),
			expectError: regexp.MustCompile(`(?s)zone_slugs.*at least 1`),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			runForwardingPipelineAcceptanceTest(t, resource.TestCase{
				ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
				PreCheck:                 func() { testfixture.SetAccEnvDefaults() },
				CheckDestroy:             testfixture.CheckDestroyed(t),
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

func testForwardingPipelineLifecycle(t *testing.T) {
	token := testfixture.TestToken(t)

	t.Run("stream_to_endpoint_matrix", func(t *testing.T) {
		streamsByStreamType := map[StreamType][]string{
			StreamTypeMetrics: metricsStreams,
			StreamTypeLogs:    matrixLogsStreams,
		}

		// Metrics streams have no endpoint type the provider can create today;
		// Prometheus remote write is the only destination the API accepts for
		// them, and that resource is not implemented yet.
		validEndpointsByStreamType := map[StreamType][]EndpointType{
			StreamTypeMetrics: {},
			StreamTypeLogs:    {EndpointTypeHTTPS, EndpointTypeS3},
		}

		for streamType, streamSlugs := range streamsByStreamType {
			for _, streamSlug := range streamSlugs {
				for _, endpointType := range validEndpointsByStreamType[streamType] {
					testName := fmt.Sprintf("%s_to_%s", streamSlug, endpointType)

					t.Run(testName, func(t *testing.T) {
						resourceName := fmt.Sprintf("%s_to_%s", streamSlug, endpointType)
						fullResourceName := fmt.Sprintf("%s.%s", pipelineResourceName, resourceName)

						// We end up creating many endpoint slugs that are illegally long, so we need to shorten them
						endpointSlug := testfixture.Slugify(fmt.Sprintf("p-%s-%s", streamSlug, endpointType), token)
						if len(endpointSlug) > testfixture.EndpointSlugMaxTestLength {
							endpointSlug = testfixture.Slugify(fmt.Sprintf("p-%s-%s", shorten(streamSlug), string(endpointType)), token)
						}
						if len(endpointSlug) > testfixture.EndpointSlugMaxTestLength {
							endpointSlug = testfixture.Slugify(fmt.Sprintf("p-%s-%s", shorten(streamSlug), shorten(string(endpointType))), token)
						}

						var endpoint any
						switch endpointType {
						case EndpointTypeHTTPS:
							endpoint = createHTTPSEndpoint(t, endpointSlug)
						case EndpointTypeS3:
							endpoint = createS3Endpoint(t, endpointSlug)
						}

						pipelineSlug := testfixture.Slugify(fmt.Sprintf("pipe-%s-%s", streamSlug, endpointType), token)

						// Always scope to the lab zone. A pipeline fans out one connector
						// per Kafka cluster holding the stream's topics, so an unscoped
						// pipeline creates connectors in whatever production zones the org
						// reaches -- which an acceptance test may not do. It also fails
						// there: production and QA seal endpoint credentials with
						// different keys, so a credentialed endpoint dies on crypto/rsa:
						// decryption error after the ten minute poll timeout.
						pipeline := &model.ForwardingPipeline{
							Slug:            types.StringValue(pipelineSlug),
							SourceSlug:      types.StringValue(streamSlug),
							DestinationSlug: types.StringValue(endpointSlug),
							Enabled:         types.BoolValue(true),
							ZoneSlugs:       zoneSlugSet(t, testfixture.TestLabZoneSlug),
						}

						runForwardingPipelineAcceptanceTest(t, resource.TestCase{
							ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
							PreCheck:                 func() { testfixture.SetAccEnvDefaults() },
							CheckDestroy:             testfixture.CheckDestroyed(t),
							Steps: []resource.TestStep{
								{
									PreConfig: func() {
										t.Logf("Creating pipeline: %s -> %s, endpoint: %s", streamSlug, endpointType, endpointSlug)
									},
									Config: renderForwardingPipelineResource(t, resourceName, pipeline, endpoint),
									ConfigPlanChecks: resource.ConfigPlanChecks{
										PreApply: []plancheck.PlanCheck{
											plancheck.ExpectResourceAction(fullResourceName, plancheck.ResourceActionCreate),
										},
									},
									ConfigStateChecks: []statecheck.StateCheck{
										statecheck.ExpectKnownValue(fullResourceName, tfjsonpath.New("slug"), knownvalue.StringExact(pipelineSlug)),
										statecheck.ExpectKnownValue(fullResourceName, tfjsonpath.New("source_slug"), knownvalue.StringExact(streamSlug)),
										statecheck.ExpectKnownValue(fullResourceName, tfjsonpath.New("destination_slug"), knownvalue.StringExact(endpointSlug)),
										statecheck.ExpectKnownValue(fullResourceName, tfjsonpath.New("enabled"), knownvalue.Bool(true)),
										statecheck.ExpectKnownValue(fullResourceName, tfjsonpath.New("zone_slugs"), knownvalue.SetExact([]knownvalue.Check{
											knownvalue.StringExact(testfixture.TestLabZoneSlug),
										})),
										statecheck.ExpectKnownValue(fullResourceName, tfjsonpath.New("state"), knownvalue.StringExact(typesv1beta1.ForwardingPipelineState_FORWARDING_PIPELINE_STATE_ACTIVE.String())),
									},
								},
							},
						})
					})
				}
			}
		}
	})

	t.Run("crud", func(t *testing.T) {
		resourceName := "lifecycle"
		fullResourceName := fmt.Sprintf("%s.%s", pipelineResourceName, resourceName)

		streamSlug := lifecycleCrudStream

		endpointSlug := testfixture.Slugify("lifecycle-ep", token)
		endpoint := createHTTPSEndpoint(t, endpointSlug)

		secondEndpointSlug := testfixture.Slugify("lifecycle-ep2", token)

		pipelineSlug := testfixture.Slugify("lifecycle-pipeline", token)
		pipeline := &model.ForwardingPipeline{
			Slug:            types.StringValue(pipelineSlug),
			SourceSlug:      types.StringValue(streamSlug),
			DestinationSlug: types.StringValue(endpointSlug),
			Enabled:         types.BoolValue(true),
			ZoneSlugs:       types.SetNull(types.StringType),
		}

		runForwardingPipelineAcceptanceTest(t, resource.TestCase{
			ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
			PreCheck:                 func() { testfixture.SetAccEnvDefaults() },
			CheckDestroy:             testfixture.CheckDestroyed(t),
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
					// enabled is stored and echoed but the forwarding workflow never
					// reads it, so this asserts the round trip only. It does not
					// assert that forwarding stopped, because it does not.
					PreConfig: func() { t.Log("Step 3: Disable pipeline (stored, not enforced)") },
					Config: renderForwardingPipelineResource(t, resourceName, testfixture.With(pipeline, func(p *model.ForwardingPipeline) {
						p.Enabled = types.BoolValue(false)
					}), endpoint),
					ConfigPlanChecks: resource.ConfigPlanChecks{
						PreApply: []plancheck.PlanCheck{
							plancheck.ExpectResourceAction(fullResourceName, plancheck.ResourceActionUpdate),
						},
					},
					ConfigStateChecks: []statecheck.StateCheck{
						statecheck.ExpectKnownValue(fullResourceName, tfjsonpath.New("enabled"), knownvalue.Bool(false)),
					},
				},
				{
					PreConfig: func() { t.Log("Step 4: Re-enable pipeline") },
					Config:    renderForwardingPipelineResource(t, resourceName, pipeline, endpoint),
					ConfigPlanChecks: resource.ConfigPlanChecks{
						PreApply: []plancheck.PlanCheck{
							plancheck.ExpectResourceAction(fullResourceName, plancheck.ResourceActionUpdate),
						},
					},
					ConfigStateChecks: []statecheck.StateCheck{
						statecheck.ExpectKnownValue(fullResourceName, tfjsonpath.New("enabled"), knownvalue.Bool(true)),
					},
				},
				{
					// Omitting enabled must stay null rather than being overwritten
					// with the server's false, or the apply fails with "provider
					// produced inconsistent result after apply".
					PreConfig: func() { t.Log("Step 5: Omit enabled entirely") },
					Config: renderForwardingPipelineResource(t, resourceName, testfixture.With(pipeline, func(p *model.ForwardingPipeline) {
						p.Enabled = types.BoolNull()
					}), endpoint),
					ConfigStateChecks: []statecheck.StateCheck{
						statecheck.ExpectKnownValue(fullResourceName, tfjsonpath.New("enabled"), knownvalue.Null()),
					},
				},
				{
					PreConfig: func() { t.Log("Step 6: Import") },
					Config:    renderForwardingPipelineResource(t, resourceName, pipeline, endpoint),
				},
				{
					ResourceName:      fullResourceName,
					ImportState:       true,
					ImportStateId:     pipelineSlug,
					ImportStateVerify: true,
					// The resource has no id attribute; slug is the identity the
					// import passthrough reads, so verification has to match on it.
					ImportStateVerifyIdentifierAttribute: "slug",
					// enabled is Optional with no default, so an imported pipeline
					// reads it as null regardless of what the server stored.
					//
					// updated_at moves on its own: the reconcile workflow writes
					// pipeline state once its connectors settle, which lands after
					// the apply returns, so comparing it across an import is a race
					// rather than an assertion. Observed differing by one second.
					// state and state_message are deliberately still verified.
					ImportStateVerifyIgnore: []string{"enabled", "updated_at"},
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
					PreConfig: func() { t.Log("Step 7: Repoint destination in place (no replacement)") },
					Config: renderForwardingPipelineResource(t, resourceName,
						testfixture.With(pipeline, func(p *model.ForwardingPipeline) {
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

		endpointSlug := testfixture.Slugify("zones-ep", token)
		endpoint := createHTTPSEndpoint(t, endpointSlug)

		pipeline := &model.ForwardingPipeline{
			Slug:            types.StringValue(testfixture.Slugify("zones-pipeline", token)),
			SourceSlug:      types.StringValue(lifecycleZoneReplaceStream),
			DestinationSlug: types.StringValue(endpointSlug),
			Enabled:         types.BoolValue(true),
			ZoneSlugs:       zoneSlugSet(t, testfixture.TestLabZoneSlug),
		}

		runForwardingPipelineAcceptanceTest(t, resource.TestCase{
			ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
			PreCheck:                 func() { testfixture.SetAccEnvDefaults() },
			CheckDestroy:             testfixture.CheckDestroyed(t),
			Steps: []resource.TestStep{
				{
					PreConfig: func() { t.Log("create a zone-scoped pipeline") },
					Config:    renderForwardingPipelineResource(t, resourceName, pipeline, endpoint),
					ConfigStateChecks: []statecheck.StateCheck{
						statecheck.ExpectKnownValue(fullResourceName, tfjsonpath.New("zone_slugs"),
							knownvalue.SetExact([]knownvalue.Check{knownvalue.StringExact(testfixture.TestLabZoneSlug)})),
					},
				},
				{
					PreConfig: func() { t.Log("removing zone_slugs replaces the pipeline") },
					Config: renderForwardingPipelineResource(t, resourceName, testfixture.With(pipeline, func(p *model.ForwardingPipeline) {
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

		endpointSlug := testfixture.Slugify("slugrep-ep", token)
		endpoint := createHTTPSEndpoint(t, endpointSlug)

		pipeline := &model.ForwardingPipeline{
			Slug:            types.StringValue(testfixture.Slugify("slugrep-pipeline", token)),
			SourceSlug:      types.StringValue(lifecycleSlugReplaceStream),
			DestinationSlug: types.StringValue(endpointSlug),
			Enabled:         types.BoolValue(true),
			ZoneSlugs:       types.SetNull(types.StringType),
		}

		runForwardingPipelineAcceptanceTest(t, resource.TestCase{
			ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
			PreCheck:                 func() { testfixture.SetAccEnvDefaults() },
			CheckDestroy:             testfixture.CheckDestroyed(t),
			Steps: []resource.TestStep{
				{
					PreConfig: func() { t.Log("create the pipeline") },
					Config:    renderForwardingPipelineResource(t, resourceName, pipeline, endpoint),
				},
				{
					PreConfig: func() { t.Log("changing slug plans a replacement") },
					Config: renderForwardingPipelineResource(t, resourceName, testfixture.With(pipeline, func(p *model.ForwardingPipeline) {
						p.Slug = types.StringValue(testfixture.Slugify("slugrep-pipeline-2", token))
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

		endpointSlug := testfixture.Slugify("gone-ep", token)
		endpoint := createHTTPSEndpoint(t, endpointSlug)

		pipelineSlug := testfixture.Slugify("gone-pipeline", token)
		pipeline := &model.ForwardingPipeline{
			Slug:            types.StringValue(pipelineSlug),
			SourceSlug:      types.StringValue(lifecycleDisappearsStream),
			DestinationSlug: types.StringValue(endpointSlug),
			Enabled:         types.BoolValue(true),
			ZoneSlugs:       types.SetNull(types.StringType),
		}

		runForwardingPipelineAcceptanceTest(t, resource.TestCase{
			ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
			PreCheck:                 func() { testfixture.SetAccEnvDefaults() },
			CheckDestroy:             testfixture.CheckDestroyed(t),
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

						client := testfixture.TestClient(t)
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

		endpointSlug := testfixture.Slugify("badstream-ep", token)
		endpoint := createHTTPSEndpoint(t, endpointSlug)

		pipeline := &model.ForwardingPipeline{
			Slug:            types.StringValue(testfixture.Slugify("pipe-badstream", token)),
			SourceSlug:      types.StringValue("nonexistent-stream"),
			DestinationSlug: types.StringValue(endpointSlug),
			Enabled:         types.BoolValue(true),
			ZoneSlugs:       types.SetNull(types.StringType),
		}

		runForwardingPipelineAcceptanceTest(t, resource.TestCase{
			ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
			PreCheck:                 func() { testfixture.SetAccEnvDefaults() },
			CheckDestroy:             testfixture.CheckDestroyed(t),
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
