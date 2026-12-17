package observability_test

import (
	"fmt"
	"regexp"
	"testing"
	"time"

	clusterv1beta1 "buf.build/gen/go/coreweave/telemetry-relay/protocolbuffers/go/coreweave/telemetryrelay/svc/cluster/v1beta1"
	typesv1beta1 "buf.build/gen/go/coreweave/telemetry-relay/protocolbuffers/go/coreweave/telemetryrelay/types/v1beta1"
	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connectproto"
	"github.com/coreweave/terraform-provider-coreweave/coreweave/observability/internal/endpoint"
	"github.com/coreweave/terraform-provider-coreweave/coreweave/observability/internal/model"
	"github.com/coreweave/terraform-provider-coreweave/coreweave/observability/internal/testfixture"
	"github.com/coreweave/terraform-provider-coreweave/internal/provider"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
	"github.com/stretchr/testify/require"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
)

func TestForwardingEndpointHTTPSAcceptance(t *testing.T) {
	t.Parallel()

	// invalid_config asserts the plan-time validators reject what buf.validate
	// would otherwise only reject at apply. Every step here fails before any
	// resource is created, so nothing needs sweeping.
	t.Run("invalid_config", func(t *testing.T) {
		t.Parallel()

		token := testfixture.TestToken(t)
		resourceName := fmt.Sprintf("test_acc_https_invalid_%s", token)

		valid := func() *model.ForwardingEndpointHTTPS {
			return &model.ForwardingEndpointHTTPS{
				ForwardingEndpointCore: model.ForwardingEndpointCore{
					Slug:        types.StringValue(testfixture.Slugify("https-invalid", token)),
					DisplayName: types.StringValue("Invalid Config Probe"),
				},
				Endpoint: types.StringValue(testfixture.TestHTTPSEndpointURL),
			}
		}

		cases := []struct {
			name        string
			model       *model.ForwardingEndpointHTTPS
			expectError *regexp.Regexp
		}{
			{
				name: "slug too short",
				model: testfixture.With(valid(), func(m *model.ForwardingEndpointHTTPS) {
					m.Slug = types.StringValue("ab")
				}),
				expectError: regexp.MustCompile(`(?s)slug.*at least 3`),
			},
			{
				name: "slug has an illegal leading hyphen",
				model: testfixture.With(valid(), func(m *model.ForwardingEndpointHTTPS) {
					m.Slug = types.StringValue("-leading-hyphen")
				}),
				expectError: regexp.MustCompile(`(?s)slug.*alphanumeric`),
			},
			{
				name: "display_name is empty",
				model: testfixture.With(valid(), func(m *model.ForwardingEndpointHTTPS) {
					m.DisplayName = types.StringValue("")
				}),
				expectError: regexp.MustCompile(`(?s)display_name.*at least 1`),
			},
			{
				name: "endpoint is plain http",
				model: testfixture.With(valid(), func(m *model.ForwardingEndpointHTTPS) {
					m.Endpoint = types.StringValue("http://insecure.example.com/ingest")
				}),
				expectError: regexp.MustCompile(`(?s)endpoint.*https://`),
			},
			{
				name: "compression is not a member of the enum",
				model: testfixture.With(valid(), func(m *model.ForwardingEndpointHTTPS) {
					m.Compression = types.StringValue("COMPRESSION_TYPE_BROTLI")
				}),
				expectError: regexp.MustCompile(`(?s)compression.*COMPRESSION_TYPE_GZIP`),
			},
			{
				// COMPRESSION_TYPE_UNSPECIFIED is the enum's zero value, which means
				// "never configured". Publishing it as a legal configurable value
				// would be permanent, so the OneOf list drops it.
				name: "compression is the UNSPECIFIED zero value",
				model: testfixture.With(valid(), func(m *model.ForwardingEndpointHTTPS) {
					m.Compression = types.StringValue("COMPRESSION_TYPE_UNSPECIFIED")
				}),
				expectError: regexp.MustCompile(`(?s)compression.*COMPRESSION_TYPE_NONE`),
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				resource.ParallelTest(t, resource.TestCase{
					ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
					PreCheck:                 func() { testfixture.SetAccEnvDefaults() },
					CheckDestroy:             testfixture.CheckDestroyed(t),
					Steps: []resource.TestStep{
						{
							Config:      testfixture.RenderHTTPSEndpointResource(resourceName, tc.model),
							PlanOnly:    true,
							ExpectError: tc.expectError,
						},
					},
				})
			})
		}
	})

	t.Run("lifecycle", func(t *testing.T) {
		token := testfixture.TestToken(t)
		resourceName := fmt.Sprintf("test_acc_https_%s", token)
		fullResourceName := fmt.Sprintf("%s.%s", testfixture.HTTPSEndpointResourceName, resourceName)

		baseModel := &model.ForwardingEndpointHTTPS{
			ForwardingEndpointCore: model.ForwardingEndpointCore{
				Slug:        types.StringValue(testfixture.Slugify("https-fe", token)),
				DisplayName: types.StringValue("Test HTTPS Endpoint"),
			},
			Endpoint: types.StringValue(testfixture.TestHTTPSEndpointURL),
		}

		resource.ParallelTest(t, resource.TestCase{
			ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
			PreCheck:                 func() { testfixture.SetAccEnvDefaults() },
			CheckDestroy:             testfixture.CheckDestroyed(t),
			Steps: []resource.TestStep{
				createHTTPSEndpointTestStep(t, httpsEndpointTestStep{
					TestName:     "initial HTTPS forwarding endpoint",
					ResourceName: resourceName,
					Model:        baseModel,
					ConfigPlanChecks: resource.ConfigPlanChecks{
						PreApply: []plancheck.PlanCheck{
							plancheck.ExpectResourceAction(fullResourceName, plancheck.ResourceActionCreate),
						},
					},
				}),
				createHTTPSEndpointTestStep(t, httpsEndpointTestStep{
					TestName:     "no-op (noop)",
					ResourceName: resourceName,
					Model:        baseModel,
					ConfigPlanChecks: resource.ConfigPlanChecks{
						PreApply: []plancheck.PlanCheck{
							plancheck.ExpectResourceAction(fullResourceName, plancheck.ResourceActionNoop),
						},
					},
				}),
				// Updates the endpoint URL rather than display_name. UpdateEndpoint
				// rejects any changed display_name as immutable, though the proto
				// marks it REQUIRED and reserves "cannot be changed after creation"
				// for the config oneof. Restore display_name here once the server
				// stops rejecting it; it is the more natural thing to assert.
				createHTTPSEndpointTestStep(t, httpsEndpointTestStep{
					TestName:     "update endpoint url (update)",
					ResourceName: resourceName,
					Model: testfixture.With(baseModel, func(m *model.ForwardingEndpointHTTPS) {
						m.Endpoint = types.StringValue("https://192.0.2.1/ingest-v2")
					}),
					ConfigPlanChecks: resource.ConfigPlanChecks{
						PreApply: []plancheck.PlanCheck{
							plancheck.ExpectResourceAction(fullResourceName, plancheck.ResourceActionUpdate),
						},
					},
				}),
				createHTTPSEndpointTestStep(t, httpsEndpointTestStep{
					TestName:     "revert endpoint url (update)",
					ResourceName: resourceName,
					Model:        baseModel,
					ConfigPlanChecks: resource.ConfigPlanChecks{
						PreApply: []plancheck.PlanCheck{
							plancheck.ExpectResourceAction(fullResourceName, plancheck.ResourceActionUpdate),
						},
					},
				}),
				{
					PreConfig: func() {
						t.Log("import")
					},
					ResourceName:      fullResourceName,
					ImportState:       true,
					ImportStateId:     baseModel.Slug.ValueString(),
					ImportStateVerify: true,
					// The resource has no id attribute; slug is the identity the
					// import passthrough reads, so verification has to match on it.
					ImportStateVerifyIdentifierAttribute: "slug",
					// Write-only credential inputs and the user-owned rotation counter
					// are not recoverable from the API, so import cannot reproduce them.
					ImportStateVerifyIgnore: []string{"credentials", "credentials_version"},
				},
				// slug is the Ref: changing it is a different object, so the plan must
				// be a replace rather than an in-place update the API cannot honor.
				createHTTPSEndpointTestStep(t, httpsEndpointTestStep{
					TestName:     "update slug (requires replacement, plan only)",
					ResourceName: resourceName,
					Model: testfixture.With(baseModel, func(m *model.ForwardingEndpointHTTPS) {
						m.Slug = types.StringValue(testfixture.Slugify("https-fe2", token))
					}),
					ConfigPlanChecks: resource.ConfigPlanChecks{
						PostApplyPreRefresh: []plancheck.PlanCheck{
							plancheck.ExpectResourceAction(fullResourceName, plancheck.ResourceActionReplace),
						},
						PostApplyPostRefresh: []plancheck.PlanCheck{
							plancheck.ExpectResourceAction(fullResourceName, plancheck.ResourceActionReplace),
						},
					},
					Options: []testfixture.TestStepOption{testfixture.TestStepOptionPlanOnly(true), testfixture.TestStepOptionExpectNonEmptyPlan(true)},
				}),
			},
		})
	})

	t.Run("tls", func(t *testing.T) {
		token := testfixture.TestToken(t)
		resourceName := fmt.Sprintf("test_acc_https_tls_%s", token)
		fullResourceName := fmt.Sprintf("%s.%s", testfixture.HTTPSEndpointResourceName, resourceName)

		baseModel := &model.ForwardingEndpointHTTPS{
			ForwardingEndpointCore: model.ForwardingEndpointCore{
				Slug:        types.StringValue(testfixture.Slugify("https-tls", token)),
				DisplayName: types.StringValue("Test HTTPS Endpoint with TLS"),
			},
			Endpoint: types.StringValue(testfixture.TestHTTPSEndpointURL),
			TLS: &model.TLSConfig{
				CertificateAuthorityData: types.StringValue(testfixture.TestCACertificateData),
			},
		}

		resource.ParallelTest(t, resource.TestCase{
			ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
			PreCheck:                 func() { testfixture.SetAccEnvDefaults() },
			CheckDestroy:             testfixture.CheckDestroyed(t),
			Steps: []resource.TestStep{
				createHTTPSEndpointTestStep(t, httpsEndpointTestStep{
					TestName:     "initial HTTPS endpoint with TLS",
					ResourceName: resourceName,
					Model:        baseModel,
					ConfigPlanChecks: resource.ConfigPlanChecks{
						PreApply: []plancheck.PlanCheck{
							plancheck.ExpectResourceAction(fullResourceName, plancheck.ResourceActionCreate),
						},
					},
				}),
				createHTTPSEndpointTestStep(t, httpsEndpointTestStep{
					TestName:     "no-op (noop)",
					ResourceName: resourceName,
					Model:        baseModel,
					ConfigPlanChecks: resource.ConfigPlanChecks{
						PreApply: []plancheck.PlanCheck{
							plancheck.ExpectResourceAction(fullResourceName, plancheck.ResourceActionNoop),
						},
					},
				}),
				createHTTPSEndpointTestStep(t, httpsEndpointTestStep{
					TestName:     "remove TLS (update)",
					ResourceName: resourceName,
					Model: testfixture.With(baseModel, func(m *model.ForwardingEndpointHTTPS) {
						m.TLS = nil
					}),
					ExtraChecks: []statecheck.StateCheck{
						statecheck.ExpectKnownValue(fullResourceName, tfjsonpath.New("tls"), knownvalue.Null()),
					},
					ConfigPlanChecks: resource.ConfigPlanChecks{
						PreApply: []plancheck.PlanCheck{
							plancheck.ExpectResourceAction(fullResourceName, plancheck.ResourceActionUpdate),
						},
					},
				}),
				createHTTPSEndpointTestStep(t, httpsEndpointTestStep{
					TestName:     "add TLS back (update)",
					ResourceName: resourceName,
					Model:        baseModel,
					ConfigPlanChecks: resource.ConfigPlanChecks{
						PreApply: []plancheck.PlanCheck{
							plancheck.ExpectResourceAction(fullResourceName, plancheck.ResourceActionUpdate),
						},
					},
				}),
			},
		})
	})

	// compression is Optional and never Optional+Computed, which is what makes
	// removal clear the value instead of silently preserving it. The third step
	// is the one that proves it.
	t.Run("compression", func(t *testing.T) {
		token := testfixture.TestToken(t)
		resourceName := fmt.Sprintf("test_acc_https_compression_%s", token)
		fullResourceName := fmt.Sprintf("%s.%s", testfixture.HTTPSEndpointResourceName, resourceName)

		baseModel := &model.ForwardingEndpointHTTPS{
			ForwardingEndpointCore: model.ForwardingEndpointCore{
				Slug:        types.StringValue(testfixture.Slugify("https-compress", token)),
				DisplayName: types.StringValue("Test HTTPS Endpoint Compression"),
			},
			Endpoint:    types.StringValue(testfixture.TestHTTPSEndpointURL),
			Compression: types.StringValue(typesv1beta1.HTTPSConfig_COMPRESSION_TYPE_GZIP.String()),
		}

		resource.ParallelTest(t, resource.TestCase{
			ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
			PreCheck:                 func() { testfixture.SetAccEnvDefaults() },
			CheckDestroy:             testfixture.CheckDestroyed(t),
			Steps: []resource.TestStep{
				createHTTPSEndpointTestStep(t, httpsEndpointTestStep{
					TestName:     "create with gzip compression",
					ResourceName: resourceName,
					Model:        baseModel,
					ConfigPlanChecks: resource.ConfigPlanChecks{
						PreApply: []plancheck.PlanCheck{
							plancheck.ExpectResourceAction(fullResourceName, plancheck.ResourceActionCreate),
						},
					},
				}),
				createHTTPSEndpointTestStep(t, httpsEndpointTestStep{
					TestName:     "change compression to explicit NONE",
					ResourceName: resourceName,
					Model: testfixture.With(baseModel, func(m *model.ForwardingEndpointHTTPS) {
						m.Compression = types.StringValue(typesv1beta1.HTTPSConfig_COMPRESSION_TYPE_NONE.String())
					}),
					ConfigPlanChecks: resource.ConfigPlanChecks{
						PreApply: []plancheck.PlanCheck{
							plancheck.ExpectResourceAction(fullResourceName, plancheck.ResourceActionUpdate),
						},
					},
				}),
				createHTTPSEndpointTestStep(t, httpsEndpointTestStep{
					// Removing the attribute must read back as null (UNSPECIFIED, "never
					// configured"), not as the previous value. Optional+Computed would
					// fail here.
					TestName:     "remove compression clears it",
					ResourceName: resourceName,
					Model: testfixture.With(baseModel, func(m *model.ForwardingEndpointHTTPS) {
						m.Compression = types.StringNull()
					}),
					ConfigPlanChecks: resource.ConfigPlanChecks{
						PreApply: []plancheck.PlanCheck{
							plancheck.ExpectResourceAction(fullResourceName, plancheck.ResourceActionUpdate),
						},
					},
				}),
				createHTTPSEndpointTestStep(t, httpsEndpointTestStep{
					TestName:     "no-op after removal",
					ResourceName: resourceName,
					Model: testfixture.With(baseModel, func(m *model.ForwardingEndpointHTTPS) {
						m.Compression = types.StringNull()
					}),
					ConfigPlanChecks: resource.ConfigPlanChecks{
						PreApply: []plancheck.PlanCheck{
							plancheck.ExpectResourceAction(fullResourceName, plancheck.ResourceActionNoop),
						},
					},
				}),
			},
		})
	})

	// credentials walks the whole PRESERVE / REPLACE / CLEAR table. Every step
	// here would have failed before Update learned to read req.Config: the
	// plan's write-only values are null, so the request carried
	// {username: "", password: ""} and the API's min_len rule rejected it.
	t.Run("credentials", func(t *testing.T) {
		token := testfixture.TestToken(t)
		resourceName := fmt.Sprintf("test_acc_https_creds_%s", token)
		fullResourceName := fmt.Sprintf("%s.%s", testfixture.HTTPSEndpointResourceName, resourceName)

		baseModel := &model.ForwardingEndpointHTTPS{
			ForwardingEndpointCore: model.ForwardingEndpointCore{
				Slug:               types.StringValue(testfixture.Slugify("https-creds", token)),
				DisplayName:        types.StringValue("Test HTTPS Endpoint Credentials"),
				CredentialsVersion: types.Int64Value(1),
			},
			Endpoint: types.StringValue(testfixture.TestHTTPSEndpointURL),
			Credentials: &model.HTTPSCredentials{
				BasicAuth: &model.BasicAuthCredentials{
					Username: types.StringValue("telemetry"),
					Password: types.StringValue("first-password"),
				},
			},
		}

		const newURL = "https://192.0.2.1/ingest-v2"
		changedURL := testfixture.With(baseModel, func(m *model.ForwardingEndpointHTTPS) {
			m.Endpoint = types.StringValue(newURL)
		})
		var afterCreate time.Time

		resource.ParallelTest(t, resource.TestCase{
			ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
			PreCheck:                 func() { testfixture.SetAccEnvDefaults() },
			CheckDestroy:             testfixture.CheckDestroyed(t),
			Steps: []resource.TestStep{
				createHTTPSEndpointTestStep(t, httpsEndpointTestStep{
					TestName:     "create with basic auth credentials",
					ResourceName: resourceName,
					Model:        baseModel,
					ConfigPlanChecks: resource.ConfigPlanChecks{
						PreApply: []plancheck.PlanCheck{
							plancheck.ExpectResourceAction(fullResourceName, plancheck.ResourceActionCreate),
						},
					},
					ExtraChecks: []statecheck.StateCheck{
						// Write-only values must never reach state.
						statecheck.ExpectKnownValue(fullResourceName, tfjsonpath.New("credentials").AtMapKey("basic_auth").AtMapKey("password"), knownvalue.Null()),
						statecheck.ExpectKnownValue(fullResourceName, tfjsonpath.New("credentials").AtMapKey("basic_auth").AtMapKey("username"), knownvalue.Null()),
						testfixture.CaptureCredentialsUpdatedAt(t, baseModel.Slug.ValueString(), &afterCreate),
					},
				}),
				createHTTPSEndpointTestStep(t, httpsEndpointTestStep{
					// The secret changes but the version does not. This is the documented
					// cost of the version counter: PRESERVE is sent, the stored
					// credentials are untouched, and credentials_updated_at must not move.
					TestName:     "changed secret without a version bump is a no-op (PRESERVE)",
					ResourceName: resourceName,
					// Carries a spec change alongside the secret so the step proves a
					// spec update does not rewrite credentials. That was display_name
					// until the server began rejecting it as immutable; compression is
					// equivalent here and, unlike the endpoint URL, is not an input to
					// the credential AAD.
					Model: testfixture.With(baseModel, func(m *model.ForwardingEndpointHTTPS) {
						m.Compression = types.StringValue("COMPRESSION_TYPE_GZIP")
						m.Credentials = &model.HTTPSCredentials{
							BasicAuth: &model.BasicAuthCredentials{
								Username: types.StringValue("telemetry"),
								Password: types.StringValue("ignored-without-a-version-bump"),
							},
						}
					}),
					ConfigPlanChecks: resource.ConfigPlanChecks{
						PreApply: []plancheck.PlanCheck{
							plancheck.ExpectResourceAction(fullResourceName, plancheck.ResourceActionUpdate),
						},
					},
					ExtraChecks: []statecheck.StateCheck{
						testfixture.ExpectCredentialsUpdatedAt(t, baseModel.Slug.ValueString(), &afterCreate, false),
					},
				}),
				createHTTPSEndpointTestStep(t, httpsEndpointTestStep{
					TestName:     "reject a URL change without a credentials version bump at plan time",
					ResourceName: resourceName,
					Model:        changedURL,
					Options:      []testfixture.TestStepOption{testfixture.TestStepOptionPlanOnly(true)},
					ExpectError:  regexp.MustCompile(`Credentials must be updated when the address changes`),
				}),
				createHTTPSEndpointTestStep(t, httpsEndpointTestStep{
					TestName:     "change the URL and rotate the secret with a credentials version bump (REPLACE)",
					ResourceName: resourceName,
					PreConfig: func() {
						// Send PRESERVE directly because the Terraform plan never reaches UpdateEndpoint.
						ctx := t.Context()
						client := testfixture.TestClient(t)
						ref := &typesv1beta1.ForwardingEndpointRef{Slug: baseModel.Slug.ValueString()}
						spec := &typesv1beta1.ForwardingEndpointSpec{DisplayName: baseModel.DisplayName.ValueString()}
						spec.SetHttps(&typesv1beta1.HTTPSConfig{Endpoint: newURL})

						_, err := client.UpdateEndpoint(ctx, &clusterv1beta1.UpdateEndpointRequest{
							Ref:              ref,
							Spec:             spec,
							CredentialAction: clusterv1beta1.UpdateEndpointRequest_CREDENTIAL_ACTION_PRESERVE,
						})
						var apiErr *connect.Error
						require.ErrorAs(t, err, &apiErr)
						require.Equal(t, connect.CodeInvalidArgument, apiErr.Code())

						var fields []string
						for _, detail := range apiErr.Details() {
							value, err := connectproto.UnmarshalErrorDetail(detail)
							require.NoError(t, err)
							if badRequest, ok := value.(*errdetails.BadRequest); ok {
								for _, violation := range badRequest.GetFieldViolations() {
									fields = append(fields, violation.GetField())
								}
							}
						}
						require.Contains(t, fields, "spec.config")

						response, err := client.GetEndpoint(ctx, &clusterv1beta1.GetEndpointRequest{Ref: ref})
						require.NoError(t, err)
						endpoint := response.GetEndpoint()
						require.Equal(t, testfixture.TestHTTPSEndpointURL, endpoint.GetSpec().GetHttps().GetEndpoint())
						require.True(t, endpoint.GetStatus().GetCredentialsConfigured())
						require.Equal(t, afterCreate, endpoint.GetStatus().GetCredentialsUpdatedAt().AsTime())
					},
					Model: testfixture.With(changedURL, func(m *model.ForwardingEndpointHTTPS) {
						m.CredentialsVersion = types.Int64Value(2)
						m.Credentials = &model.HTTPSCredentials{
							BasicAuth: &model.BasicAuthCredentials{
								Username: types.StringValue("telemetry"),
								Password: types.StringValue("second-password"),
							},
						}
					}),
					ConfigPlanChecks: resource.ConfigPlanChecks{
						PreApply: []plancheck.PlanCheck{
							plancheck.ExpectResourceAction(fullResourceName, plancheck.ResourceActionUpdate),
						},
					},
					ExtraChecks: []statecheck.StateCheck{
						testfixture.ExpectCredentialsUpdatedAt(t, baseModel.Slug.ValueString(), &afterCreate, true),
					},
				}),
				createHTTPSEndpointTestStep(t, httpsEndpointTestStep{
					// The credential type is fixed once set, so the switch is
					// refused while planning. The next two steps clear and reconfigure.
					TestName:     "switching auth method in place is refused",
					ResourceName: resourceName,
					Model: testfixture.With(changedURL, func(m *model.ForwardingEndpointHTTPS) {
						m.CredentialsVersion = types.Int64Value(3)
						m.Credentials = &model.HTTPSCredentials{
							AuthHeaders: &model.AuthHeadersCredentials{
								Headers: authHeaders(t, map[string]string{"X-API-Key": "header-secret"}),
							},
						}
					}),
					ExpectError: regexp.MustCompile(`Credential type cannot be changed`),
				}),
				createHTTPSEndpointTestStep(t, httpsEndpointTestStep{
					// The same switch with the counter untouched, which used to
					// report success while basic auth stayed live.
					TestName:     "switching auth method without a version bump is refused",
					ResourceName: resourceName,
					Model: testfixture.With(changedURL, func(m *model.ForwardingEndpointHTTPS) {
						// The last applied step set 2; baseModel carries 1.
						m.CredentialsVersion = types.Int64Value(2)
						m.Credentials = &model.HTTPSCredentials{
							AuthHeaders: &model.AuthHeadersCredentials{
								Headers: authHeaders(t, map[string]string{"X-API-Key": "header-secret"}),
							},
						}
					}),
					ExpectError: regexp.MustCompile(`Credential type cannot be changed`),
				}),
				createHTTPSEndpointTestStep(t, httpsEndpointTestStep{
					// Removing the block sends CLEAR, which is legal for HTTPS (unlike
					// S3). credentials_configured flips to false.
					TestName:     "removing the credentials block clears them (CLEAR)",
					ResourceName: resourceName,
					Model: testfixture.With(changedURL, func(m *model.ForwardingEndpointHTTPS) {
						m.Credentials = nil
						m.CredentialsVersion = types.Int64Null()
					}),
					ConfigPlanChecks: resource.ConfigPlanChecks{
						PreApply: []plancheck.PlanCheck{
							plancheck.ExpectResourceAction(fullResourceName, plancheck.ResourceActionUpdate),
						},
					},
				}),
				createHTTPSEndpointTestStep(t, httpsEndpointTestStep{
					// Adds back with the *other* auth method, which the clear above
					// makes legal: the stored credential type is gone, so there is
					// nothing for the server to refuse a change against. This is the
					// supported route to switching method, and the pair of steps is
					// what proves the earlier refusal is about changing in place
					// rather than about header auth being unusable.
					TestName:     "adding credentials back with the other method (REPLACE)",
					ResourceName: resourceName,
					Model: testfixture.With(changedURL, func(m *model.ForwardingEndpointHTTPS) {
						m.CredentialsVersion = types.Int64Value(3)
						m.Credentials = &model.HTTPSCredentials{
							AuthHeaders: &model.AuthHeadersCredentials{
								Headers: authHeaders(t, map[string]string{"X-API-Key": "header-secret"}),
							},
						}
					}),
					ConfigPlanChecks: resource.ConfigPlanChecks{
						PreApply: []plancheck.PlanCheck{
							plancheck.ExpectResourceAction(fullResourceName, plancheck.ResourceActionUpdate),
						},
					},
				}),
			},
		})
	})

	t.Run("header_credentials", func(t *testing.T) {
		token := testfixture.TestToken(t)
		resourceName := fmt.Sprintf("test_acc_https_hdrcreds_%s", token)
		fullResourceName := fmt.Sprintf("%s.%s", testfixture.HTTPSEndpointResourceName, resourceName)

		// The credentials subtest above reaches header auth only through
		// basic_auth -> CLEAR -> REPLACE, and only ever with one header. This
		// one creates with header auth outright and with several. One value
		// carries colons, a semicolon and internal spaces — legal where ',' is
		// not — so HCL rendering or the write-only path mangling a realistic
		// value shows up here rather than at a customer's endpoint.
		baseModel := &model.ForwardingEndpointHTTPS{
			ForwardingEndpointCore: model.ForwardingEndpointCore{
				Slug:               types.StringValue(testfixture.Slugify("https-hdrcreds", token)),
				DisplayName:        types.StringValue("Test HTTPS Endpoint Header Credentials"),
				CredentialsVersion: types.Int64Value(1),
			},
			Endpoint: types.StringValue(testfixture.TestHTTPSEndpointURL),
			Credentials: &model.HTTPSCredentials{
				AuthHeaders: &model.AuthHeadersCredentials{
					Headers: authHeaders(t, map[string]string{
						"X-API-Key":           "first-key",
						"X-Tenant-Id":         "acc-tenant",
						"Authorization":       "Bearer first-token",
						"X-Forwarded-Context": "tenant:acc-tenant; region:us-lab-01a",
					}),
				},
			},
		}

		var afterCreate time.Time

		resource.ParallelTest(t, resource.TestCase{
			ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
			PreCheck:                 func() { testfixture.SetAccEnvDefaults() },
			CheckDestroy:             testfixture.CheckDestroyed(t),
			Steps: []resource.TestStep{
				createHTTPSEndpointTestStep(t, httpsEndpointTestStep{
					TestName:     "create with header auth credentials",
					ResourceName: resourceName,
					Model:        baseModel,
					ConfigPlanChecks: resource.ConfigPlanChecks{
						PreApply: []plancheck.PlanCheck{
							plancheck.ExpectResourceAction(fullResourceName, plancheck.ResourceActionCreate),
						},
					},
					ExtraChecks: []statecheck.StateCheck{
						// headers is WriteOnly, so the whole map stays out of state.
						statecheck.ExpectKnownValue(fullResourceName, tfjsonpath.New("credentials").AtMapKey("auth_headers").AtMapKey("headers"), knownvalue.Null()),
						testfixture.CaptureCredentialsUpdatedAt(t, baseModel.Slug.ValueString(), &afterCreate),
					},
				}),
				createHTTPSEndpointTestStep(t, httpsEndpointTestStep{
					// Rotation is only proven for basic_auth above. The version
					// counter is credential-type agnostic, so this asserts the
					// header path reaches the same REPLACE.
					TestName:     "bumping credentials_version rotates the headers (REPLACE)",
					ResourceName: resourceName,
					Model: testfixture.With(baseModel, func(m *model.ForwardingEndpointHTTPS) {
						m.CredentialsVersion = types.Int64Value(2)
						m.Credentials = &model.HTTPSCredentials{
							AuthHeaders: &model.AuthHeadersCredentials{
								Headers: authHeaders(t, map[string]string{
									"X-API-Key":           "second-key",
									"X-Tenant-Id":         "acc-tenant",
									"Authorization":       "Bearer second-token",
									"X-Forwarded-Context": "tenant:acc-tenant; region:us-east-04a",
								}),
							},
						}
					}),
					ConfigPlanChecks: resource.ConfigPlanChecks{
						PreApply: []plancheck.PlanCheck{
							plancheck.ExpectResourceAction(fullResourceName, plancheck.ResourceActionUpdate),
						},
					},
					ExtraChecks: []statecheck.StateCheck{
						testfixture.ExpectCredentialsUpdatedAt(t, baseModel.Slug.ValueString(), &afterCreate, true),
					},
				}),
			},
		})
	})

	t.Run("invalid_credentials", func(t *testing.T) {
		token := testfixture.TestToken(t)
		resourceName := fmt.Sprintf("test_acc_https_badcreds_%s", token)

		valid := func() *model.ForwardingEndpointHTTPS {
			return &model.ForwardingEndpointHTTPS{
				ForwardingEndpointCore: model.ForwardingEndpointCore{
					Slug:        types.StringValue(testfixture.Slugify("https-badcreds", token)),
					DisplayName: types.StringValue("Bad Credentials Probe"),
				},
				Endpoint: types.StringValue(testfixture.TestHTTPSEndpointURL),
			}
		}

		cases := []struct {
			name        string
			model       *model.ForwardingEndpointHTTPS
			expectError *regexp.Regexp
		}{
			{
				// ConfigValidators catches this at the attribute; protovalidate would
				// only see it once the whole request was assembled.
				name: "two auth methods at once",
				model: testfixture.With(valid(), func(m *model.ForwardingEndpointHTTPS) {
					m.Credentials = &model.HTTPSCredentials{
						BasicAuth: &model.BasicAuthCredentials{
							Username: types.StringValue("telemetry"),
							Password: types.StringValue("secret"),
						},
						AuthHeaders: &model.AuthHeadersCredentials{
							Headers: authHeaders(t, map[string]string{"X-API-Key": "secret"}),
						},
					}
				}),
				expectError: regexp.MustCompile(`(?s)(?i)cannot\s+be\s+configured\s+together`),
			},
			{
				// Content-Type is set by the connector. This rule lives only in the
				// proto's CEL; before ValidateConfig validated the request rather than
				// the bare endpoint message, it could not fire until apply.
				name: "reserved header name",
				model: testfixture.With(valid(), func(m *model.ForwardingEndpointHTTPS) {
					m.Credentials = &model.HTTPSCredentials{
						AuthHeaders: &model.AuthHeadersCredentials{
							Headers: authHeaders(t, map[string]string{"Content-Type": "application/json"}),
						},
					}
				}),
				expectError: regexp.MustCompile(`(?s)(?i)cannot be overridden`),
			},
			{
				name: "header names differing only by case",
				model: testfixture.With(valid(), func(m *model.ForwardingEndpointHTTPS) {
					m.Credentials = &model.HTTPSCredentials{
						AuthHeaders: &model.AuthHeadersCredentials{
							Headers: authHeaders(t, map[string]string{"X-Api-Key": "a", "x-api-key": "b"}),
						},
					}
				}),
				// \s+ rather than literal spaces: terraform wraps diagnostic text, so
				// a pattern spanning the wrap point never matches.
				expectError: regexp.MustCompile(`(?s)(?i)unique\s+ignoring\s+case`),
			},
			{
				name: "empty credentials block",
				model: testfixture.With(valid(), func(m *model.ForwardingEndpointHTTPS) {
					m.Credentials = &model.HTTPSCredentials{}
				}),
				// The provider's own diagnostic summary, not the detail prose: the
				// detail names the auth methods, and adding a third would make any
				// list of them wrong. \s+ because terraform wraps diagnostics.
				expectError: regexp.MustCompile(`(?s)(?i)invalid\s+https\s+credentials`),
			},
			{
				name: "negative credentials_version",
				model: testfixture.With(valid(), func(m *model.ForwardingEndpointHTTPS) {
					m.CredentialsVersion = types.Int64Value(-1)
				}),
				expectError: regexp.MustCompile(`(?s)credentials_version`),
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				resource.ParallelTest(t, resource.TestCase{
					ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
					PreCheck:                 func() { testfixture.SetAccEnvDefaults() },
					CheckDestroy:             testfixture.CheckDestroyed(t),
					Steps: []resource.TestStep{
						{
							Config:      testfixture.RenderHTTPSEndpointResource(resourceName, tc.model),
							PlanOnly:    true,
							ExpectError: tc.expectError,
						},
					},
				})
			})
		}
	})

	// imported credentials are the case credentials_configured cannot speak to.
	// The server holds credentials Terraform never configured, so an unrelated
	// edit must not read the absent block as a removal. The config here never
	// declares credentials at any point, which is what import leaves behind.
	t.Run("imported credentials survive an unrelated edit", func(t *testing.T) {
		token := testfixture.TestToken(t)
		resourceName := fmt.Sprintf("test_acc_https_imported_%s", token)
		fullResourceName := fmt.Sprintf("%s.%s", testfixture.HTTPSEndpointResourceName, resourceName)
		slug := testfixture.Slugify("https-imp", token)
		credentialsStillStored := true

		baseModel := &model.ForwardingEndpointHTTPS{
			ForwardingEndpointCore: model.ForwardingEndpointCore{
				Slug:        types.StringValue(slug),
				DisplayName: types.StringValue("Test HTTPS Endpoint Imported"),
			},
			Endpoint: types.StringValue(testfixture.TestHTTPSEndpointURL),
		}

		resource.ParallelTest(t, resource.TestCase{
			ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
			PreCheck:                 func() { testfixture.SetAccEnvDefaults() },
			CheckDestroy:             testfixture.CheckDestroyed(t),
			Steps: []resource.TestStep{
				{
					// Created with basic auth outside Terraform, the way an
					// endpoint made in the console arrives.
					PreConfig: func() {
						client := testfixture.TestClient(t)
						createReq := &clusterv1beta1.CreateEndpointRequest{
							Ref: &typesv1beta1.ForwardingEndpointRef{Slug: slug},
							Spec: &typesv1beta1.ForwardingEndpointSpec{
								DisplayName: "Test HTTPS Endpoint Imported",
							},
						}
						createReq.Spec.SetHttps(&typesv1beta1.HTTPSConfig{Endpoint: testfixture.TestHTTPSEndpointURL})
						httpsCreds := &typesv1beta1.HTTPSCredentials{}
						httpsCreds.SetBasicAuth(&typesv1beta1.BasicAuthCredentials{
							Username: "imported-user",
							Password: "imported-password",
						})
						createReq.SetHttps(httpsCreds)

						_, err := client.CreateEndpoint(t.Context(), createReq)
						require.NoError(t, err, "failed to create the endpoint out of band")
					},
					Config:        testfixture.RenderHTTPSEndpointResource(resourceName, baseModel),
					ResourceName:  fullResourceName,
					ImportState:   true,
					ImportStateId: slug,
					// Persisted so the next step updates the imported resource
					// rather than creating one. No ImportStateVerify: that compares
					// against prior state, and nothing created this through
					// Terraform, which is the whole point of the case.
					ImportStatePersist: true,
				},
				createHTTPSEndpointTestStep(t, httpsEndpointTestStep{
					// Compression is the smallest edit that touches nothing about
					// authentication. Before the ownership marker this sent CLEAR
					// and silently stripped the endpoint's credentials.
					TestName:     "an unrelated edit leaves imported credentials alone",
					ResourceName: resourceName,
					Model: testfixture.With(baseModel, func(m *model.ForwardingEndpointHTTPS) {
						m.Compression = types.StringValue(typesv1beta1.HTTPSConfig_COMPRESSION_TYPE_GZIP.String())
					}),
					// No block in config, credentials still on the server. Before
					// the ownership marker this apply sent CLEAR.
					CredentialsConfigured: &credentialsStillStored,
					ExtraChecks: []statecheck.StateCheck{
						// Import never writes the block and Read preserves whatever
						// state held, so it stays null. This is what tells an apply
						// that these credentials were not Terraform's to remove.
						statecheck.ExpectKnownValue(fullResourceName,
							tfjsonpath.New("credentials"), knownvalue.Null()),
					},
					ConfigPlanChecks: resource.ConfigPlanChecks{
						PreApply: []plancheck.PlanCheck{
							plancheck.ExpectResourceAction(fullResourceName, plancheck.ResourceActionUpdate),
						},
					},
				}),
			},
		})
	})

	// The same divergence without import: Terraform creates the endpoint with
	// no credentials, something else adds them, and an unrelated edit must not
	// read the absent block as a removal.
	t.Run("credentials added out of band survive an unrelated edit", func(t *testing.T) {
		token := testfixture.TestToken(t)
		resourceName := fmt.Sprintf("test_acc_https_oob_%s", token)
		fullResourceName := fmt.Sprintf("%s.%s", testfixture.HTTPSEndpointResourceName, resourceName)
		credentialsStillStored := true

		baseModel := &model.ForwardingEndpointHTTPS{
			ForwardingEndpointCore: model.ForwardingEndpointCore{
				Slug:        types.StringValue(testfixture.Slugify("https-oob", token)),
				DisplayName: types.StringValue("Test HTTPS Endpoint Out Of Band"),
			},
			Endpoint: types.StringValue(testfixture.TestHTTPSEndpointURL),
		}

		resource.ParallelTest(t, resource.TestCase{
			ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
			PreCheck:                 func() { testfixture.SetAccEnvDefaults() },
			CheckDestroy:             testfixture.CheckDestroyed(t),
			Steps: []resource.TestStep{
				createHTTPSEndpointTestStep(t, httpsEndpointTestStep{
					TestName:     "create without credentials",
					ResourceName: resourceName,
					Model:        baseModel,
				}),
				createHTTPSEndpointTestStep(t, httpsEndpointTestStep{
					TestName:     "an unrelated edit leaves out-of-band credentials alone",
					ResourceName: resourceName,
					PreConfig: func() {
						client := testfixture.TestClient(t)
						updateReq := &clusterv1beta1.UpdateEndpointRequest{
							Ref: &typesv1beta1.ForwardingEndpointRef{Slug: baseModel.Slug.ValueString()},
							Spec: &typesv1beta1.ForwardingEndpointSpec{
								DisplayName: baseModel.DisplayName.ValueString(),
							},
						}
						updateReq.Spec.SetHttps(&typesv1beta1.HTTPSConfig{Endpoint: testfixture.TestHTTPSEndpointURL})
						creds := &typesv1beta1.HTTPSCredentials{}
						creds.SetBasicAuth(&typesv1beta1.BasicAuthCredentials{
							Username: "out-of-band-user",
							Password: "out-of-band-password",
						})
						updateReq.SetHttps(creds)
						updateReq.SetCredentialAction(clusterv1beta1.UpdateEndpointRequest_CREDENTIAL_ACTION_REPLACE)

						_, err := client.UpdateEndpoint(t.Context(), updateReq)
						require.NoError(t, err, "failed to add credentials out of band")
					},
					Model: testfixture.With(baseModel, func(m *model.ForwardingEndpointHTTPS) {
						m.Compression = types.StringValue(typesv1beta1.HTTPSConfig_COMPRESSION_TYPE_GZIP.String())
					}),
					CredentialsConfigured: &credentialsStillStored,
					ExtraChecks: []statecheck.StateCheck{
						statecheck.ExpectKnownValue(fullResourceName,
							tfjsonpath.New("credentials"), knownvalue.Null()),
					},
				}),
			},
		})
	})

	// disappears covers Read's NotFound path: delete the endpoint behind
	// Terraform's back, then plan. Before RemoveResource was added, refresh
	// dereferenced a nil endpoint and the provider panicked.
	t.Run("disappears", func(t *testing.T) {
		token := testfixture.TestToken(t)
		resourceName := fmt.Sprintf("test_acc_https_disappears_%s", token)
		fullResourceName := fmt.Sprintf("%s.%s", testfixture.HTTPSEndpointResourceName, resourceName)

		baseModel := &model.ForwardingEndpointHTTPS{
			ForwardingEndpointCore: model.ForwardingEndpointCore{
				Slug:        types.StringValue(testfixture.Slugify("https-gone", token)),
				DisplayName: types.StringValue("Test HTTPS Endpoint Disappears"),
			},
			Endpoint: types.StringValue(testfixture.TestHTTPSEndpointURL),
		}

		resource.ParallelTest(t, resource.TestCase{
			ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
			PreCheck:                 func() { testfixture.SetAccEnvDefaults() },
			CheckDestroy:             testfixture.CheckDestroyed(t),
			Steps: []resource.TestStep{
				createHTTPSEndpointTestStep(t, httpsEndpointTestStep{
					TestName:     "create the endpoint to be deleted out of band",
					ResourceName: resourceName,
					Model:        baseModel,
					ConfigPlanChecks: resource.ConfigPlanChecks{
						PreApply: []plancheck.PlanCheck{
							plancheck.ExpectResourceAction(fullResourceName, plancheck.ResourceActionCreate),
						},
					},
				}),
				createHTTPSEndpointTestStep(t, httpsEndpointTestStep{
					TestName:     "out-of-band delete plans a re-create, not a panic",
					ResourceName: resourceName,
					Model:        baseModel,
					PreConfig: func() {
						client := testfixture.TestClient(t)
						require.NoError(t, endpoint.DeleteEndpointAndWait(
							t.Context(), client,
							&typesv1beta1.ForwardingEndpointRef{Slug: baseModel.Slug.ValueString()},
						))
					},
					ConfigPlanChecks: resource.ConfigPlanChecks{
						PreApply: []plancheck.PlanCheck{
							plancheck.ExpectResourceAction(fullResourceName, plancheck.ResourceActionCreate),
						},
					},
				}),
			},
		})
	})

	// Renaming an existing endpoint is an in-place update.
	t.Run("display_name_rename", func(t *testing.T) {
		token := testfixture.TestToken(t)
		resourceName := fmt.Sprintf("test_acc_https_rename_%s", token)
		fullResourceName := fmt.Sprintf("%s.%s", testfixture.HTTPSEndpointResourceName, resourceName)

		baseModel := &model.ForwardingEndpointHTTPS{
			ForwardingEndpointCore: model.ForwardingEndpointCore{
				Slug:        types.StringValue(testfixture.Slugify("https-rename", token)),
				DisplayName: types.StringValue("Test HTTPS Endpoint"),
			},
			Endpoint: types.StringValue(testfixture.TestHTTPSEndpointURL),
		}

		const renamed = "Renamed HTTPS Endpoint"

		resource.ParallelTest(t, resource.TestCase{
			ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
			PreCheck:                 func() { testfixture.SetAccEnvDefaults() },
			CheckDestroy:             testfixture.CheckDestroyed(t),
			Steps: []resource.TestStep{
				createHTTPSEndpointTestStep(t, httpsEndpointTestStep{
					TestName:     "create the endpoint to rename",
					ResourceName: resourceName,
					Model:        baseModel,
					ConfigPlanChecks: resource.ConfigPlanChecks{
						PreApply: []plancheck.PlanCheck{
							plancheck.ExpectResourceAction(fullResourceName, plancheck.ResourceActionCreate),
						},
					},
				}),
				createHTTPSEndpointTestStep(t, httpsEndpointTestStep{
					// Only display_name changes; slug, address and credentials are
					// untouched, so a failure here can have no other cause.
					TestName:     "rename in place",
					ResourceName: resourceName,
					Model: testfixture.With(baseModel, func(m *model.ForwardingEndpointHTTPS) {
						m.DisplayName = types.StringValue(renamed)
					}),
					ConfigPlanChecks: resource.ConfigPlanChecks{
						PreApply: []plancheck.PlanCheck{
							plancheck.ExpectResourceAction(fullResourceName, plancheck.ResourceActionUpdate),
						},
					},
					ExtraChecks: []statecheck.StateCheck{
						statecheck.ExpectKnownValue(fullResourceName,
							tfjsonpath.New("display_name"), knownvalue.StringExact(renamed)),
					},
				}),
			},
		})
	})
}

type httpsEndpointTestStep struct {
	TestName         string
	ResourceName     string
	Model            *model.ForwardingEndpointHTTPS
	PreConfig        func()
	ConfigPlanChecks resource.ConfigPlanChecks
	ExtraChecks      []statecheck.StateCheck
	Options          []testfixture.TestStepOption
	// ExpectError asserts the apply is refused. State checks are skipped when
	// it is set, since nothing was applied to check.
	ExpectError *regexp.Regexp
	// CredentialsConfigured overrides the default, which infers it from the
	// config block. An imported endpoint has credentials the config never had.
	CredentialsConfigured *bool
}

func createHTTPSEndpointTestStep(t *testing.T, opts httpsEndpointTestStep) resource.TestStep {
	t.Helper()

	fullResourceName := fmt.Sprintf("%s.%s", testfixture.HTTPSEndpointResourceName, opts.ResourceName)

	stateChecks := []statecheck.StateCheck{
		statecheck.ExpectKnownValue(fullResourceName, tfjsonpath.New("slug"), knownvalue.StringExact(opts.Model.Slug.ValueString())),
		statecheck.ExpectKnownValue(fullResourceName, tfjsonpath.New("display_name"), knownvalue.StringExact(opts.Model.DisplayName.ValueString())),
		statecheck.ExpectKnownValue(fullResourceName, tfjsonpath.New("endpoint"), knownvalue.StringExact(opts.Model.Endpoint.ValueString())),

		statecheck.ExpectKnownValue(fullResourceName, tfjsonpath.New("created_at"), knownvalue.NotNull()),
		statecheck.ExpectKnownValue(fullResourceName, tfjsonpath.New("updated_at"), knownvalue.NotNull()),
		statecheck.ExpectKnownValue(fullResourceName, tfjsonpath.New("state"), knownvalue.StringExact(typesv1beta1.ForwardingEndpointState_FORWARDING_ENDPOINT_STATE_CONNECTED.String())),
	}

	// compression round-trips exactly: null stays null (never configured), a set
	// value reads back as itself. This is the assertion that would catch an
	// Optional+Computed regression.
	if opts.Model.Compression.IsNull() {
		stateChecks = append(stateChecks,
			statecheck.ExpectKnownValue(fullResourceName, tfjsonpath.New("compression"), knownvalue.Null()))
	} else {
		stateChecks = append(stateChecks,
			statecheck.ExpectKnownValue(fullResourceName, tfjsonpath.New("compression"), knownvalue.StringExact(opts.Model.Compression.ValueString())))
	}

	// Credentials are write-only: the server never returns them, so this
	// computed pair is the only observable record that any were set.
	credentialsConfigured := opts.Model.Credentials != nil
	if opts.CredentialsConfigured != nil {
		credentialsConfigured = *opts.CredentialsConfigured
	}
	stateChecks = append(stateChecks,
		statecheck.ExpectKnownValue(fullResourceName, tfjsonpath.New("credentials_configured"), knownvalue.Bool(credentialsConfigured)))
	if opts.Model.Credentials != nil {
		stateChecks = append(stateChecks,
			statecheck.ExpectKnownValue(fullResourceName, tfjsonpath.New("credentials_updated_at"), knownvalue.NotNull()))
	}

	if opts.Model.TLS != nil {
		stateChecks = append(stateChecks,
			statecheck.ExpectKnownValue(fullResourceName, tfjsonpath.New("tls"), knownvalue.NotNull()),
			statecheck.ExpectKnownValue(fullResourceName, tfjsonpath.New("tls").AtMapKey("certificate_authority_data"), knownvalue.StringExact(opts.Model.TLS.CertificateAuthorityData.ValueString())),
		)
	}

	stateChecks = append(stateChecks, opts.ExtraChecks...)

	testStep := resource.TestStep{
		PreConfig: func() {
			t.Logf("Beginning %s test: %s", testfixture.HTTPSEndpointResourceName, opts.TestName)
			if opts.PreConfig != nil {
				opts.PreConfig()
			}
		},
		Config:           testfixture.RenderHTTPSEndpointResource(opts.ResourceName, opts.Model),
		ConfigPlanChecks: opts.ConfigPlanChecks,
		ExpectError:      opts.ExpectError,
	}

	if opts.ExpectError == nil {
		testStep.ConfigStateChecks = stateChecks
	}

	for _, option := range opts.Options {
		option(&testStep)
	}

	return testStep
}

func authHeaders(t *testing.T, headers map[string]string) types.Map {
	t.Helper()

	m, diags := types.MapValueFrom(t.Context(), types.StringType, headers)
	require.False(t, diags.HasError(), "%v", diags)
	return m
}
