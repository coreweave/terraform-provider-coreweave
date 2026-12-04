package iam_test

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"buf.build/gen/go/coreweave/directory/connectrpc/go/v2/coreweave/directory/v1alpha/directoryv1alphaconnect"
	directoryv1alpha "buf.build/gen/go/coreweave/directory/protocolbuffers/go/coreweave/directory/v1alpha"
	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/coreweave/terraform-provider-coreweave/internal/provider"
	tfresource "github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"google.golang.org/protobuf/proto"
)

const (
	samlConfigResourceAddress = "coreweave_iam_saml_config.test"
	samlConfigName            = "organizations/a1b2c3/idpConfigs/saml"
	samlTestCertificate       = "-----BEGIN CERTIFICATE-----\nMIIBszCCAVmgAwIBAgIU\n-----END CERTIFICATE-----"
)

type samlConfigTestServer struct {
	directoryv1alphaconnect.UnimplementedDirectoryServiceHandler

	mu                    sync.Mutex
	config                *directoryv1alpha.IdpConfig
	applyCount            int
	deactivations         int
	getsSinceDeactivation int
	emptyApplyResponse    bool
	applySeq              int
	rotateServiceProvider bool
	// failGets fails that many of the next GetIdpConfig calls with a code the
	// client does not retry.
	failGets int
	// normalize mutates a stored configuration the way the real service might.
	normalize func(*directoryv1alpha.IdpConfig)
	// applyHook and getHook short-circuit the default behavior when they
	// return handled=true. They run with mu held.
	applyHook func(s *samlConfigTestServer, input *directoryv1alpha.IdpConfig) (response *directoryv1alpha.IdpConfig, handled bool)
	getHook   func(s *samlConfigTestServer) (response *directoryv1alpha.IdpConfig, handled bool)
	// beforeGet runs without mu held, so it can block one request until
	// another arrives.
	beforeGet func()
}

func (s *samlConfigTestServer) ApplyIdpConfig(_ context.Context, request *directoryv1alpha.ApplyIdpConfigRequest) (*directoryv1alpha.IdpConfig, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	input := request.GetIdpConfig()
	if input == nil || input.GetName() != samlConfigName {
		return nil, connect.Errorf(connect.CodeInvalidArgument, "invalid SAML configuration name")
	}
	s.applyCount++
	if !input.GetActive() {
		s.deactivations++
		s.getsSinceDeactivation = 0
	}
	if s.applyHook != nil {
		if response, handled := s.applyHook(s, input); handled {
			return response, nil
		}
	}
	config, err := s.store(input)
	if err != nil {
		return nil, err
	}
	if s.emptyApplyResponse {
		s.emptyApplyResponse = false
		return nil, nil
	}
	return proto.Clone(config).(*directoryv1alpha.IdpConfig), nil
}

func (s *samlConfigTestServer) store(input *directoryv1alpha.IdpConfig) (*directoryv1alpha.IdpConfig, error) {
	config := proto.Clone(input).(*directoryv1alpha.IdpConfig)
	config.OrgId = "a1b2c3"
	config.DisplayName = "SAML SSO"
	details := config.GetWorkforceSaml()
	if details == nil {
		return nil, connect.Errorf(connect.CodeInvalidArgument, "SAML settings are required")
	}
	if details.GetMetadataUrl() != "" {
		details.Provider = "metadata"
	} else {
		details.Provider = "manual"
	}
	s.applySeq++
	details.AcsUrl = "https://api.coreweave.test/saml/acs"
	details.SpEntityId = "https://api.coreweave.test/saml/metadata"
	if s.rotateServiceProvider {
		details.AcsUrl += fmt.Sprintf("/%d", s.applySeq)
		details.SpEntityId += fmt.Sprintf("/%d", s.applySeq)
	}
	if s.normalize != nil {
		s.normalize(config)
	}
	s.config = config
	return config, nil
}

func (s *samlConfigTestServer) GetIdpConfig(_ context.Context, request *directoryv1alpha.GetIdpConfigRequest) (*directoryv1alpha.IdpConfig, error) {
	s.mu.Lock()
	beforeGet := s.beforeGet
	s.mu.Unlock()
	if beforeGet != nil {
		beforeGet()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.getsSinceDeactivation++
	if s.failGets > 0 {
		s.failGets--
		return nil, connect.Errorf(connect.CodeAborted, "transient read failure")
	}
	if s.getHook != nil {
		if response, handled := s.getHook(s); handled {
			return response, nil
		}
	}
	if s.config == nil || request.GetName() != s.config.GetName() {
		return nil, connect.Errorf(connect.CodeNotFound, "SAML configuration not found")
	}
	return proto.Clone(s.config).(*directoryv1alpha.IdpConfig), nil
}

func (s *samlConfigTestServer) update(f func(s *samlConfigTestServer)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f(s)
}

func (s *samlConfigTestServer) snapshot() *directoryv1alpha.IdpConfig {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.config == nil {
		return nil
	}
	return proto.Clone(s.config).(*directoryv1alpha.IdpConfig)
}

func (s *samlConfigTestServer) checkDeactivated(*terraform.State) error {
	if config := s.snapshot(); config != nil && config.GetActive() {
		return fmt.Errorf("expected SAML configuration to be inactive after destroy")
	}
	return nil
}

func (s *samlConfigTestServer) checkActive(*terraform.State) error {
	if config := s.snapshot(); config == nil || !config.GetActive() {
		return fmt.Errorf("expected SAML configuration to remain active, got %v", config)
	}
	return nil
}

func (s *samlConfigTestServer) removeConfig() {
	s.update(func(s *samlConfigTestServer) { s.config = nil })
}

func (s *samlConfigTestServer) returnEmptyApplyResponse() {
	s.update(func(s *samlConfigTestServer) { s.emptyApplyResponse = true })
}

func (s *samlConfigTestServer) clearHooks() {
	s.update(func(s *samlConfigTestServer) {
		s.applyHook = nil
		s.getHook = nil
	})
}

func (s *samlConfigTestServer) checkApplyCount(want int) tfresource.TestCheckFunc {
	return func(*terraform.State) error {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.applyCount != want {
			return fmt.Errorf("expected %d ApplyIdpConfig calls, got %d", want, s.applyCount)
		}
		return nil
	}
}

func startSAMLConfigTestServer(t *testing.T) (*samlConfigTestServer, *httptest.Server) {
	t.Helper()
	service := &samlConfigTestServer{}
	rpcServer := connect.NewServer()
	directoryv1alphaconnect.RegisterDirectoryServiceHandler(rpcServer, service)
	mux := http.NewServeMux()
	connecthttp.Mount(mux, rpcServer, connecthttp.WithReadMaxBytes(0))
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	t.Setenv(provider.CoreweaveApiEndpointEnvVar, server.URL)
	t.Setenv(provider.CoreweaveApiTokenEnvVar, "test-token")
	return service, server
}

func samlConfig(endpoint, body string) string {
	return fmt.Sprintf(`
provider "coreweave" {
  endpoint = %q
  token    = "test-token"
}

resource "coreweave_iam_saml_config" "test" {
  organization_id = "a1b2c3"
%s
}
`, endpoint, body)
}

func samlProviderOnlyConfig(endpoint string) string {
	return fmt.Sprintf(`
provider "coreweave" {
  endpoint = %q
  token    = "test-token"
}
`, endpoint)
}

func samlMetadataConfig(endpoint string) string {
	return samlConfig(endpoint, `
  active       = true
  metadata_url = "https://idp.example.com/metadata"

  want_assertion_signed   = true
  saml_group_sync_enabled = true
`)
}

func samlManualConfig(endpoint string) string {
	return samlConfig(endpoint, `
  active                   = false
  idp_entity_id            = "https://idp.example.com/entity"
  sso_url                  = "https://idp.example.com/sso"
  idp_security_certificate = "test-certificate"
`)
}

func samlActiveManualConfig(endpoint, certificate string) string {
	return samlConfig(endpoint, fmt.Sprintf(`
  active                   = true
  idp_entity_id            = "https://idp.example.com/entity"
  sso_url                  = "https://idp.example.com/sso"
  idp_security_certificate = %q
`, certificate))
}

// samlSingleLineCertificate returns a PEM certificate whose base64 body is on
// one line, as copied from an IdP metadata X509Certificate element.
func samlSingleLineCertificate() string {
	body := make([]byte, 120)
	for i := range body {
		body[i] = byte(i*7 + 3)
	}
	lines := strings.Split(strings.TrimSpace(string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: body}))), "\n")
	return lines[0] + "\n" + strings.Join(lines[1:len(lines)-1], "") + "\n" + lines[len(lines)-1] + "\n"
}

// changeOnSecondGet changes the remote configuration after the refresh that
// precedes an apply, so the change is visible only to the apply itself.
func (s *samlConfigTestServer) changeOnSecondGet(change func(*directoryv1alpha.IdpConfig)) {
	s.update(func(s *samlConfigTestServer) {
		gets := 0
		s.getHook = func(s *samlConfigTestServer) (*directoryv1alpha.IdpConfig, bool) {
			if gets++; gets == 2 {
				change(s.config)
				s.getHook = nil
			}
			return nil, false
		}
	})
}

func existingActiveSAMLConfig() *directoryv1alpha.IdpConfig {
	return &directoryv1alpha.IdpConfig{
		Name: samlConfigName, OrgId: "a1b2c3", DisplayName: "Production SSO", Active: true,
		WorkforceSaml: &directoryv1alpha.WorkforceSamlDetails{
			Provider: "manual", IdpEntityId: "https://prod-idp.example.com/entity", SsoUrl: "https://prod-idp.example.com/sso",
			IdpSecurityCertificate: "prod-certificate", AcsUrl: "https://api.coreweave.test/saml/acs", SpEntityId: "https://api.coreweave.test/saml/metadata",
		},
	}
}

var samlEmptyPlan = tfresource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}}

func TestSAMLConfigResourceLifecycle(t *testing.T) {
	service, server := startSAMLConfigTestServer(t)
	metadata := samlMetadataConfig(server.URL)
	manual := samlManualConfig(server.URL)

	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
		CheckDestroy:             service.checkDeactivated,
		Steps: []tfresource.TestStep{
			{
				Config: metadata,
				Check: tfresource.ComposeAggregateTestCheckFunc(
					tfresource.TestCheckResourceAttr(samlConfigResourceAddress, "name", samlConfigName),
					tfresource.TestCheckResourceAttr(samlConfigResourceAddress, "active", "true"),
					tfresource.TestCheckResourceAttr(samlConfigResourceAddress, "idp_type", "metadata"),
					tfresource.TestCheckResourceAttr(samlConfigResourceAddress, "metadata_url", "https://idp.example.com/metadata"),
					tfresource.TestCheckResourceAttr(samlConfigResourceAddress, "acs_url", "https://api.coreweave.test/saml/acs"),
					service.checkApplyCount(1),
				),
			},
			{
				ResourceName:                         samlConfigResourceAddress,
				ImportState:                          true,
				ImportStateVerify:                    true,
				ImportStateVerifyIdentifierAttribute: "name",
				ImportStateId:                        samlConfigName,
			},
			{
				Config: manual,
				ConfigPlanChecks: tfresource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(samlConfigResourceAddress, plancheck.ResourceActionUpdate),
				}},
				Check: tfresource.ComposeAggregateTestCheckFunc(
					tfresource.TestCheckResourceAttr(samlConfigResourceAddress, "active", "false"),
					tfresource.TestCheckResourceAttr(samlConfigResourceAddress, "idp_type", "manual"),
					tfresource.TestCheckNoResourceAttr(samlConfigResourceAddress, "metadata_url"),
					tfresource.TestCheckResourceAttr(samlConfigResourceAddress, "idp_entity_id", "https://idp.example.com/entity"),
					service.checkApplyCount(2),
				),
			},
			{Config: manual, ConfigPlanChecks: samlEmptyPlan},
			{Config: samlProviderOnlyConfig(server.URL), Check: service.checkDeactivated},
			{
				Config: metadata,
				Check:  tfresource.TestCheckResourceAttr(samlConfigResourceAddress, "active", "true"),
			},
			{Config: metadata, ConfigPlanChecks: samlEmptyPlan},
		},
	})
}

func TestSAMLConfigResourceRefusesToOverwriteActiveConfig(t *testing.T) {
	service, server := startSAMLConfigTestServer(t)
	existing := existingActiveSAMLConfig()
	service.config = proto.Clone(existing).(*directoryv1alpha.IdpConfig)

	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
		Steps: []tfresource.TestStep{{
			Config:      samlMetadataConfig(server.URL),
			ExpectError: regexp.MustCompile(`(?s)SAML Configuration Already Exists.*terraform import\s+<resource-address>\s+organizations/a1b2c3/idpConfigs/saml`),
		}},
	})

	if remote := service.snapshot(); !proto.Equal(remote, existing) {
		t.Fatalf("existing SAML configuration was modified: %v", remote)
	}
	if err := service.checkApplyCount(0)(nil); err != nil {
		t.Fatal(err)
	}
}

func TestSAMLConfigResourceOverwritesInactiveConfig(t *testing.T) {
	service, server := startSAMLConfigTestServer(t)
	existing := existingActiveSAMLConfig()
	existing.Active = false
	service.config = existing

	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
		CheckDestroy:             service.checkDeactivated,
		Steps: []tfresource.TestStep{{
			Config: samlMetadataConfig(server.URL),
			Check: tfresource.ComposeAggregateTestCheckFunc(
				tfresource.TestCheckResourceAttr(samlConfigResourceAddress, "active", "true"),
				tfresource.TestCheckResourceAttr(samlConfigResourceAddress, "metadata_url", "https://idp.example.com/metadata"),
				service.checkActive,
				service.checkApplyCount(1),
			),
		}},
	})
}

func TestSAMLConfigResourceImportsExistingConfig(t *testing.T) {
	service, server := startSAMLConfigTestServer(t)
	service.config = existingActiveSAMLConfig()
	config := samlActiveManualConfig(server.URL, "prod-certificate")
	config = strings.ReplaceAll(config, "https://idp.example.com", "https://prod-idp.example.com") + `
import {
  to = coreweave_iam_saml_config.test
  id = "organizations/a1b2c3/idpConfigs/saml"
}
`

	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
		CheckDestroy:             service.checkDeactivated,
		Steps: []tfresource.TestStep{{
			Config: config,
			Check: tfresource.ComposeAggregateTestCheckFunc(
				tfresource.TestCheckResourceAttr(samlConfigResourceAddress, "display_name", "Production SSO"),
				service.checkApplyCount(0),
			),
		}},
	})
}

func TestSAMLConfigResourceRejectsCreateBeforeDestroyReplacement(t *testing.T) {
	service, server := startSAMLConfigTestServer(t)
	config := samlConfig(server.URL, `
  active       = true
  metadata_url = "https://idp.example.com/metadata"

  lifecycle {
    create_before_destroy = true
  }
`)

	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
		CheckDestroy:             service.checkDeactivated,
		Steps: []tfresource.TestStep{
			{Config: config},
			{
				Taint:       []string{samlConfigResourceAddress},
				Config:      config,
				ExpectError: regexp.MustCompile(`SAML Configuration Already Exists`),
			},
			{
				Taint:    []string{samlConfigResourceAddress},
				Config:   config,
				PlanOnly: true,
				// The rejected replacement must not have deactivated SAML.
				PreConfig: func() {
					if err := service.checkActive(nil); err != nil {
						t.Fatal(err)
					}
					if err := service.checkApplyCount(1)(nil); err != nil {
						t.Fatal(err)
					}
				},
				ExpectNonEmptyPlan: true,
			},
		},
	})
}

func TestSAMLConfigResourceRecoversEmptyApplyResponse(t *testing.T) {
	service, server := startSAMLConfigTestServer(t)
	service.returnEmptyApplyResponse()

	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
		CheckDestroy:             service.checkDeactivated,
		Steps: []tfresource.TestStep{{
			Config: samlMetadataConfig(server.URL),
			Check: tfresource.ComposeAggregateTestCheckFunc(
				tfresource.TestCheckResourceAttr(samlConfigResourceAddress, "active", "true"),
				tfresource.TestCheckResourceAttr(samlConfigResourceAddress, "idp_type", "metadata"),
				service.checkApplyCount(1),
			),
		}},
	})
}

func TestSAMLConfigResourceRecoversIncompleteApplyResponse(t *testing.T) {
	service, server := startSAMLConfigTestServer(t)
	service.applyHook = func(s *samlConfigTestServer, input *directoryv1alpha.IdpConfig) (*directoryv1alpha.IdpConfig, bool) {
		s.applyHook = nil
		if _, err := s.store(input); err != nil {
			panic(err)
		}
		return &directoryv1alpha.IdpConfig{Name: samlConfigName, Active: true, WorkforceSaml: &directoryv1alpha.WorkforceSamlDetails{}}, true
	}

	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
		CheckDestroy:             service.checkDeactivated,
		Steps: []tfresource.TestStep{{
			Config: samlMetadataConfig(server.URL),
			Check: tfresource.ComposeAggregateTestCheckFunc(
				tfresource.TestCheckResourceAttr(samlConfigResourceAddress, "metadata_url", "https://idp.example.com/metadata"),
				tfresource.TestCheckResourceAttr(samlConfigResourceAddress, "acs_url", "https://api.coreweave.test/saml/acs"),
			),
		}},
	})
}

func TestSAMLConfigResourceKeepsStateWhenCreateRecoveryFails(t *testing.T) {
	service, server := startSAMLConfigTestServer(t)
	service.applyHook = func(s *samlConfigTestServer, input *directoryv1alpha.IdpConfig) (*directoryv1alpha.IdpConfig, bool) {
		if _, err := s.store(input); err != nil {
			panic(err)
		}
		s.applyHook = nil
		s.getHook = func(*samlConfigTestServer) (*directoryv1alpha.IdpConfig, bool) {
			return nil, true
		}
		return nil, true
	}
	config := samlMetadataConfig(server.URL)

	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
		CheckDestroy:             service.checkDeactivated,
		Steps: []tfresource.TestStep{
			{
				Config:      config,
				ExpectError: regexp.MustCompile(`(?s)Unable to Recover SAML Configuration After Creation.*tainted.*deactivate\s+SAML.*terraform\s+untaint.*terraform\s+apply\s+-refresh-only`),
			},
			{
				PreConfig: service.clearHooks,
				Config:    config,
				ConfigPlanChecks: tfresource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(samlConfigResourceAddress, plancheck.ResourceActionDestroyBeforeCreate),
				}},
				Check: tfresource.ComposeAggregateTestCheckFunc(
					tfresource.TestCheckResourceAttr(samlConfigResourceAddress, "acs_url", "https://api.coreweave.test/saml/acs"),
					service.checkActive,
					service.checkApplyCount(3),
				),
			},
			{Config: samlProviderOnlyConfig(server.URL), Check: service.checkDeactivated},
		},
	})
}

func TestSAMLConfigResourceConfirmsIncompleteDeactivateResponse(t *testing.T) {
	tests := map[string]*directoryv1alpha.IdpConfig{
		"empty response":            nil,
		"name-only response":        {Name: samlConfigName},
		"response without settings": {Name: samlConfigName, WorkforceSaml: &directoryv1alpha.WorkforceSamlDetails{}},
	}
	for name, response := range tests {
		t.Run(name, func(t *testing.T) {
			service, server := startSAMLConfigTestServer(t)
			service.applyHook = func(s *samlConfigTestServer, input *directoryv1alpha.IdpConfig) (*directoryv1alpha.IdpConfig, bool) {
				if input.GetActive() {
					return nil, false
				}
				if _, err := s.store(input); err != nil {
					panic(err)
				}
				return response, true
			}

			tfresource.UnitTest(t, tfresource.TestCase{
				ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
				CheckDestroy: func(*terraform.State) error {
					service.mu.Lock()
					defer service.mu.Unlock()
					if service.deactivations != 1 || service.getsSinceDeactivation == 0 {
						return fmt.Errorf("expected one deactivation confirmed by a read, got %d deactivations and %d reads after it", service.deactivations, service.getsSinceDeactivation)
					}
					if service.config.GetActive() {
						return fmt.Errorf("expected SAML configuration to be inactive after destroy")
					}
					return nil
				},
				Steps: []tfresource.TestStep{{
					Config: samlMetadataConfig(server.URL),
					Check:  tfresource.TestCheckResourceAttr(samlConfigResourceAddress, "active", "true"),
				}},
			})
		})
	}
}

func TestSAMLConfigResourceDestroyKeepsStateWhenDeactivationIsNotConfirmed(t *testing.T) {
	tests := map[string]struct {
		applyHook func(s *samlConfigTestServer, input *directoryv1alpha.IdpConfig) (*directoryv1alpha.IdpConfig, bool)
		getHook   func(s *samlConfigTestServer) (*directoryv1alpha.IdpConfig, bool)
	}{
		"empty response while still active": {
			applyHook: func(s *samlConfigTestServer, input *directoryv1alpha.IdpConfig) (*directoryv1alpha.IdpConfig, bool) {
				return nil, !input.GetActive()
			},
		},
		"zero-value response while still active": {
			applyHook: func(s *samlConfigTestServer, input *directoryv1alpha.IdpConfig) (*directoryv1alpha.IdpConfig, bool) {
				return &directoryv1alpha.IdpConfig{}, !input.GetActive()
			},
		},
		"name-only response while still active": {
			applyHook: func(s *samlConfigTestServer, input *directoryv1alpha.IdpConfig) (*directoryv1alpha.IdpConfig, bool) {
				return &directoryv1alpha.IdpConfig{Name: samlConfigName}, !input.GetActive()
			},
		},
		"response without settings while still active": {
			applyHook: func(s *samlConfigTestServer, input *directoryv1alpha.IdpConfig) (*directoryv1alpha.IdpConfig, bool) {
				return &directoryv1alpha.IdpConfig{Name: samlConfigName, WorkforceSaml: &directoryv1alpha.WorkforceSamlDetails{}}, !input.GetActive()
			},
		},
		"inactive response for another organization": {
			applyHook: func(s *samlConfigTestServer, input *directoryv1alpha.IdpConfig) (*directoryv1alpha.IdpConfig, bool) {
				return &directoryv1alpha.IdpConfig{Name: "organizations/z9y8x7/idpConfigs/saml"}, !input.GetActive()
			},
		},
		"active response and empty confirming read": {
			applyHook: func(s *samlConfigTestServer, input *directoryv1alpha.IdpConfig) (*directoryv1alpha.IdpConfig, bool) {
				if input.GetActive() {
					return nil, false
				}
				s.getHook = func(*samlConfigTestServer) (*directoryv1alpha.IdpConfig, bool) { return nil, true }
				return proto.Clone(s.config).(*directoryv1alpha.IdpConfig), true
			},
		},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			service, server := startSAMLConfigTestServer(t)
			config := samlMetadataConfig(server.URL)

			tfresource.UnitTest(t, tfresource.TestCase{
				ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
				CheckDestroy:             service.checkDeactivated,
				Steps: []tfresource.TestStep{
					{Config: config},
					{
						PreConfig:   func() { service.update(func(s *samlConfigTestServer) { s.applyHook = test.applyHook }) },
						Config:      config,
						Destroy:     true,
						ExpectError: regexp.MustCompile(`Unable to Deactivate SAML Configuration`),
					},
					{
						PreConfig:        service.clearHooks,
						Config:           config,
						ConfigPlanChecks: samlEmptyPlan,
						Check:            service.checkActive,
					},
				},
			})
		})
	}
}

func TestSAMLConfigResourceDestroyTargetsStateName(t *testing.T) {
	service, server := startSAMLConfigTestServer(t)
	config := samlMetadataConfig(server.URL)
	otherOrganization := func(*samlConfigTestServer) (*directoryv1alpha.IdpConfig, bool) {
		return &directoryv1alpha.IdpConfig{
			Name: "organizations/z9y8x7/idpConfigs/saml", OrgId: "z9y8x7", Active: true,
			WorkforceSaml: &directoryv1alpha.WorkforceSamlDetails{MetadataUrl: "https://other.example.com/metadata"},
		}, true
	}
	mismatch := regexp.MustCompile(`does not match\s+requested name`)

	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
		CheckDestroy:             service.checkDeactivated,
		Steps: []tfresource.TestStep{
			{Config: config},
			{
				PreConfig:   func() { service.update(func(s *samlConfigTestServer) { s.getHook = otherOrganization }) },
				Config:      config,
				PlanOnly:    true,
				ExpectError: mismatch,
			},
			{
				PreConfig:   func() { service.update(func(s *samlConfigTestServer) { s.getHook = otherOrganization }) },
				Config:      config,
				Destroy:     true,
				ExpectError: mismatch,
			},
			{
				PreConfig: service.clearHooks,
				Config:    config,
				Check: tfresource.ComposeAggregateTestCheckFunc(
					service.checkActive,
					service.checkApplyCount(1),
				),
			},
		},
	})
}

func TestSAMLConfigResourceNotFoundRemovesState(t *testing.T) {
	service, server := startSAMLConfigTestServer(t)
	config := samlMetadataConfig(server.URL)

	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
		CheckDestroy:             service.checkDeactivated,
		Steps: []tfresource.TestStep{
			{Config: config},
			{
				Config:             config,
				PreConfig:          service.removeConfig,
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
		},
	})
}

func TestSAMLConfigResourceRemoteWithoutSettings(t *testing.T) {
	service, server := startSAMLConfigTestServer(t)
	config := samlMetadataConfig(server.URL)
	clearSettings := func(active bool) func() {
		return func() {
			service.update(func(s *samlConfigTestServer) {
				s.config = &directoryv1alpha.IdpConfig{Name: samlConfigName, OrgId: "a1b2c3", Active: active}
			})
		}
	}

	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
		CheckDestroy:             service.checkDeactivated,
		Steps: []tfresource.TestStep{
			{Config: config},
			{
				PreConfig:          clearSettings(false),
				Config:             config,
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
			{
				ResourceName:  samlConfigResourceAddress,
				ImportState:   true,
				ImportStateId: samlConfigName,
				ImportStateCheck: func(states []*terraform.InstanceState) error {
					if len(states) != 1 || states[0].Attributes["metadata_url"] != "" || states[0].Attributes["active"] != "false" {
						return fmt.Errorf("expected an imported configuration without settings, got %v", states)
					}
					return nil
				},
			},
			{
				Config: config,
				Check: tfresource.ComposeAggregateTestCheckFunc(
					tfresource.TestCheckResourceAttr(samlConfigResourceAddress, "metadata_url", "https://idp.example.com/metadata"),
					service.checkActive,
				),
			},
			{Config: config, ConfigPlanChecks: samlEmptyPlan},
			{
				PreConfig: clearSettings(false),
				Config:    config,
				Destroy:   true,
				Check:     service.checkApplyCount(2),
			},
		},
	})
}

func TestSAMLConfigResourceDestroyReportsActiveConfigWithoutSettings(t *testing.T) {
	service, server := startSAMLConfigTestServer(t)
	config := samlMetadataConfig(server.URL)

	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
		CheckDestroy: func(*terraform.State) error {
			remote := service.snapshot()
			if remote.GetActive() || remote.GetWorkforceSaml().GetMetadataUrl() != "https://idp.example.com/metadata" {
				return fmt.Errorf("expected destroy to deactivate the restored settings, got %v", remote)
			}
			return nil
		},
		Steps: []tfresource.TestStep{
			{Config: config},
			{
				PreConfig: func() {
					service.update(func(s *samlConfigTestServer) {
						s.config = &directoryv1alpha.IdpConfig{Name: samlConfigName, OrgId: "a1b2c3", Active: true}
					})
				},
				Config:      config,
				Destroy:     true,
				ExpectError: regexp.MustCompile(`(?s)Unable to Deactivate SAML Configuration.*terraform\s+apply`),
			},
			{
				Config: config,
				Check: tfresource.ComposeAggregateTestCheckFunc(
					tfresource.TestCheckResourceAttr(samlConfigResourceAddress, "metadata_url", "https://idp.example.com/metadata"),
					service.checkApplyCount(2),
				),
			},
		},
	})
}

func TestSAMLConfigResourceDestroyPreservesRemoteSettings(t *testing.T) {
	service, server := startSAMLConfigTestServer(t)
	config := samlMetadataConfig(server.URL)

	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
		CheckDestroy: func(*terraform.State) error {
			remote := service.snapshot()
			if remote.GetActive() || remote.GetWorkforceSaml().GetMetadataUrl() != "https://rotated.example.com/metadata" || remote.GetWorkforceSaml().GetIdpEntityId() != "" {
				return fmt.Errorf("expected destroy to deactivate without rewriting remote settings, got %v", remote)
			}
			return nil
		},
		Steps: []tfresource.TestStep{
			{Config: config},
			{
				PreConfig: func() {
					service.update(func(s *samlConfigTestServer) {
						s.config.GetWorkforceSaml().MetadataUrl = "https://rotated.example.com/metadata"
						s.config.GetWorkforceSaml().IdpEntityId = "https://derived.example.com/entity"
					})
				},
				Config:  config,
				Destroy: true,
			},
		},
	})
}

func TestSAMLConfigResourceAcceptsServerDerivedURLChanges(t *testing.T) {
	service, server := startSAMLConfigTestServer(t)
	service.rotateServiceProvider = true

	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
		CheckDestroy:             service.checkDeactivated,
		Steps: []tfresource.TestStep{
			{
				Config: samlMetadataConfig(server.URL),
				Check:  tfresource.TestCheckResourceAttr(samlConfigResourceAddress, "acs_url", "https://api.coreweave.test/saml/acs/1"),
			},
			{
				Config: samlManualConfig(server.URL),
				Check: tfresource.ComposeAggregateTestCheckFunc(
					tfresource.TestCheckResourceAttr(samlConfigResourceAddress, "acs_url", "https://api.coreweave.test/saml/acs/2"),
					tfresource.TestCheckResourceAttr(samlConfigResourceAddress, "sp_entity_id", "https://api.coreweave.test/saml/metadata/2"),
				),
			},
		},
	})
}

func TestSAMLConfigResourceToleratesServerNormalization(t *testing.T) {
	trimCertificate := func(config *directoryv1alpha.IdpConfig) {
		details := config.GetWorkforceSaml()
		details.IdpSecurityCertificate = strings.TrimSpace(details.GetIdpSecurityCertificate())
	}
	reencodeCertificate := func(config *directoryv1alpha.IdpConfig) {
		details := config.GetWorkforceSaml()
		if block, _ := pem.Decode([]byte(details.GetIdpSecurityCertificate())); block != nil {
			details.IdpSecurityCertificate = string(pem.EncodeToMemory(block))
		}
	}
	trimURLs := func(config *directoryv1alpha.IdpConfig) {
		details := config.GetWorkforceSaml()
		details.MetadataUrl = strings.TrimSpace(details.GetMetadataUrl())
		details.SsoUrl = strings.TrimSpace(details.GetSsoUrl())
	}
	heredocCertificate := func(endpoint string) string {
		return samlConfig(endpoint, `
  active                   = true
  idp_entity_id            = "https://idp.example.com/entity"
  sso_url                  = "https://idp.example.com/sso "
  idp_security_certificate = <<-EOT
    -----BEGIN CERTIFICATE-----
    MIIBszCCAVmgAwIBAgIU
    -----END CERTIFICATE-----
  EOT
`)
	}
	tests := map[string]struct {
		normalize func(*directoryv1alpha.IdpConfig)
		config    func(endpoint string) string
		attribute string
		want      string
	}{
		"certificate trailing newline": {
			normalize: trimCertificate,
			config:    func(endpoint string) string { return samlActiveManualConfig(endpoint, samlTestCertificate+"\n") },
			attribute: "idp_security_certificate",
			want:      samlTestCertificate + "\n",
		},
		"certificate heredoc and SSO URL whitespace": {
			normalize: func(config *directoryv1alpha.IdpConfig) { trimCertificate(config); trimURLs(config) },
			config:    heredocCertificate,
			attribute: "sso_url",
			want:      "https://idp.example.com/sso ",
		},
		"metadata URL whitespace": {
			normalize: trimURLs,
			config: func(endpoint string) string {
				return samlConfig(endpoint, `
  active       = true
  metadata_url = " https://idp.example.com/metadata"
`)
			},
			attribute: "metadata_url",
			want:      " https://idp.example.com/metadata",
		},
		"single-line certificate rewrapped": {
			normalize: reencodeCertificate,
			config:    func(endpoint string) string { return samlActiveManualConfig(endpoint, samlSingleLineCertificate()) },
			attribute: "idp_security_certificate",
			want:      samlSingleLineCertificate(),
		},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			service, server := startSAMLConfigTestServer(t)
			service.normalize = test.normalize
			config := test.config(server.URL)

			tfresource.UnitTest(t, tfresource.TestCase{
				ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
				CheckDestroy:             service.checkDeactivated,
				Steps: []tfresource.TestStep{
					{
						Config: config,
						Check: tfresource.ComposeAggregateTestCheckFunc(
							tfresource.TestCheckResourceAttr(samlConfigResourceAddress, test.attribute, test.want),
							service.checkApplyCount(1),
						),
					},
					{Config: config, ConfigPlanChecks: samlEmptyPlan},
					{RefreshState: true},
					{Config: config, ConfigPlanChecks: samlEmptyPlan, Check: service.checkApplyCount(1)},
				},
			})
		})
	}
}

func TestSAMLConfigResourceRefreshKeepsEquivalentRemoteValues(t *testing.T) {
	service, server := startSAMLConfigTestServer(t)
	config := samlActiveManualConfig(server.URL, samlTestCertificate)

	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
		CheckDestroy:             service.checkDeactivated,
		Steps: []tfresource.TestStep{
			{Config: config},
			{
				PreConfig: func() {
					service.update(func(s *samlConfigTestServer) {
						details := s.config.GetWorkforceSaml()
						details.IdpSecurityCertificate = strings.ReplaceAll(samlTestCertificate, "\n", "\r\n") + "\r\n"
						details.SsoUrl += "\n"
					})
				},
				Config:           config,
				ConfigPlanChecks: samlEmptyPlan,
				Check:            tfresource.TestCheckResourceAttr(samlConfigResourceAddress, "idp_security_certificate", samlTestCertificate),
			},
			{
				PreConfig: func() {
					service.update(func(s *samlConfigTestServer) {
						s.config.GetWorkforceSaml().IdpSecurityCertificate = "rotated-certificate"
					})
				},
				Config:             config,
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
			{Config: config, Check: service.checkApplyCount(2)},
		},
	})
}

func TestSAMLConfigResourceDetectsDamagedCertificateBlockDrift(t *testing.T) {
	managed := samlSingleLineCertificate()
	damaged := "-----BEGIN CERTIFICATE-----\nMIIBszCCAVmgAwIBAgIU\n" + managed
	service, server := startSAMLConfigTestServer(t)
	config := samlActiveManualConfig(server.URL, managed)

	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
		CheckDestroy:             service.checkDeactivated,
		Steps: []tfresource.TestStep{
			{Config: config},
			{
				PreConfig: func() {
					service.update(func(s *samlConfigTestServer) { s.config.GetWorkforceSaml().IdpSecurityCertificate = damaged })
				},
				Config:             config,
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
			{Config: config, Check: service.checkApplyCount(2)},
		},
	})
}

func TestSAMLConfigResourceRejectsInvalidProvisioning(t *testing.T) {
	service, server := startSAMLConfigTestServer(t)
	blank := `must\s+not\s+be\s+empty\s+or\s+contain\s+only\s+whitespace`
	manual := func(entityID, ssoURL, certificate string) string {
		return fmt.Sprintf("idp_entity_id = \"%s\"\n  sso_url = \"%s\"\n  idp_security_certificate = \"%s\"", entityID, ssoURL, certificate)
	}
	tests := map[string]struct {
		body string
		err  string
	}{
		"both metadata and manual": {
			body: `metadata_url = "https://idp.example.com/metadata"
  idp_entity_id = "https://idp.example.com/entity"
  sso_url = "https://idp.example.com/sso"
  idp_security_certificate = "certificate"`,
			err: "Exactly one",
		},
		"incomplete manual": {
			body: `idp_entity_id = "https://idp.example.com/entity"`,
			err:  "must be configured together",
		},
		"whitespace-only certificate": {
			body: `idp_entity_id = "https://idp.example.com/entity"
  sso_url = "https://idp.example.com/sso"
  idp_security_certificate = "\n"`,
			err: `must\s+not\s+be\s+empty\s+or\s+contain\s+only\s+whitespace`,
		},
		"whitespace-only metadata URL": {
			body: `metadata_url = "  "`,
			err:  blank,
		},
		"no-break space metadata URL": {body: `metadata_url = "\u00a0"`, err: blank},
		"vertical tab metadata URL":   {body: `metadata_url = "\u000b"`, err: blank},
		"next line metadata URL":      {body: `metadata_url = "\u0085"`, err: blank},
		"em space entity ID":          {body: manual(`\u2003`, "https://idp.example.com/sso", "certificate"), err: blank},
		"ideographic space SSO URL":   {body: manual("https://idp.example.com/entity", `\u3000`, "certificate"), err: blank},
		"no-break space certificate":  {body: manual("https://idp.example.com/entity", "https://idp.example.com/sso", `\u00a0\n`), err: blank},
		"line separator certificate":  {body: manual("https://idp.example.com/entity", "https://idp.example.com/sso", `\u2028`), err: blank},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			config := samlConfig(server.URL, "  active = true\n  "+test.body)
			tfresource.UnitTest(t, tfresource.TestCase{
				ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
				Steps:                    []tfresource.TestStep{{Config: config, ExpectError: regexp.MustCompile(test.err)}},
			})
			if remote := service.snapshot(); remote != nil {
				t.Fatalf("an invalid configuration was applied: %v", remote)
			}
		})
	}
}

func TestSAMLConfigResourceDetectsTrailingSlashDrift(t *testing.T) {
	const entraSSOURL = "https://login.microsoftonline.com/11111111-2222-3333-4444-555555555555/saml2"
	tests := map[string]struct {
		entityID, ssoURL string
		drift            func(*directoryv1alpha.WorkforceSamlDetails)
		remote           func(*directoryv1alpha.WorkforceSamlDetails) string
		want             string
	}{
		"Entra entity ID loses its trailing slash": {
			entityID: "https://sts.windows.net/11111111-2222-3333-4444-555555555555/", ssoURL: entraSSOURL,
			drift: func(d *directoryv1alpha.WorkforceSamlDetails) {
				d.IdpEntityId = strings.TrimSuffix(d.GetIdpEntityId(), "/")
			},
			remote: (*directoryv1alpha.WorkforceSamlDetails).GetIdpEntityId,
			want:   "https://sts.windows.net/11111111-2222-3333-4444-555555555555/",
		},
		"URN entity ID gains a trailing slash": {
			entityID: "urn:example:idp", ssoURL: entraSSOURL,
			drift:  func(d *directoryv1alpha.WorkforceSamlDetails) { d.IdpEntityId += "/" },
			remote: (*directoryv1alpha.WorkforceSamlDetails).GetIdpEntityId,
			want:   "urn:example:idp",
		},
		"SSO URL query value loses its trailing slash": {
			entityID: "urn:example:idp", ssoURL: "https://idp.example.com/sso?app=/",
			drift:  func(d *directoryv1alpha.WorkforceSamlDetails) { d.SsoUrl = strings.TrimSuffix(d.GetSsoUrl(), "/") },
			remote: (*directoryv1alpha.WorkforceSamlDetails).GetSsoUrl,
			want:   "https://idp.example.com/sso?app=/",
		},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			service, server := startSAMLConfigTestServer(t)
			config := samlConfig(server.URL, fmt.Sprintf(`
  active                   = true
  idp_entity_id            = %q
  sso_url                  = %q
  idp_security_certificate = "test-certificate"
`, test.entityID, test.ssoURL))

			tfresource.UnitTest(t, tfresource.TestCase{
				ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
				CheckDestroy:             service.checkDeactivated,
				Steps: []tfresource.TestStep{
					{Config: config},
					{
						PreConfig:          func() { service.update(func(s *samlConfigTestServer) { test.drift(s.config.GetWorkforceSaml()) }) },
						Config:             config,
						PlanOnly:           true,
						ExpectNonEmptyPlan: true,
					},
					{
						Config: config,
						Check: tfresource.ComposeAggregateTestCheckFunc(
							func(*terraform.State) error {
								if got := test.remote(service.snapshot().GetWorkforceSaml()); got != test.want {
									return fmt.Errorf("expected apply to restore %q, got %q", test.want, got)
								}
								return nil
							},
							service.checkApplyCount(2),
						),
					},
				},
			})
		})
	}
}

func TestSAMLConfigResourceRecoversMismatchedUpdateResponse(t *testing.T) {
	previousRevision := func(s *samlConfigTestServer, input *directoryv1alpha.IdpConfig) (*directoryv1alpha.IdpConfig, bool) {
		previous := proto.Clone(s.config).(*directoryv1alpha.IdpConfig)
		s.applyHook = nil
		if _, err := s.store(input); err != nil {
			panic(err)
		}
		return previous, true
	}
	manual := func(certificate string) string {
		return fmt.Sprintf(`
  active                   = true
  idp_entity_id            = "https://idp.example.com/entity"
  sso_url                  = "https://idp.example.com/sso"
  idp_security_certificate = %q
`, certificate)
	}
	tests := map[string]struct{ before, after string }{
		"metadata URL": {
			before: "  active = true\n  metadata_url = \"https://idp.example.com/metadata-v1\"\n",
			after:  "  active = true\n  metadata_url = \"https://idp.example.com/metadata-v2\"\n",
		},
		"want_assertion_signed": {
			before: "  active = true\n  metadata_url = \"https://idp.example.com/metadata\"\n",
			after:  "  active = true\n  metadata_url = \"https://idp.example.com/metadata\"\n  want_assertion_signed = true\n",
		},
		"saml_group_sync_enabled": {
			before: "  active = true\n  metadata_url = \"https://idp.example.com/metadata\"\n",
			after:  "  active = true\n  metadata_url = \"https://idp.example.com/metadata\"\n  saml_group_sync_enabled = true\n",
		},
		"certificate": {before: manual("old-certificate"), after: manual("new-certificate")},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			service, server := startSAMLConfigTestServer(t)
			after := samlConfig(server.URL, test.after)

			tfresource.UnitTest(t, tfresource.TestCase{
				ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
				CheckDestroy:             service.checkDeactivated,
				Steps: []tfresource.TestStep{
					{Config: samlConfig(server.URL, test.before)},
					{
						PreConfig: func() { service.update(func(s *samlConfigTestServer) { s.applyHook = previousRevision }) },
						Config:    after,
						Check:     service.checkApplyCount(2),
					},
					{Config: after, ConfigPlanChecks: samlEmptyPlan, Check: service.checkApplyCount(2)},
				},
			})
		})
	}
}

func TestSAMLConfigResourceUpdateReportsMismatchedResult(t *testing.T) {
	tests := map[string]struct {
		readBack func(s *samlConfigTestServer)
		err      string
	}{
		"read-back has the prior settings": {
			readBack: func(*samlConfigTestServer) {},
			err:      `(?s)Unexpected API Response.*metadata URL does not match.*saved\s+the\s+configuration\s+the\s+API\s+reported`,
		},
		"read-back is invalid": {
			readBack: func(s *samlConfigTestServer) {
				s.getHook = func(s *samlConfigTestServer) (*directoryv1alpha.IdpConfig, bool) {
					s.getHook = nil
					return nil, true
				}
			},
			err: `(?s)Unexpected API Response.*kept\s+the\s+prior\s+state`,
		},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			service, server := startSAMLConfigTestServer(t)
			before := samlConfig(server.URL, "  active = true\n  metadata_url = \"https://idp.example.com/metadata-v1\"\n")
			after := samlConfig(server.URL, "  active = true\n  metadata_url = \"https://idp.example.com/metadata-v2\"\n  want_assertion_signed = true\n")

			tfresource.UnitTest(t, tfresource.TestCase{
				ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
				CheckDestroy:             service.checkDeactivated,
				Steps: []tfresource.TestStep{
					{Config: before},
					{
						PreConfig: func() {
							service.update(func(s *samlConfigTestServer) {
								s.applyHook = func(s *samlConfigTestServer, _ *directoryv1alpha.IdpConfig) (*directoryv1alpha.IdpConfig, bool) {
									s.applyHook = nil
									test.readBack(s)
									return nil, true
								}
							})
						},
						Config:      after,
						ExpectError: regexp.MustCompile(test.err),
					},
					{Config: before, PlanOnly: true},
					{
						Config: after,
						Check: tfresource.ComposeAggregateTestCheckFunc(
							tfresource.TestCheckResourceAttr(samlConfigResourceAddress, "metadata_url", "https://idp.example.com/metadata-v2"),
							service.checkApplyCount(3),
						),
					},
				},
			})
		})
	}
}

// samlStatePath finds the state file of the test working directory under dir,
// which must be the TF_ACC_TEMP_DIR of the test.
func samlStatePath(t *testing.T, dir string) string {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(dir, "*", "work*", "terraform.tfstate"))
	if err != nil || len(paths) != 1 {
		t.Fatalf("expected one state file under %s, got %v (%v)", dir, paths, err)
	}
	return paths[0]
}

// savedSAMLConfigAttributes returns the attributes Terraform saved for the
// resource, without refreshing them.
func savedSAMLConfigAttributes(t *testing.T, dir string) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(samlStatePath(t, dir))
	if err != nil {
		t.Fatal(err)
	}
	var state struct {
		Resources []struct {
			Instances []struct {
				Attributes map[string]any `json:"attributes"`
			} `json:"instances"`
		} `json:"resources"`
	}
	if err := json.Unmarshal(raw, &state); err != nil {
		t.Fatal(err)
	}
	if len(state.Resources) != 1 || len(state.Resources[0].Instances) != 1 {
		t.Fatalf("expected one saved resource instance, got %s", raw)
	}
	return state.Resources[0].Instances[0].Attributes
}

// untaintSAMLConfig does what `terraform untaint` does, which the test
// framework has no step for.
func untaintSAMLConfig(t *testing.T, dir string) {
	t.Helper()
	editSAMLState(t, dir, func(state map[string]any) {
		for _, resource := range state["resources"].([]any) {
			for _, instance := range resource.(map[string]any)["instances"].([]any) {
				delete(instance.(map[string]any), "status")
			}
		}
	})
}

// removeSAMLConfigFromState does what `terraform state rm` does, which the
// test framework has no step for.
func removeSAMLConfigFromState(t *testing.T, dir string) {
	t.Helper()
	editSAMLState(t, dir, func(state map[string]any) { state["resources"] = []any{} })
}

func editSAMLState(t *testing.T, dir string, edit func(state map[string]any)) {
	t.Helper()
	path := samlStatePath(t, dir)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var state map[string]any
	if err := json.Unmarshal(raw, &state); err != nil {
		t.Fatal(err)
	}
	edit(state)
	state["serial"] = state["serial"].(float64) + 1
	if raw, err = json.Marshal(state); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestSAMLConfigResourceFailedApplySavesReportedConfig(t *testing.T) {
	tests := map[string]struct {
		before, after string
		normalize     func(*directoryv1alpha.IdpConfig)
		err           string
	}{
		"create left inactive": {
			after:     "  active = true\n  metadata_url = \"https://idp.example.com/metadata\"\n",
			normalize: func(config *directoryv1alpha.IdpConfig) { config.Active = false },
			err:       `(?s)Unable to Recover SAML Configuration After Creation.*active is false, expected true.*saved\s+the\s+configuration\s+the\s+API\s+reported.*inactive,\s+so\s+the\s+next\s+apply\s+will\s+replace\s+it.*terraform\s+untaint`,
		},
		"create activated": {
			after:     "  active = false\n  metadata_url = \"https://idp.example.com/metadata\"\n",
			normalize: func(config *directoryv1alpha.IdpConfig) { config.Active = true },
			err:       `(?s)Unable to Recover SAML Configuration After Creation.*active is true, expected false.*next\s+apply\s+will\s+deactivate\s+SAML`,
		},
		"activating update drops want_assertion_signed": {
			before:    "  active = false\n  metadata_url = \"https://idp.example.com/metadata-v1\"\n",
			after:     "  active = true\n  metadata_url = \"https://idp.example.com/metadata-v2\"\n  want_assertion_signed = true\n",
			normalize: func(config *directoryv1alpha.IdpConfig) { config.GetWorkforceSaml().WantAssertionSigned = false },
			err:       `(?s)Unexpected API Response.*want_assertion_signed.*saved\s+the\s+configuration\s+the\s+API\s+reported`,
		},
		"update lowercases host": {
			before: "  active = true\n  metadata_url = \"https://idp.example.com/metadata-v1\"\n",
			after:  "  active = true\n  metadata_url = \"https://IdP.example.com/metadata-v2\"\n",
			normalize: func(config *directoryv1alpha.IdpConfig) {
				config.GetWorkforceSaml().MetadataUrl = strings.ToLower(config.GetWorkforceSaml().GetMetadataUrl())
			},
			err: `(?s)Unexpected API Response.*metadata URL does not match.*saved\s+the\s+configuration\s+the\s+API\s+reported`,
		},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			workDir := t.TempDir()
			t.Setenv("TF_ACC_TEMP_DIR", workDir)
			service, server := startSAMLConfigTestServer(t)
			after := samlConfig(server.URL, test.after)
			var steps []tfresource.TestStep
			if test.before != "" {
				steps = append(steps, tfresource.TestStep{Config: samlConfig(server.URL, test.before)})
			}
			steps = append(steps,
				tfresource.TestStep{
					PreConfig:   func() { service.update(func(s *samlConfigTestServer) { s.normalize = test.normalize }) },
					Config:      after,
					ExpectError: regexp.MustCompile(test.err),
				},
				tfresource.TestStep{
					PreConfig: func() {
						saved := savedSAMLConfigAttributes(t, workDir)
						remote := service.snapshot()
						details := remote.GetWorkforceSaml()
						if saved["active"] != remote.GetActive() || saved["metadata_url"] != details.GetMetadataUrl() || saved["want_assertion_signed"] != details.GetWantAssertionSigned() {
							t.Errorf("saved active=%v metadata_url=%v want_assertion_signed=%v, but the API reported %v", saved["active"], saved["metadata_url"], saved["want_assertion_signed"], remote)
						}
						service.update(func(s *samlConfigTestServer) { s.normalize = nil })
					},
					Config:             after,
					PlanOnly:           true,
					ExpectNonEmptyPlan: true,
				},
			)

			// The post-test destroy does not refresh, so it deactivates SAML
			// only if the failed apply saved what the API reported.
			tfresource.UnitTest(t, tfresource.TestCase{
				ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
				CheckDestroy:             service.checkDeactivated,
				Steps:                    steps,
			})
		})
	}
}

func TestSAMLConfigResourceRecoversTaintedCreateWithIncompleteRemote(t *testing.T) {
	workDir := t.TempDir()
	t.Setenv("TF_ACC_TEMP_DIR", workDir)
	service, server := startSAMLConfigTestServer(t)
	service.applyHook = func(s *samlConfigTestServer, input *directoryv1alpha.IdpConfig) (*directoryv1alpha.IdpConfig, bool) {
		s.applyHook = nil
		stored := proto.Clone(input).(*directoryv1alpha.IdpConfig)
		stored.GetWorkforceSaml().IdpSecurityCertificate = ""
		if _, err := s.store(stored); err != nil {
			panic(err)
		}
		return nil, true
	}
	config := samlActiveManualConfig(server.URL, samlTestCertificate)
	refused := regexp.MustCompile(`(?s)Unable to Deactivate SAML Configuration.*terraform\s+untaint`)

	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
		CheckDestroy:             service.checkDeactivated,
		Steps: []tfresource.TestStep{
			{
				Config:      config,
				ExpectError: regexp.MustCompile(`(?s)Unable to Recover SAML Configuration After Creation.*without\s+complete\s+provisioning\s+settings.*terraform\s+untaint.*terraform\s+apply`),
			},
			{Config: config, ExpectError: refused},
			{Config: config, Destroy: true, ExpectError: refused},
			{
				PreConfig: func() { untaintSAMLConfig(t, workDir) },
				Config:    config,
				ConfigPlanChecks: tfresource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(samlConfigResourceAddress, plancheck.ResourceActionUpdate),
				}},
				Check: tfresource.ComposeAggregateTestCheckFunc(
					tfresource.TestCheckResourceAttr(samlConfigResourceAddress, "idp_security_certificate", samlTestCertificate),
					service.checkActive,
					service.checkApplyCount(2),
				),
			},
			{Config: config, ConfigPlanChecks: samlEmptyPlan},
		},
	})
}

func TestSAMLConfigResourceCreateReportsMismatchedResult(t *testing.T) {
	tests := map[string]func(s *samlConfigTestServer){
		"read-back has other settings": func(s *samlConfigTestServer) {
			s.applyHook = func(s *samlConfigTestServer, input *directoryv1alpha.IdpConfig) (*directoryv1alpha.IdpConfig, bool) {
				s.applyHook = nil
				other := proto.Clone(input).(*directoryv1alpha.IdpConfig)
				other.GetWorkforceSaml().MetadataUrl = "https://other-idp.example.com/metadata"
				other.GetWorkforceSaml().WantAssertionSigned = false
				if _, err := s.store(other); err != nil {
					panic(err)
				}
				return nil, true
			}
		},
		"server disables group sync": func(s *samlConfigTestServer) {
			s.normalize = func(config *directoryv1alpha.IdpConfig) { config.GetWorkforceSaml().SamlGroupSyncEnabled = false }
		},
		"server removes trailing slash": func(s *samlConfigTestServer) {
			s.normalize = func(config *directoryv1alpha.IdpConfig) {
				config.GetWorkforceSaml().MetadataUrl = strings.TrimSuffix(config.GetWorkforceSaml().GetMetadataUrl(), "/")
			}
		},
		"server lowercases host": func(s *samlConfigTestServer) {
			s.normalize = func(config *directoryv1alpha.IdpConfig) {
				config.GetWorkforceSaml().MetadataUrl = strings.ToLower(config.GetWorkforceSaml().GetMetadataUrl())
			}
		},
	}
	for name, setup := range tests {
		t.Run(name, func(t *testing.T) {
			service, server := startSAMLConfigTestServer(t)
			service.update(setup)
			config := samlConfig(server.URL, `
  active       = true
  metadata_url = "https://IdP.example.com/metadata/"

  want_assertion_signed   = true
  saml_group_sync_enabled = true
`)

			tfresource.UnitTest(t, tfresource.TestCase{
				ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
				CheckDestroy:             service.checkDeactivated,
				Steps: []tfresource.TestStep{
					{
						Config:      config,
						ExpectError: regexp.MustCompile(`(?s)Unable to Recover SAML Configuration After Creation.*saved\s+the\s+configuration\s+the\s+API\s+reported.*next\s+apply\s+will\s+deactivate\s+SAML`),
					},
				},
			})
		})
	}
}

func TestSAMLConfigResourceCreateBeforeDestroyFromInactiveConfigKeepsSSOActive(t *testing.T) {
	service, server := startSAMLConfigTestServer(t)
	config := func(active bool, metadataURL string) string {
		return samlConfig(server.URL, fmt.Sprintf(`
  active       = %t
  metadata_url = %q

  lifecycle {
    create_before_destroy = true
  }
`, active, metadataURL))
	}
	replacement := config(true, "https://idp.example.com/metadata-v2")

	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
		CheckDestroy:             service.checkDeactivated,
		Steps: []tfresource.TestStep{
			{Config: config(false, "https://idp.example.com/metadata-v1")},
			{
				Taint:  []string{samlConfigResourceAddress},
				Config: replacement,
				ConfigPlanChecks: tfresource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(samlConfigResourceAddress, plancheck.ResourceActionCreateBeforeDestroy),
				}},
				Check: tfresource.ComposeAggregateTestCheckFunc(
					tfresource.TestCheckResourceAttr(samlConfigResourceAddress, "active", "true"),
					service.checkActive,
					service.checkApplyCount(2),
					tfresource.TestCheckResourceAttr(samlConfigResourceAddress, "metadata_url", "https://idp.example.com/metadata-v2"),
					func(*terraform.State) error {
						if got := service.snapshot().GetWorkforceSaml().GetMetadataUrl(); got != "https://idp.example.com/metadata-v2" {
							return fmt.Errorf("expected the replacement to stay applied, got %q", got)
						}
						return nil
					},
				),
			},
			{Config: replacement, ConfigPlanChecks: samlEmptyPlan},
		},
	})
}

func TestSAMLConfigResourceDestroyRefusesToRewriteIncompleteRemote(t *testing.T) {
	service, server := startSAMLConfigTestServer(t)
	var original *directoryv1alpha.IdpConfig

	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
		CheckDestroy:             service.checkDeactivated,
		Steps: []tfresource.TestStep{
			{
				Config: samlMetadataConfig(server.URL),
				Check:  func(*terraform.State) error { original = service.snapshot(); return nil },
			},
			{
				PreConfig: func() {
					service.changeOnSecondGet(func(config *directoryv1alpha.IdpConfig) {
						config.WorkforceSaml = &directoryv1alpha.WorkforceSamlDetails{
							Provider: "manual", IdpEntityId: "https://rotated-idp.example.com/entity", SsoUrl: "https://rotated-idp.example.com/sso",
						}
					})
				},
				Config:      samlProviderOnlyConfig(server.URL),
				ExpectError: regexp.MustCompile(`Unable to Deactivate SAML Configuration`),
			},
			{
				PreConfig: func() {
					remote := service.snapshot()
					if !remote.GetActive() || remote.GetWorkforceSaml().GetIdpEntityId() != "https://rotated-idp.example.com/entity" {
						t.Fatalf("destroy rewrote the incomplete remote configuration: %v", remote)
					}
					if err := service.checkApplyCount(1)(nil); err != nil {
						t.Fatal(err)
					}
					service.update(func(s *samlConfigTestServer) { s.config = proto.Clone(original).(*directoryv1alpha.IdpConfig) })
				},
				Config: samlProviderOnlyConfig(server.URL),
				Check:  service.checkDeactivated,
			},
		},
	})
}

func TestSAMLConfigResourceDestroyLeavesChangedRemoteActive(t *testing.T) {
	service, server := startSAMLConfigTestServer(t)

	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
		CheckDestroy:             service.checkActive,
		Steps: []tfresource.TestStep{
			{Config: samlMetadataConfig(server.URL)},
			{
				PreConfig: func() {
					service.changeOnSecondGet(func(config *directoryv1alpha.IdpConfig) {
						config.GetWorkforceSaml().MetadataUrl = "https://other-idp.example.com/metadata"
					})
				},
				Config: samlProviderOnlyConfig(server.URL),
				Check: tfresource.ComposeAggregateTestCheckFunc(
					service.checkActive,
					service.checkApplyCount(1),
					func(*terraform.State) error {
						if got := service.snapshot().GetWorkforceSaml().GetMetadataUrl(); got != "https://other-idp.example.com/metadata" {
							return fmt.Errorf("expected the changed remote settings to be kept, got %q", got)
						}
						return nil
					},
				),
			},
		},
	})
}

func TestSAMLConfigResourceRefusesConcurrentCreatesForSameOrganization(t *testing.T) {
	service, server := startSAMLConfigTestServer(t)
	var gets atomic.Int32
	secondGet := make(chan struct{})
	// Hold the first existence check until a second one arrives, so both
	// Creates would see no configuration if they were not serialized.
	service.beforeGet = func() {
		switch gets.Add(1) {
		case 1:
			select {
			case <-secondGet:
			case <-time.After(time.Second):
			}
		case 2:
			close(secondGet)
		}
	}
	config := samlProviderOnlyConfig(server.URL) + `
resource "coreweave_iam_saml_config" "a" {
  organization_id = "a1b2c3"
  active          = true
  metadata_url    = "https://idp-a.example.com/metadata"
}

resource "coreweave_iam_saml_config" "b" {
  organization_id = "a1b2c3"
  active          = true
  metadata_url    = "https://idp-b.example.com/metadata"
}
`

	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
		CheckDestroy: func(*terraform.State) error {
			service.mu.Lock()
			defer service.mu.Unlock()
			if service.applyCount != 2 || service.deactivations != 1 || service.config.GetActive() {
				return fmt.Errorf("expected one create and its deactivation, got %d applies, %d deactivations, and %v", service.applyCount, service.deactivations, service.config)
			}
			return nil
		},
		Steps: []tfresource.TestStep{{
			Config:      config,
			ExpectError: regexp.MustCompile(`SAML Configuration Already Exists`),
		}},
	})
}

func TestSAMLConfigResourceImportWithReformattedCertificateSendsEquivalentUpdate(t *testing.T) {
	service, server := startSAMLConfigTestServer(t)
	service.config = existingActiveSAMLConfig()
	config := samlConfig(server.URL, `
  active                   = true
  idp_entity_id            = "https://prod-idp.example.com/entity"
  sso_url                  = "https://prod-idp.example.com/sso"
  idp_security_certificate = <<-EOT
    prod-certificate
  EOT
`)

	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
		CheckDestroy:             service.checkDeactivated,
		Steps: []tfresource.TestStep{
			{
				Config: config + `
import {
  to = coreweave_iam_saml_config.test
  id = "organizations/a1b2c3/idpConfigs/saml"
}
`,
				ConfigPlanChecks: tfresource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(samlConfigResourceAddress, plancheck.ResourceActionUpdate),
				}},
				Check: tfresource.ComposeAggregateTestCheckFunc(
					service.checkActive,
					service.checkApplyCount(1),
					func(*terraform.State) error {
						details := service.snapshot().GetWorkforceSaml()
						if details.GetIdpEntityId() != "https://prod-idp.example.com/entity" || strings.TrimSpace(details.GetIdpSecurityCertificate()) != "prod-certificate" {
							return fmt.Errorf("expected an equivalent configuration, got %v", details)
						}
						return nil
					},
				),
			},
			{Config: config, ConfigPlanChecks: samlEmptyPlan, Check: service.checkApplyCount(1)},
		},
	})
}

func TestSAMLConfigResourceImportWithGeneratedConfig(t *testing.T) {
	metadata := existingActiveSAMLConfig()
	metadata.WorkforceSaml = &directoryv1alpha.WorkforceSamlDetails{
		Provider: "okta", MetadataUrl: "https://prod-idp.example.com/metadata",
		IdpEntityId: "https://prod-idp.example.com/entity", SsoUrl: "https://prod-idp.example.com/sso", IdpSecurityCertificate: "derived-certificate",
		AcsUrl: "https://api.coreweave.test/saml/acs", SpEntityId: "https://api.coreweave.test/saml/metadata",
		WantAssertionSigned: true,
	}
	tests := map[string]*directoryv1alpha.IdpConfig{
		"metadata provisioning": metadata,
		"manual provisioning":   existingActiveSAMLConfig(),
	}
	for name, existing := range tests {
		t.Run(name, func(t *testing.T) {
			service, server := startSAMLConfigTestServer(t)
			service.config = existing

			tfresource.UnitTest(t, tfresource.TestCase{
				ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
				Steps: []tfresource.TestStep{{
					Config:          samlProviderOnlyConfig(server.URL),
					ResourceName:    samlConfigResourceAddress,
					ImportState:     true,
					ImportStateKind: tfresource.ImportBlockWithID,
					ImportStateId:   samlConfigName,
					GenerateConfig:  true,
				}},
			})
			if err := service.checkApplyCount(0)(nil); err != nil {
				t.Error(err)
			}
		})
	}
}

func TestSAMLConfigResourceFailedReadBackDoesNotTrustApplyResponse(t *testing.T) {
	const (
		createErr = `(?s)Unable to Recover SAML Configuration After Creation.*reading it back failed.*preserved\s+the\s+configuration\s+name\s+and\s+planned\s+inputs.*next\s+apply\s+will\s+deactivate\s+SAML`
		updateErr = `(?s)Unexpected API Response.*reading it back failed.*kept\s+the\s+prior\s+state`
		v1URL     = "https://idp.example.com/metadata-v1"
		v2URL     = "https://idp.example.com/metadata-v2"
		acsURL    = "https://api.coreweave.test/saml/acs"
	)
	v1 := fmt.Sprintf("  active = true\n  metadata_url = %q\n", v1URL)
	v2 := fmt.Sprintf("  active = true\n  metadata_url = %q\n  want_assertion_signed = true\n", v2URL)
	nameOnly := func(_, _ *directoryv1alpha.IdpConfig) *directoryv1alpha.IdpConfig {
		return &directoryv1alpha.IdpConfig{Name: samlConfigName}
	}
	withoutSettings := func(_, _ *directoryv1alpha.IdpConfig) *directoryv1alpha.IdpConfig {
		return &directoryv1alpha.IdpConfig{Name: samlConfigName, Active: true, WorkforceSaml: &directoryv1alpha.WorkforceSamlDetails{}}
	}
	previousRevision := func(previous, _ *directoryv1alpha.IdpConfig) *directoryv1alpha.IdpConfig { return previous }
	staleWantAssertionSigned := func(_, stored *directoryv1alpha.IdpConfig) *directoryv1alpha.IdpConfig {
		response := proto.Clone(stored).(*directoryv1alpha.IdpConfig)
		response.GetWorkforceSaml().WantAssertionSigned = false
		return response
	}
	inactive := existingActiveSAMLConfig()
	inactive.Active = false
	planned := map[string]any{"active": true, "metadata_url": v2URL, "want_assertion_signed": true, "acs_url": nil}
	prior := map[string]any{"active": true, "metadata_url": v1URL, "want_assertion_signed": false, "acs_url": acsURL}
	tests := map[string]struct {
		existing      *directoryv1alpha.IdpConfig
		before, after string
		respond       func(previous, stored *directoryv1alpha.IdpConfig) *directoryv1alpha.IdpConfig
		err           string
		want          map[string]any
	}{
		"create with name-only response":             {after: v2, respond: nameOnly, err: createErr, want: planned},
		"create with response without settings":      {after: v2, respond: withoutSettings, err: createErr, want: planned},
		"create with stale want_assertion_signed":    {after: v2, respond: staleWantAssertionSigned, err: createErr, want: planned},
		"create over inactive configuration":         {existing: inactive, after: v2, respond: previousRevision, err: createErr, want: planned},
		"update with name-only response":             {before: v1, after: v2, respond: nameOnly, err: updateErr, want: prior},
		"update with previous revision":              {before: v1, after: v2, respond: previousRevision, err: updateErr, want: prior},
		"update with stale want_assertion_signed":    {before: v1, after: v2, respond: staleWantAssertionSigned, err: updateErr, want: prior},
		"deactivating update with previous revision": {before: v1, after: strings.Replace(v1, "true", "false", 1), respond: previousRevision, err: updateErr, want: prior},
		"inactive create with name-only response": {
			after:   strings.Replace(v2, "active = true", "active = false", 1),
			respond: nameOnly,
			err:     `(?s)Unable to Recover SAML Configuration After Creation.*preserved\s+the\s+configuration\s+name\s+and\s+planned\s+inputs.*replace\s+it\s+by\s+applying.*terraform\s+untaint`,
			want:    map[string]any{"active": false, "metadata_url": v2URL, "want_assertion_signed": true, "acs_url": nil},
		},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			workDir := t.TempDir()
			t.Setenv("TF_ACC_TEMP_DIR", workDir)
			service, server := startSAMLConfigTestServer(t)
			service.config = test.existing
			after := samlConfig(server.URL, test.after)
			var steps []tfresource.TestStep
			if test.before != "" {
				steps = append(steps, tfresource.TestStep{Config: samlConfig(server.URL, test.before)})
			}
			check := tfresource.TestStep{
				PreConfig: func() {
					saved := savedSAMLConfigAttributes(t, workDir)
					for attribute, want := range test.want {
						if saved[attribute] != want {
							t.Errorf("saved %s=%v, want %v", attribute, saved[attribute], want)
						}
					}
				},
				Config: after,
			}
			if test.before == "" {
				check.PlanOnly = true
				check.ExpectNonEmptyPlan = true
			} else {
				// Refresh so the post-test destroy, which does not refresh,
				// targets the applied configuration.
				check.ConfigPlanChecks = samlEmptyPlan
			}
			steps = append(steps,
				tfresource.TestStep{
					PreConfig: func() {
						service.update(func(s *samlConfigTestServer) {
							s.applyHook = func(s *samlConfigTestServer, input *directoryv1alpha.IdpConfig) (*directoryv1alpha.IdpConfig, bool) {
								s.applyHook = nil
								var previous *directoryv1alpha.IdpConfig
								if s.config != nil {
									previous = proto.Clone(s.config).(*directoryv1alpha.IdpConfig)
								}
								stored, err := s.store(input)
								if err != nil {
									panic(err)
								}
								s.failGets = 1
								return test.respond(previous, stored), true
							}
						})
					},
					Config:      after,
					ExpectError: regexp.MustCompile(test.err),
				},
				check,
			)

			tfresource.UnitTest(t, tfresource.TestCase{
				ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
				CheckDestroy:             service.checkDeactivated,
				Steps:                    steps,
			})
		})
	}
}

func TestSAMLConfigResourceRecoversCreateLeftInactive(t *testing.T) {
	tests := map[string]struct {
		untaint bool
		action  plancheck.ResourceActionType
	}{
		"replace":                     {action: plancheck.ResourceActionDestroyBeforeCreate},
		"untaint and update in place": {untaint: true, action: plancheck.ResourceActionUpdate},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			workDir := t.TempDir()
			t.Setenv("TF_ACC_TEMP_DIR", workDir)
			service, server := startSAMLConfigTestServer(t)
			service.normalize = func(config *directoryv1alpha.IdpConfig) { config.Active = false }
			config := samlMetadataConfig(server.URL)

			tfresource.UnitTest(t, tfresource.TestCase{
				ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
				CheckDestroy:             service.checkDeactivated,
				Steps: []tfresource.TestStep{
					{
						Config:      config,
						ExpectError: regexp.MustCompile(`(?s)Unable to Recover SAML Configuration After Creation.*inactive,\s+so\s+the\s+next\s+apply\s+will\s+replace\s+it.*terraform\s+untaint`),
					},
					{
						PreConfig: func() {
							service.update(func(s *samlConfigTestServer) { s.normalize = nil })
							if test.untaint {
								untaintSAMLConfig(t, workDir)
							}
						},
						Config: config,
						ConfigPlanChecks: tfresource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
							plancheck.ExpectResourceAction(samlConfigResourceAddress, test.action),
						}},
						Check: tfresource.ComposeAggregateTestCheckFunc(
							tfresource.TestCheckResourceAttr(samlConfigResourceAddress, "active", "true"),
							service.checkActive,
							service.checkApplyCount(2),
						),
					},
					{Config: config, ConfigPlanChecks: samlEmptyPlan},
				},
			})
		})
	}
}

func TestSAMLConfigResourceDestroyRefusalAdviceWhenResourceBlockRemoved(t *testing.T) {
	tests := map[string]struct {
		follow       func(service *samlConfigTestServer, endpoint string, removeFromState func()) []tfresource.TestStep
		checkDestroy func(service *samlConfigTestServer) tfresource.TestCheckFunc
	}{
		"restore the resource block and apply": {
			follow: func(service *samlConfigTestServer, endpoint string, _ func()) []tfresource.TestStep {
				return []tfresource.TestStep{
					{
						Config: samlMetadataConfig(endpoint),
						Check:  tfresource.TestCheckResourceAttr(samlConfigResourceAddress, "metadata_url", "https://idp.example.com/metadata"),
					},
					{Config: samlProviderOnlyConfig(endpoint), Check: service.checkDeactivated},
				}
			},
			checkDestroy: func(service *samlConfigTestServer) tfresource.TestCheckFunc { return service.checkDeactivated },
		},
		"deactivate outside Terraform": {
			follow: func(service *samlConfigTestServer, endpoint string, _ func()) []tfresource.TestStep {
				return []tfresource.TestStep{{
					PreConfig: func() { service.update(func(s *samlConfigTestServer) { s.config.Active = false }) },
					Config:    samlProviderOnlyConfig(endpoint),
					Check:     tfresource.ComposeAggregateTestCheckFunc(service.checkDeactivated, service.checkApplyCount(1)),
				}}
			},
			checkDestroy: func(service *samlConfigTestServer) tfresource.TestCheckFunc { return service.checkDeactivated },
		},
		"stop managing it": {
			follow: func(service *samlConfigTestServer, endpoint string, removeFromState func()) []tfresource.TestStep {
				return []tfresource.TestStep{{
					PreConfig: removeFromState,
					Config:    samlProviderOnlyConfig(endpoint),
					Check:     tfresource.ComposeAggregateTestCheckFunc(service.checkActive, service.checkApplyCount(1)),
				}}
			},
			checkDestroy: func(service *samlConfigTestServer) tfresource.TestCheckFunc { return service.checkActive },
		},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			workDir := t.TempDir()
			t.Setenv("TF_ACC_TEMP_DIR", workDir)
			service, server := startSAMLConfigTestServer(t)
			steps := []tfresource.TestStep{
				{Config: samlMetadataConfig(server.URL)},
				{
					PreConfig: func() {
						service.update(func(s *samlConfigTestServer) {
							s.config = &directoryv1alpha.IdpConfig{Name: samlConfigName, OrgId: "a1b2c3", Active: true}
						})
					},
					Config:      samlProviderOnlyConfig(server.URL),
					ExpectError: regexp.MustCompile(`(?s)Unable to Deactivate SAML Configuration.*restore\s+the\s+resource\s+block.*outside\s+Terraform.*terraform\s+state\s+rm`),
				},
			}

			tfresource.UnitTest(t, tfresource.TestCase{
				ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
				CheckDestroy:             test.checkDestroy(service),
				Steps:                    append(steps, test.follow(service, server.URL, func() { removeSAMLConfigFromState(t, workDir) })...),
			})
		})
	}
}
