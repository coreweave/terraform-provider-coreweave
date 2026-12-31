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
	"connectrpc.com/connect/v2/connectproto"
	"github.com/coreweave/terraform-provider-coreweave/coreweave"
	"github.com/coreweave/terraform-provider-coreweave/coreweave/iam"
	"github.com/coreweave/terraform-provider-coreweave/internal/provider"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	frameworkresource "github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	tfresource "github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/protobuf/proto"
)

const (
	idpConfigResourceAddress = "coreweave_iam_idp_config.test"
	idpConfigTestName        = "organizations/a1b2c3/idpConfigs/saml"
	samlTestCertificate      = "-----BEGIN CERTIFICATE-----\nMIIBszCCAVmgAwIBAgIU\n-----END CERTIFICATE-----"
)

type idpConfigTestServer struct {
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
	// notFoundGets answers that many of the next GetIdpConfig calls with
	// NotFound, as a replica that has not seen the first write yet does.
	notFoundGets int
	// normalize mutates a stored configuration the way the real service might.
	normalize func(*directoryv1alpha.IdpConfig)
	// applyHook and getHook short-circuit the default behavior when they
	// return handled=true. They run with mu held.
	applyHook func(s *idpConfigTestServer, input *directoryv1alpha.IdpConfig) (response *directoryv1alpha.IdpConfig, handled bool)
	getHook   func(s *idpConfigTestServer) (response *directoryv1alpha.IdpConfig, handled bool)
	// readHook runs with mu held before getHook on every GetIdpConfig call
	// and answers it when it returns a configuration or an error.
	readHook func(s *idpConfigTestServer) (*directoryv1alpha.IdpConfig, error)
	// beforeGet runs without mu held, so it can block one request until
	// another arrives.
	beforeGet func()
	// validate rejects an apply before it is counted or stored, as the
	// service's request validation does, when it returns an error.
	validate func(input *directoryv1alpha.IdpConfig) error
}

func (s *idpConfigTestServer) ApplyIdpConfig(_ context.Context, request *directoryv1alpha.ApplyIdpConfigRequest) (*directoryv1alpha.IdpConfig, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	input := request.GetIdpConfig()
	if input == nil || input.GetName() != idpConfigTestName {
		return nil, connect.Errorf(connect.CodeInvalidArgument, "invalid IdP configuration name")
	}
	if s.validate != nil {
		if err := s.validate(input); err != nil {
			return nil, err
		}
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

func (s *idpConfigTestServer) store(input *directoryv1alpha.IdpConfig) (*directoryv1alpha.IdpConfig, error) {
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

func (s *idpConfigTestServer) GetIdpConfig(_ context.Context, request *directoryv1alpha.GetIdpConfigRequest) (*directoryv1alpha.IdpConfig, error) {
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
	if s.notFoundGets > 0 {
		s.notFoundGets--
		return nil, connect.Errorf(connect.CodeNotFound, "IdP configuration not found")
	}
	if s.readHook != nil {
		if response, err := s.readHook(s); response != nil || err != nil {
			return response, err
		}
	}
	if s.getHook != nil {
		if response, handled := s.getHook(s); handled {
			return response, nil
		}
	}
	if s.config == nil || request.GetName() != s.config.GetName() {
		return nil, connect.Errorf(connect.CodeNotFound, "IdP configuration not found")
	}
	return proto.Clone(s.config).(*directoryv1alpha.IdpConfig), nil
}

func (s *idpConfigTestServer) update(f func(s *idpConfigTestServer)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f(s)
}

func (s *idpConfigTestServer) snapshot() *directoryv1alpha.IdpConfig {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.config == nil {
		return nil
	}
	return proto.Clone(s.config).(*directoryv1alpha.IdpConfig)
}

func (s *idpConfigTestServer) checkDeactivated(*terraform.State) error {
	if config := s.snapshot(); config != nil && config.GetActive() {
		return fmt.Errorf("expected IdP configuration to be inactive after destroy")
	}
	return nil
}

func (s *idpConfigTestServer) checkActive(*terraform.State) error {
	if config := s.snapshot(); config == nil || !config.GetActive() {
		return fmt.Errorf("expected IdP configuration to remain active, got %v", config)
	}
	return nil
}

func (s *idpConfigTestServer) checkSAMLGroupSyncEnabled(want bool) tfresource.TestCheckFunc {
	return func(*terraform.State) error {
		config := s.snapshot()
		if config == nil {
			return fmt.Errorf("expected an IdP configuration")
		}
		if got := config.GetWorkforceSaml().GetSamlGroupSyncEnabled(); got != want {
			return fmt.Errorf("saml_group_sync_enabled is %t, expected %t", got, want)
		}
		return nil
	}
}

func (s *idpConfigTestServer) removeConfig() {
	s.update(func(s *idpConfigTestServer) { s.config = nil })
}

func (s *idpConfigTestServer) returnEmptyApplyResponse() {
	s.update(func(s *idpConfigTestServer) { s.emptyApplyResponse = true })
}

func (s *idpConfigTestServer) clearHooks() {
	s.update(func(s *idpConfigTestServer) {
		s.applyHook = nil
		s.getHook = nil
	})
}

func (s *idpConfigTestServer) checkApplyCount(want int) tfresource.TestCheckFunc {
	return func(*terraform.State) error {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.applyCount != want {
			return fmt.Errorf("expected %d ApplyIdpConfig calls, got %d", want, s.applyCount)
		}
		return nil
	}
}

func startIDPConfigTestServer(t *testing.T) (*idpConfigTestServer, *httptest.Server) {
	t.Helper()
	service := &idpConfigTestServer{}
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

func idpConfig(endpoint, body string) string {
	return fmt.Sprintf(`
provider "coreweave" {
  endpoint = %q
  token    = "test-token"
}

resource "coreweave_iam_idp_config" "test" {
  organization_id = "a1b2c3"
%s
}
`, endpoint, body)
}

func idpConfigProviderOnly(endpoint string) string {
	return fmt.Sprintf(`
provider "coreweave" {
  endpoint = %q
  token    = "test-token"
}
`, endpoint)
}

// samlBody returns the resource body for active with the given attributes of
// the saml object, one per line.
func samlBody(active bool, saml string) string {
	return fmt.Sprintf(`
  active = %t

  saml = {
%s
  }
`, active, saml)
}

func idpConfigMetadata(endpoint string) string {
	return idpConfig(endpoint, samlBody(true, `
    metadata_url            = "https://idp.example.com/metadata"
    want_assertion_signed   = true`))
}

func idpConfigManual(endpoint string) string {
	return idpConfig(endpoint, samlBody(false, `
    idp_entity_id            = "https://idp.example.com/entity"
    sso_url                  = "https://idp.example.com/sso"
    idp_security_certificate = "test-certificate"`))
}

func idpConfigActiveManual(endpoint, certificate string) string {
	return idpConfig(endpoint, samlBody(true, fmt.Sprintf(`
    idp_entity_id            = "https://idp.example.com/entity"
    sso_url                  = "https://idp.example.com/sso"
    idp_security_certificate = %q`, certificate)))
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
func (s *idpConfigTestServer) changeOnSecondGet(change func(*directoryv1alpha.IdpConfig)) {
	s.update(func(s *idpConfigTestServer) {
		gets := 0
		s.getHook = func(s *idpConfigTestServer) (*directoryv1alpha.IdpConfig, bool) {
			if gets++; gets == 2 {
				change(s.config)
				s.getHook = nil
			}
			return nil, false
		}
	})
}

func existingActiveIDPConfig() *directoryv1alpha.IdpConfig {
	return &directoryv1alpha.IdpConfig{
		Name: idpConfigTestName, OrgId: "a1b2c3", DisplayName: "Production SSO", Active: true,
		WorkforceSaml: &directoryv1alpha.WorkforceSamlDetails{
			Provider: "manual", IdpEntityId: "https://prod-idp.example.com/entity", SsoUrl: "https://prod-idp.example.com/sso",
			IdpSecurityCertificate: "prod-certificate", AcsUrl: "https://api.coreweave.test/saml/acs", SpEntityId: "https://api.coreweave.test/saml/metadata",
		},
	}
}

var idpConfigEmptyPlan = tfresource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}}

func TestIDPConfigResourceLifecycle(t *testing.T) {
	service, server := startIDPConfigTestServer(t)
	metadata := idpConfigMetadata(server.URL)
	manual := idpConfigManual(server.URL)

	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
		CheckDestroy: tfresource.ComposeAggregateTestCheckFunc(
			service.checkDeactivated,
			service.checkSAMLGroupSyncEnabled(true),
		),
		Steps: []tfresource.TestStep{
			{
				Config: metadata,
				Check: tfresource.ComposeAggregateTestCheckFunc(
					tfresource.TestCheckResourceAttr(idpConfigResourceAddress, "name", idpConfigTestName),
					tfresource.TestCheckResourceAttr(idpConfigResourceAddress, "active", "true"),
					tfresource.TestCheckResourceAttr(idpConfigResourceAddress, "saml.metadata_url", "https://idp.example.com/metadata"),
					tfresource.TestCheckResourceAttr(idpConfigResourceAddress, "saml_service_provider.acs_url", "https://api.coreweave.test/saml/acs"),
					service.checkApplyCount(1),
				),
			},
			{
				ResourceName:                         idpConfigResourceAddress,
				ImportState:                          true,
				ImportStateVerify:                    true,
				ImportStateVerifyIdentifierAttribute: "name",
				ImportStateId:                        idpConfigTestName,
			},
			{
				PreConfig: func() {
					service.update(func(s *idpConfigTestServer) {
						s.config.GetWorkforceSaml().SamlGroupSyncEnabled = true
					})
				},
				Config: manual,
				ConfigPlanChecks: tfresource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(idpConfigResourceAddress, plancheck.ResourceActionUpdate),
				}},
				Check: tfresource.ComposeAggregateTestCheckFunc(
					tfresource.TestCheckResourceAttr(idpConfigResourceAddress, "active", "false"),
					tfresource.TestCheckNoResourceAttr(idpConfigResourceAddress, "saml.metadata_url"),
					tfresource.TestCheckResourceAttr(idpConfigResourceAddress, "saml.idp_entity_id", "https://idp.example.com/entity"),
					service.checkApplyCount(2),
					service.checkSAMLGroupSyncEnabled(true),
				),
			},
			{Config: manual, ConfigPlanChecks: idpConfigEmptyPlan},
			{Config: idpConfigProviderOnly(server.URL), Check: service.checkDeactivated},
			{
				Config: metadata,
				Check:  tfresource.TestCheckResourceAttr(idpConfigResourceAddress, "active", "true"),
			},
			{Config: metadata, ConfigPlanChecks: idpConfigEmptyPlan},
		},
	})
}

func TestIDPConfigResourceRefusesToOverwriteActiveConfig(t *testing.T) {
	service, server := startIDPConfigTestServer(t)
	existing := existingActiveIDPConfig()
	service.config = proto.Clone(existing).(*directoryv1alpha.IdpConfig)

	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
		Steps: []tfresource.TestStep{{
			Config:      idpConfigMetadata(server.URL),
			ExpectError: regexp.MustCompile(`(?s)IdP Configuration Already Exists.*terraform import\s+<resource-address>\s+organizations/a1b2c3/idpConfigs/saml`),
		}},
	})

	if remote := service.snapshot(); !proto.Equal(remote, existing) {
		t.Fatalf("existing IdP configuration was modified: %v", remote)
	}
	if err := service.checkApplyCount(0)(nil); err != nil {
		t.Fatal(err)
	}
}

func TestIDPConfigResourceOverwritesInactiveConfig(t *testing.T) {
	service, server := startIDPConfigTestServer(t)
	existing := existingActiveIDPConfig()
	existing.Active = false
	service.config = existing

	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
		CheckDestroy:             service.checkDeactivated,
		Steps: []tfresource.TestStep{{
			Config: idpConfigMetadata(server.URL),
			Check: tfresource.ComposeAggregateTestCheckFunc(
				tfresource.TestCheckResourceAttr(idpConfigResourceAddress, "active", "true"),
				tfresource.TestCheckResourceAttr(idpConfigResourceAddress, "saml.metadata_url", "https://idp.example.com/metadata"),
				service.checkActive,
				service.checkApplyCount(1),
			),
		}},
	})
}

func TestIDPConfigResourceImportsExistingConfig(t *testing.T) {
	service, server := startIDPConfigTestServer(t)
	service.config = existingActiveIDPConfig()
	config := idpConfigActiveManual(server.URL, "prod-certificate")
	config = strings.ReplaceAll(config, "https://idp.example.com", "https://prod-idp.example.com") + `
import {
  to = coreweave_iam_idp_config.test
  id = "organizations/a1b2c3/idpConfigs/saml"
}
`

	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
		CheckDestroy:             service.checkDeactivated,
		Steps: []tfresource.TestStep{{
			Config: config,
			Check: tfresource.ComposeAggregateTestCheckFunc(
				tfresource.TestCheckResourceAttr(idpConfigResourceAddress, "display_name", "Production SSO"),
				service.checkApplyCount(0),
			),
		}},
	})
}

func TestIDPConfigResourceRejectsCreateBeforeDestroyReplacement(t *testing.T) {
	service, server := startIDPConfigTestServer(t)
	config := idpConfig(server.URL, samlBody(true, `    metadata_url = "https://idp.example.com/metadata"`)+`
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
				Taint:       []string{idpConfigResourceAddress},
				Config:      config,
				ExpectError: regexp.MustCompile(`IdP Configuration Already Exists`),
			},
			{
				Taint:    []string{idpConfigResourceAddress},
				Config:   config,
				PlanOnly: true,
				// The rejected replacement must not have deactivated single sign-on.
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

func TestIDPConfigResourceRecoversEmptyApplyResponse(t *testing.T) {
	service, server := startIDPConfigTestServer(t)
	service.returnEmptyApplyResponse()

	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
		CheckDestroy:             service.checkDeactivated,
		Steps: []tfresource.TestStep{{
			Config: idpConfigMetadata(server.URL),
			Check: tfresource.ComposeAggregateTestCheckFunc(
				tfresource.TestCheckResourceAttr(idpConfigResourceAddress, "active", "true"),
				service.checkApplyCount(1),
			),
		}},
	})
}

func TestIDPConfigResourceRecoversIncompleteApplyResponse(t *testing.T) {
	service, server := startIDPConfigTestServer(t)
	service.applyHook = func(s *idpConfigTestServer, input *directoryv1alpha.IdpConfig) (*directoryv1alpha.IdpConfig, bool) {
		s.applyHook = nil
		if _, err := s.store(input); err != nil {
			panic(err)
		}
		return &directoryv1alpha.IdpConfig{Name: idpConfigTestName, Active: true, WorkforceSaml: &directoryv1alpha.WorkforceSamlDetails{}}, true
	}

	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
		CheckDestroy:             service.checkDeactivated,
		Steps: []tfresource.TestStep{{
			Config: idpConfigMetadata(server.URL),
			Check: tfresource.ComposeAggregateTestCheckFunc(
				tfresource.TestCheckResourceAttr(idpConfigResourceAddress, "saml.metadata_url", "https://idp.example.com/metadata"),
				tfresource.TestCheckResourceAttr(idpConfigResourceAddress, "saml_service_provider.acs_url", "https://api.coreweave.test/saml/acs"),
			),
		}},
	})
}

func TestIDPConfigResourceKeepsStateWhenCreateRecoveryFails(t *testing.T) {
	service, server := startIDPConfigTestServer(t)
	service.applyHook = func(s *idpConfigTestServer, input *directoryv1alpha.IdpConfig) (*directoryv1alpha.IdpConfig, bool) {
		if _, err := s.store(input); err != nil {
			panic(err)
		}
		s.applyHook = nil
		s.getHook = func(*idpConfigTestServer) (*directoryv1alpha.IdpConfig, bool) {
			return nil, true
		}
		return nil, true
	}
	config := idpConfigMetadata(server.URL)

	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
		CheckDestroy:             service.checkDeactivated,
		Steps: []tfresource.TestStep{
			{
				Config:      config,
				ExpectError: regexp.MustCompile(`(?s)Unable to Recover IdP Configuration After Creation.*tainted.*deactivate\s+single\s+sign-on.*terraform\s+untaint.*terraform\s+apply\s+-refresh-only`),
			},
			{
				PreConfig: service.clearHooks,
				Config:    config,
				ConfigPlanChecks: tfresource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(idpConfigResourceAddress, plancheck.ResourceActionDestroyBeforeCreate),
				}},
				Check: tfresource.ComposeAggregateTestCheckFunc(
					tfresource.TestCheckResourceAttr(idpConfigResourceAddress, "saml_service_provider.acs_url", "https://api.coreweave.test/saml/acs"),
					service.checkActive,
					service.checkApplyCount(3),
				),
			},
			{Config: idpConfigProviderOnly(server.URL), Check: service.checkDeactivated},
		},
	})
}

func TestIDPConfigResourceConfirmsIncompleteDeactivateResponse(t *testing.T) {
	tests := map[string]*directoryv1alpha.IdpConfig{
		"empty response":            nil,
		"name-only response":        {Name: idpConfigTestName},
		"response without settings": {Name: idpConfigTestName, WorkforceSaml: &directoryv1alpha.WorkforceSamlDetails{}},
	}
	for name, response := range tests {
		t.Run(name, func(t *testing.T) {
			service, server := startIDPConfigTestServer(t)
			service.applyHook = func(s *idpConfigTestServer, input *directoryv1alpha.IdpConfig) (*directoryv1alpha.IdpConfig, bool) {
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
						return fmt.Errorf("expected IdP configuration to be inactive after destroy")
					}
					return nil
				},
				Steps: []tfresource.TestStep{{
					Config: idpConfigMetadata(server.URL),
					Check:  tfresource.TestCheckResourceAttr(idpConfigResourceAddress, "active", "true"),
				}},
			})
		})
	}
}

func TestIDPConfigResourceDestroyKeepsStateWhenDeactivationIsNotConfirmed(t *testing.T) {
	tests := map[string]struct {
		applyHook func(s *idpConfigTestServer, input *directoryv1alpha.IdpConfig) (*directoryv1alpha.IdpConfig, bool)
		getHook   func(s *idpConfigTestServer) (*directoryv1alpha.IdpConfig, bool)
	}{
		"empty response while still active": {
			applyHook: func(s *idpConfigTestServer, input *directoryv1alpha.IdpConfig) (*directoryv1alpha.IdpConfig, bool) {
				return nil, !input.GetActive()
			},
		},
		"zero-value response while still active": {
			applyHook: func(s *idpConfigTestServer, input *directoryv1alpha.IdpConfig) (*directoryv1alpha.IdpConfig, bool) {
				return &directoryv1alpha.IdpConfig{}, !input.GetActive()
			},
		},
		"name-only response while still active": {
			applyHook: func(s *idpConfigTestServer, input *directoryv1alpha.IdpConfig) (*directoryv1alpha.IdpConfig, bool) {
				return &directoryv1alpha.IdpConfig{Name: idpConfigTestName}, !input.GetActive()
			},
		},
		"response without settings while still active": {
			applyHook: func(s *idpConfigTestServer, input *directoryv1alpha.IdpConfig) (*directoryv1alpha.IdpConfig, bool) {
				return &directoryv1alpha.IdpConfig{Name: idpConfigTestName, WorkforceSaml: &directoryv1alpha.WorkforceSamlDetails{}}, !input.GetActive()
			},
		},
		"inactive response for another organization": {
			applyHook: func(s *idpConfigTestServer, input *directoryv1alpha.IdpConfig) (*directoryv1alpha.IdpConfig, bool) {
				return &directoryv1alpha.IdpConfig{Name: "organizations/z9y8x7/idpConfigs/saml"}, !input.GetActive()
			},
		},
		"active response and empty confirming read": {
			applyHook: func(s *idpConfigTestServer, input *directoryv1alpha.IdpConfig) (*directoryv1alpha.IdpConfig, bool) {
				if input.GetActive() {
					return nil, false
				}
				s.getHook = func(*idpConfigTestServer) (*directoryv1alpha.IdpConfig, bool) { return nil, true }
				return proto.Clone(s.config).(*directoryv1alpha.IdpConfig), true
			},
		},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			service, server := startIDPConfigTestServer(t)
			config := idpConfigMetadata(server.URL)

			tfresource.UnitTest(t, tfresource.TestCase{
				ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
				CheckDestroy:             service.checkDeactivated,
				Steps: []tfresource.TestStep{
					{Config: config},
					{
						PreConfig:   func() { service.update(func(s *idpConfigTestServer) { s.applyHook = test.applyHook }) },
						Config:      config,
						Destroy:     true,
						ExpectError: regexp.MustCompile(`Unable to Deactivate IdP Configuration`),
					},
					{
						PreConfig:        service.clearHooks,
						Config:           config,
						ConfigPlanChecks: idpConfigEmptyPlan,
						Check:            service.checkActive,
					},
				},
			})
		})
	}
}

func TestIDPConfigResourceDestroyConfirmsDeactivationOnlyWithFullRead(t *testing.T) {
	nameOnly := &directoryv1alpha.IdpConfig{Name: idpConfigTestName}
	// unconfirmed answers the deactivation with a name-only response without
	// storing it, then lets reads report what read returns.
	unconfirmed := func(read func(s *idpConfigTestServer)) func(s *idpConfigTestServer, input *directoryv1alpha.IdpConfig) (*directoryv1alpha.IdpConfig, bool) {
		return func(s *idpConfigTestServer, input *directoryv1alpha.IdpConfig) (*directoryv1alpha.IdpConfig, bool) {
			if input.GetActive() {
				return nil, false
			}
			read(s)
			return proto.Clone(nameOnly).(*directoryv1alpha.IdpConfig), true
		}
	}
	tests := map[string]func(s *idpConfigTestServer, input *directoryv1alpha.IdpConfig) (*directoryv1alpha.IdpConfig, bool){
		"name-only confirming read": unconfirmed(func(s *idpConfigTestServer) {
			s.getHook = func(*idpConfigTestServer) (*directoryv1alpha.IdpConfig, bool) {
				return proto.Clone(nameOnly).(*directoryv1alpha.IdpConfig), true
			}
		}),
		"confirming reads report it absent until the read-back times out": unconfirmed(func(s *idpConfigTestServer) {
			s.notFoundGets = 1 << 20
		}),
	}
	for name, applyHook := range tests {
		t.Run(name, func(t *testing.T) {
			service, server := startIDPConfigTestServer(t)
			config := idpConfigMetadata(server.URL)

			tfresource.UnitTest(t, tfresource.TestCase{
				ProtoV6ProviderFactories: idpConfigProviderFactories(200 * time.Millisecond),
				CheckDestroy:             service.checkDeactivated,
				Steps: []tfresource.TestStep{
					{Config: config},
					{
						PreConfig:   func() { service.update(func(s *idpConfigTestServer) { s.applyHook = applyHook }) },
						Config:      config,
						Destroy:     true,
						ExpectError: regexp.MustCompile(`(?s)Unable to Deactivate IdP Configuration.*could\s+not\s+confirm`),
					},
					{
						PreConfig: func() {
							service.update(func(s *idpConfigTestServer) {
								s.applyHook = nil
								s.getHook = nil
								s.notFoundGets = 0
							})
						},
						Config:           config,
						ConfigPlanChecks: idpConfigEmptyPlan,
						Check:            service.checkActive,
					},
				},
			})
		})
	}

	t.Run("confirming read reports it absent briefly", func(t *testing.T) {
		service, server := startIDPConfigTestServer(t)
		config := idpConfigMetadata(server.URL)

		tfresource.UnitTest(t, tfresource.TestCase{
			ProtoV6ProviderFactories: idpConfigProviderFactories(5 * time.Second),
			Steps: []tfresource.TestStep{
				{Config: config},
				{
					PreConfig: func() {
						service.update(func(s *idpConfigTestServer) {
							s.applyHook = func(s *idpConfigTestServer, input *directoryv1alpha.IdpConfig) (*directoryv1alpha.IdpConfig, bool) {
								if input.GetActive() {
									return nil, false
								}
								if _, err := s.store(input); err != nil {
									panic(err)
								}
								s.notFoundGets = 2
								return proto.Clone(nameOnly).(*directoryv1alpha.IdpConfig), true
							}
						})
					},
					Config:  config,
					Destroy: true,
					Check: tfresource.ComposeAggregateTestCheckFunc(
						service.checkDeactivated,
						service.checkApplyCount(2),
					),
				},
			},
		})
	})
}

func TestIDPConfigResourceDestroyTargetsStateName(t *testing.T) {
	service, server := startIDPConfigTestServer(t)
	config := idpConfigMetadata(server.URL)
	otherOrganization := func(*idpConfigTestServer) (*directoryv1alpha.IdpConfig, bool) {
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
				PreConfig:   func() { service.update(func(s *idpConfigTestServer) { s.getHook = otherOrganization }) },
				Config:      config,
				PlanOnly:    true,
				ExpectError: mismatch,
			},
			{
				PreConfig:   func() { service.update(func(s *idpConfigTestServer) { s.getHook = otherOrganization }) },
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

func TestIDPConfigResourceNotFoundRemovesState(t *testing.T) {
	service, server := startIDPConfigTestServer(t)
	config := idpConfigMetadata(server.URL)

	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: idpConfigProviderFactories(200 * time.Millisecond),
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

func TestIDPConfigResourceDestroySucceedsWhenReadReportsConfigAbsent(t *testing.T) {
	service, server := startIDPConfigTestServer(t)
	config := idpConfigMetadata(server.URL)

	// CheckDestroy does not run once a destroy step empties state, so the
	// destroy step checks the remote itself.
	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: idpConfigProviderFactories(200 * time.Millisecond),
		Steps: []tfresource.TestStep{
			{Config: config},
			{
				PreConfig: func() {
					service.update(func(s *idpConfigTestServer) {
						// The refresh sees the configuration and the destroy's
						// own reads do not until the read-back times out.
						s.getHook = func(s *idpConfigTestServer) (*directoryv1alpha.IdpConfig, bool) {
							s.getHook = nil
							s.notFoundGets = 1 << 20
							return nil, false
						}
					})
				},
				Config:  config,
				Destroy: true,
				Check: func(*terraform.State) error {
					if remote := service.snapshot(); !remote.GetActive() {
						return fmt.Errorf("expected the destroy not to deactivate the configuration, got %v", remote)
					}
					return service.checkApplyCount(1)(nil)
				},
			},
		},
	})
}

func TestIDPConfigResourceRefreshRetriesWhileReadReportsConfigAbsent(t *testing.T) {
	service, server := startIDPConfigTestServer(t)
	config := idpConfigMetadata(server.URL)

	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: idpConfigProviderFactories(5 * time.Second),
		CheckDestroy:             service.checkDeactivated,
		Steps: []tfresource.TestStep{
			{Config: config},
			{
				PreConfig:        func() { service.update(func(s *idpConfigTestServer) { s.notFoundGets = 3 }) },
				Config:           config,
				ConfigPlanChecks: idpConfigEmptyPlan,
				Check: tfresource.ComposeAggregateTestCheckFunc(
					tfresource.TestCheckResourceAttr(idpConfigResourceAddress, "active", "true"),
					service.checkApplyCount(1),
				),
			},
		},
	})
}

func TestIDPConfigResourceDestroyRetriesWhileReadReportsConfigAbsent(t *testing.T) {
	service, server := startIDPConfigTestServer(t)
	config := idpConfigMetadata(server.URL)

	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: idpConfigProviderFactories(5 * time.Second),
		Steps: []tfresource.TestStep{
			{Config: config},
			{
				PreConfig: func() {
					service.update(func(s *idpConfigTestServer) {
						// The refresh sees the configuration and the destroy's
						// first reads do not.
						s.getHook = func(s *idpConfigTestServer) (*directoryv1alpha.IdpConfig, bool) {
							s.getHook = nil
							s.notFoundGets = 3
							return nil, false
						}
					})
				},
				Config:  config,
				Destroy: true,
				Check: tfresource.ComposeAggregateTestCheckFunc(
					service.checkDeactivated,
					service.checkApplyCount(2),
				),
			},
		},
	})
}

// staleInactiveReads answers every read with the stored configuration marked
// inactive, as a replica that has not seen its activation does.
func (s *idpConfigTestServer) staleInactiveReads() {
	s.update(func(s *idpConfigTestServer) {
		s.getHook = func(s *idpConfigTestServer) (*directoryv1alpha.IdpConfig, bool) {
			stale := proto.Clone(s.config).(*directoryv1alpha.IdpConfig)
			stale.Active = false
			return stale, true
		}
	})
}

func checkSingleWarning(t *testing.T, diagnostics diag.Diagnostics, summary string, details ...string) {
	t.Helper()
	if diagnostics.HasError() || len(diagnostics) != 1 || diagnostics[0].Severity() != diag.SeverityWarning || diagnostics[0].Summary() != summary {
		t.Fatalf("expected one %s warning, got %v", summary, diagnostics)
	}
	for _, detail := range append(details, idpConfigTestName, "may still be active") {
		if !strings.Contains(diagnostics[0].Detail(), detail) {
			t.Errorf("expected the warning to contain %q, got %q", detail, diagnostics[0].Detail())
		}
	}
}

// The acceptance tests cannot observe warnings, so these call the resource
// directly with state that has the configuration active.
func TestIDPConfigResourceWarnsWhenReadReportsActiveConfigInactive(t *testing.T) {
	t.Run("refresh records it inactive", func(t *testing.T) {
		service, server := startIDPConfigTestServer(t)
		service.update(func(s *idpConfigTestServer) { s.config = existingActiveIDPConfig() })
		service.staleInactiveReads()
		r := configuredIDPConfigResource(t, server.URL, iam.NewIDPConfigResource())
		resp := frameworkresource.ReadResponse{State: idpConfigResourceState(t, r, false)}
		r.Read(t.Context(), frameworkresource.ReadRequest{State: idpConfigResourceState(t, r, false)}, &resp)
		checkSingleWarning(t, resp.Diagnostics, "IdP Configuration Reported Inactive", "recorded it as inactive", "does not deactivate")
		var active types.Bool
		resp.Diagnostics.Append(resp.State.GetAttribute(t.Context(), path.Root("active"), &active)...)
		if active.ValueBool() {
			t.Errorf("expected state to record the configuration inactive")
		}
	})

	t.Run("destroy removes it from state without deactivating", func(t *testing.T) {
		service, server := startIDPConfigTestServer(t)
		service.update(func(s *idpConfigTestServer) { s.config = existingActiveIDPConfig() })
		service.staleInactiveReads()
		var gets atomic.Int32
		service.beforeGet = func() { gets.Add(1) }
		r := configuredIDPConfigResource(t, server.URL, iam.NewIDPConfigResource())
		resp := frameworkresource.DeleteResponse{State: idpConfigResourceState(t, r, false)}
		r.Delete(t.Context(), frameworkresource.DeleteRequest{State: idpConfigResourceState(t, r, false)}, &resp)
		checkSingleWarning(t, resp.Diagnostics, "IdP Configuration Not Active", "without deactivating it", "destroy it again")
		if err := service.checkActive(nil); err != nil {
			t.Error(err)
		}
		if err := service.checkApplyCount(0)(nil); err != nil {
			t.Error(err)
		}
		if got := gets.Load(); got != 1 {
			t.Errorf("expected one read, got %d", got)
		}
	})
}

func inactiveIDPConfigResourceState(t *testing.T, r frameworkresource.Resource) tfsdk.State {
	t.Helper()
	state := idpConfigResourceState(t, r, false)
	if diagnostics := state.SetAttribute(t.Context(), path.Root("active"), false); diagnostics.HasError() {
		t.Fatal(diagnostics)
	}
	return state
}

func TestIDPConfigResourceDoesNotWarnWhenStateHasConfigInactive(t *testing.T) {
	service, server := startIDPConfigTestServer(t)
	service.update(func(s *idpConfigTestServer) {
		s.config = existingActiveIDPConfig()
		s.config.Active = false
	})
	r := configuredIDPConfigResource(t, server.URL, iam.NewIDPConfigResource())

	t.Run("refresh", func(t *testing.T) {
		resp := frameworkresource.ReadResponse{State: inactiveIDPConfigResourceState(t, r)}
		r.Read(t.Context(), frameworkresource.ReadRequest{State: inactiveIDPConfigResourceState(t, r)}, &resp)
		if len(resp.Diagnostics) != 0 {
			t.Errorf("expected no diagnostics, got %v", resp.Diagnostics)
		}
	})

	t.Run("destroy", func(t *testing.T) {
		resp := frameworkresource.DeleteResponse{State: inactiveIDPConfigResourceState(t, r)}
		r.Delete(t.Context(), frameworkresource.DeleteRequest{State: inactiveIDPConfigResourceState(t, r)}, &resp)
		if len(resp.Diagnostics) != 0 {
			t.Errorf("expected no diagnostics, got %v", resp.Diagnostics)
		}
		if err := service.checkApplyCount(0)(nil); err != nil {
			t.Error(err)
		}
	})
}

// A configuration that another resource instance created in the same run
// exists even while reads report it absent, so a second create must not
// overwrite it.
func TestIDPConfigResourceRefusesSecondCreateWhileReadsReportFirstAbsent(t *testing.T) {
	service, server := startIDPConfigTestServer(t)
	service.update(func(s *idpConfigTestServer) {
		s.readHook = func(*idpConfigTestServer) (*directoryv1alpha.IdpConfig, error) {
			return nil, connect.Errorf(connect.CodeNotFound, "IdP configuration not found")
		}
	})
	config := idpConfigProviderOnly(server.URL) + `
resource "coreweave_iam_idp_config" "a" {
  organization_id = "a1b2c3"
  active          = false
  saml            = { metadata_url = "https://idp-a.example.com/metadata" }
}

resource "coreweave_iam_idp_config" "b" {
  organization_id = "a1b2c3"
  active          = false
  saml            = { metadata_url = "https://idp-b.example.com/metadata" }
  depends_on      = [coreweave_iam_idp_config.a]
}
`

	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: idpConfigProviderFactories(300 * time.Millisecond),
		CheckDestroy:             service.checkApplyCount(1),
		Steps: []tfresource.TestStep{{
			Config:      config,
			ExpectError: regexp.MustCompile(`(?s)Unable to Create IdP Configuration.*read\s+or\s+applied\s+it\s+earlier\s+in\s+this\s+run.*did\s+not\s+apply\s+any\s+changes`),
		}},
	})
	if remote := service.snapshot(); remote.GetWorkforceSaml().GetMetadataUrl() != "https://idp-a.example.com/metadata" {
		t.Errorf("expected the first configuration to be kept, got %v", remote)
	}
}

// A rejected apply leaves the configuration as it was, so it must not erase
// that this run activated it.
func TestIDPConfigResourceRefusesSecondCreateAfterRejectedUpdate(t *testing.T) {
	service, server := startIDPConfigTestServer(t)
	r := configuredIDPConfigResource(t, server.URL, iam.NewIDPConfigResource())
	plan := idpConfigResourceState(t, r, false)
	if diagnostics := plan.SetAttribute(t.Context(), path.Root("saml").AtName("metadata_url"), "https://idp.example.com/metadata"); diagnostics.HasError() {
		t.Fatal(diagnostics)
	}
	create := func() frameworkresource.CreateResponse {
		resp := frameworkresource.CreateResponse{State: plan}
		r.Create(t.Context(), frameworkresource.CreateRequest{Plan: tfsdk.Plan(plan)}, &resp)
		return resp
	}
	created := create()
	if created.Diagnostics.HasError() {
		t.Fatal(created.Diagnostics)
	}

	service.update(func(s *idpConfigTestServer) {
		s.validate = func(*directoryv1alpha.IdpConfig) error {
			return connect.Errorf(connect.CodeInvalidArgument, "certificate expired")
		}
	})
	changed := tfsdk.Plan(plan)
	if diagnostics := changed.SetAttribute(t.Context(), path.Root("saml").AtName("metadata_url"), "https://idp.example.com/other"); diagnostics.HasError() {
		t.Fatal(diagnostics)
	}
	updateResp := frameworkresource.UpdateResponse{State: created.State}
	r.Update(t.Context(), frameworkresource.UpdateRequest{Plan: changed, State: created.State}, &updateResp)
	if !updateResp.Diagnostics.HasError() {
		t.Fatalf("expected the update to be rejected, got %v", updateResp.Diagnostics)
	}

	service.staleInactiveReads()
	diagnostics := create().Diagnostics
	if !diagnostics.HasError() || !strings.Contains(diagnostics[0].Detail(), "earlier in this run") {
		t.Fatalf("expected the second create to be refused, got %v", diagnostics)
	}
	if err := service.checkApplyCount(1)(nil); err != nil {
		t.Error(err)
	}
}

func idpConfigResourcePlan(t *testing.T, r frameworkresource.Resource, metadataURL string) tfsdk.Plan {
	t.Helper()
	plan := idpConfigResourceState(t, r, false)
	if diagnostics := plan.SetAttribute(t.Context(), path.Root("saml").AtName("metadata_url"), metadataURL); diagnostics.HasError() {
		t.Fatal(diagnostics)
	}
	return tfsdk.Plan(plan)
}

// Destroying the previous object after its replacement was created, as with
// `create_before_destroy`, must leave the replacement active even while a read
// still reports the previous settings.
func TestIDPConfigResourceDestroyLeavesConfigActivatedEarlierInRunActive(t *testing.T) {
	service, server := startIDPConfigTestServer(t)
	service.update(func(s *idpConfigTestServer) { s.config = existingActiveIDPConfig() })
	previous := service.snapshot()
	state := refreshedIDPConfigResourceState(t, configuredIDPConfigResource(t, server.URL, iam.NewIDPConfigResource()))

	r := configuredIDPConfigResource(t, server.URL, iam.NewIDPConfigResource())
	plan := idpConfigResourcePlan(t, r, "https://idp-b.example.com/metadata")
	service.update(func(s *idpConfigTestServer) { s.notFoundGets = 1 })
	createResp := frameworkresource.CreateResponse{State: tfsdk.State(plan)}
	r.Create(t.Context(), frameworkresource.CreateRequest{Plan: plan}, &createResp)
	if createResp.Diagnostics.HasError() {
		t.Fatal(createResp.Diagnostics)
	}

	service.update(func(s *idpConfigTestServer) {
		s.getHook = func(*idpConfigTestServer) (*directoryv1alpha.IdpConfig, bool) {
			return proto.Clone(previous).(*directoryv1alpha.IdpConfig), true
		}
	})
	deleteResp := frameworkresource.DeleteResponse{State: state}
	r.Delete(t.Context(), frameworkresource.DeleteRequest{State: state}, &deleteResp)
	if deleteResp.Diagnostics.HasError() || len(deleteResp.Diagnostics) != 1 || deleteResp.Diagnostics[0].Summary() != "IdP Configuration Left Active" {
		t.Fatalf("expected one IdP Configuration Left Active warning, got %v", deleteResp.Diagnostics)
	}
	if err := service.checkApplyCount(1)(nil); err != nil {
		t.Error(err)
	}
	service.clearHooks()
	if remote := service.snapshot(); !remote.GetActive() || remote.GetWorkforceSaml().GetMetadataUrl() != "https://idp-b.example.com/metadata" {
		t.Errorf("expected the replacement to stay active, got %v", remote)
	}
}

// An update that reads its configuration as absent must leave it known to
// exist, so a create in the same run does not overwrite it.
func TestIDPConfigResourceRefusesCreateAfterUpdateReadsConfigAbsent(t *testing.T) {
	service, server := startIDPConfigTestServer(t)
	service.update(func(s *idpConfigTestServer) {
		s.config = existingActiveIDPConfig()
		s.config.GetWorkforceSaml().SamlGroupSyncEnabled = true
	})
	state := refreshedIDPConfigResourceState(t, configuredIDPConfigResource(t, server.URL, iam.NewIDPConfigResource()))
	previous := service.snapshot()
	service.update(func(s *idpConfigTestServer) {
		s.readHook = func(*idpConfigTestServer) (*directoryv1alpha.IdpConfig, error) {
			return nil, connect.Errorf(connect.CodeNotFound, "IdP configuration not found")
		}
	})

	r := configuredIDPConfigResource(t, server.URL, iam.NewIDPConfigResourceWithReadBackPolicy(200*time.Millisecond, testReadBackInitialDelay, testReadBackMaxDelay))
	updateResp := frameworkresource.UpdateResponse{State: state}
	r.Update(t.Context(), frameworkresource.UpdateRequest{Plan: tfsdk.Plan(state), State: state}, &updateResp)
	if !updateResp.Diagnostics.HasError() {
		t.Fatalf("expected the update to be refused, got %v", updateResp.Diagnostics)
	}

	plan := idpConfigResourcePlan(t, r, "https://idp-b.example.com/metadata")
	createResp := frameworkresource.CreateResponse{State: tfsdk.State(plan)}
	r.Create(t.Context(), frameworkresource.CreateRequest{Plan: plan}, &createResp)
	if !createResp.Diagnostics.HasError() || createResp.Diagnostics[0].Summary() != "Unable to Create IdP Configuration" {
		t.Fatalf("expected the create to be refused, got %v", createResp.Diagnostics)
	}
	if err := service.checkApplyCount(0)(nil); err != nil {
		t.Error(err)
	}
	if remote := service.snapshot(); !proto.Equal(remote, previous) {
		t.Errorf("expected the configuration unchanged, got %v", remote)
	}
}

// refreshedIDPConfigResourceState returns state as refreshing an import of
// the remote configuration leaves it.
func refreshedIDPConfigResourceState(t *testing.T, r frameworkresource.Resource) tfsdk.State {
	t.Helper()
	resp := frameworkresource.ReadResponse{State: idpConfigResourceState(t, r, true)}
	r.Read(t.Context(), frameworkresource.ReadRequest{State: idpConfigResourceState(t, r, true)}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatal(resp.Diagnostics)
	}
	return resp.State
}

func checkCanceledError(t *testing.T, diagnostics diag.Diagnostics) {
	t.Helper()
	if !diagnostics.HasError() {
		t.Fatalf("expected an error, got %v", diagnostics)
	}
	for _, d := range diagnostics {
		if !strings.Contains(d.Detail(), "context canceled") || strings.Contains(d.Summary()+d.Detail(), "not_found") || strings.Contains(d.Detail(), "still active") {
			t.Errorf("expected only a cancellation error, got %s: %s", d.Summary(), d.Detail())
		}
	}
}

// cancelOnSecondGet cancels the operation at the second GetIdpConfig call,
// either while the server handles it or, unless duringRead, shortly after the
// server answers it, while the provider waits to read again.
func cancelOnSecondGet(duringRead bool, cancel context.CancelFunc) func() {
	var gets atomic.Int32
	return func() {
		if gets.Add(1) != 2 {
			return
		}
		if duringRead {
			cancel()
		} else {
			time.AfterFunc(50*time.Millisecond, cancel)
		}
	}
}

// The acceptance tests cannot cancel an operation, so these call the
// resource directly and cancel it while it waits for a read to confirm the
// deactivation.
func TestIDPConfigResourceReportsCancellationDuringDeactivation(t *testing.T) {
	for name, duringRead := range map[string]bool{"during a read": true, "between reads": false} {
		t.Run(name, func(t *testing.T) {
			t.Run("destroy confirming it", func(t *testing.T) {
				service, server := startIDPConfigTestServer(t)
				service.update(func(s *idpConfigTestServer) { s.config = existingActiveIDPConfig() })
				r := configuredIDPConfigResource(t, server.URL, iam.NewIDPConfigResourceWithReadBackPolicy(5*time.Second, 300*time.Millisecond, 300*time.Millisecond))
				state := refreshedIDPConfigResourceState(t, r)
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				service.update(func(s *idpConfigTestServer) {
					s.emptyApplyResponse = true
					s.beforeGet = cancelOnSecondGet(duringRead, cancel)
					s.readHook = func(s *idpConfigTestServer) (*directoryv1alpha.IdpConfig, error) {
						if s.deactivations == 0 {
							return nil, nil
						}
						return nil, connect.Errorf(connect.CodeNotFound, "IdP configuration not found")
					}
				})
				resp := frameworkresource.DeleteResponse{State: state}
				r.Delete(ctx, frameworkresource.DeleteRequest{State: state}, &resp)
				checkCanceledError(t, resp.Diagnostics)
			})

			t.Run("replacement waiting for it to become visible", func(t *testing.T) {
				service, server := startIDPConfigTestServer(t)
				service.update(func(s *idpConfigTestServer) { s.config = existingActiveIDPConfig() })
				r := configuredIDPConfigResource(t, server.URL, iam.NewIDPConfigResourceWithReadBackPolicy(5*time.Second, 300*time.Millisecond, 300*time.Millisecond))
				state := refreshedIDPConfigResourceState(t, r)
				deleteResp := frameworkresource.DeleteResponse{State: state}
				r.Delete(t.Context(), frameworkresource.DeleteRequest{State: state}, &deleteResp)
				if deleteResp.Diagnostics.HasError() {
					t.Fatal(deleteResp.Diagnostics)
				}

				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				service.update(func(s *idpConfigTestServer) {
					s.getHook = func(s *idpConfigTestServer) (*directoryv1alpha.IdpConfig, bool) {
						stale := proto.Clone(s.config).(*directoryv1alpha.IdpConfig)
						stale.Active = true
						return stale, true
					}
					s.beforeGet = cancelOnSecondGet(duringRead, cancel)
				})
				createResp := frameworkresource.CreateResponse{State: state}
				r.Create(ctx, frameworkresource.CreateRequest{Plan: tfsdk.Plan(state)}, &createResp)
				checkCanceledError(t, createResp.Diagnostics)
				if err := service.checkApplyCount(1)(nil); err != nil {
					t.Error(err)
				}
			})
		})
	}
}

func TestIDPConfigResourceImportOfMissingConfigFails(t *testing.T) {
	service, server := startIDPConfigTestServer(t)
	config := idpConfigMetadata(server.URL)
	missing := regexp.MustCompile(`Cannot import non-existent remote object`)

	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
		CheckDestroy:             service.checkApplyCount(0),
		Steps: []tfresource.TestStep{
			{
				Config: config + `
import {
  to = coreweave_iam_idp_config.test
  id = "organizations/a1b2c3/idpConfigs/saml"
}
`,
				ExpectError: missing,
			},
			{
				Config:        config,
				ResourceName:  idpConfigResourceAddress,
				ImportState:   true,
				ImportStateId: idpConfigTestName,
				ExpectError:   missing,
			},
		},
	})
}

type idpConfigTestToken struct{}

func (idpConfigTestToken) Token(context.Context) (string, error) { return "test-token", nil }

func configuredIDPConfigResource(t *testing.T, endpoint string, resource frameworkresource.Resource) frameworkresource.ResourceWithConfigure {
	t.Helper()
	client, err := coreweave.NewClient(endpoint, "https://objects.example.test", 5*time.Second, idpConfigTestToken{}, "test-user-agent")
	if err != nil {
		t.Fatal(err)
	}
	r, ok := resource.(frameworkresource.ResourceWithConfigure)
	if !ok {
		t.Fatal("the IdP configuration resource does not accept provider data")
	}
	var resp frameworkresource.ConfigureResponse
	r.Configure(t.Context(), frameworkresource.ConfigureRequest{ProviderData: client}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatal(resp.Diagnostics)
	}
	return r
}

// idpConfigResourceState returns state for the test configuration as
// ImportState leaves it, or, unless imported, as a managed resource has it.
func idpConfigResourceState(t *testing.T, r frameworkresource.Resource, imported bool) tfsdk.State {
	t.Helper()
	var schemaResp frameworkresource.SchemaResponse
	r.Schema(t.Context(), frameworkresource.SchemaRequest{}, &schemaResp)
	state := tfsdk.State{Schema: schemaResp.Schema, Raw: tftypes.NewValue(schemaResp.Schema.Type().TerraformType(t.Context()), nil)}
	diagnostics := state.SetAttribute(t.Context(), path.Root("organization_id"), "a1b2c3")
	diagnostics.Append(state.SetAttribute(t.Context(), path.Root("name"), idpConfigTestName)...)
	if !imported {
		diagnostics.Append(state.SetAttribute(t.Context(), path.Root("active"), true)...)
	}
	if diagnostics.HasError() {
		t.Fatal(diagnostics)
	}
	return state
}

func checkIDPConfigNotFoundWarning(t *testing.T, diagnostics diag.Diagnostics, details ...string) {
	t.Helper()
	if diagnostics.HasError() || len(diagnostics) != 1 || diagnostics[0].Severity() != diag.SeverityWarning || diagnostics[0].Summary() != "IdP Configuration Not Found" {
		t.Fatalf("expected one IdP Configuration Not Found warning, got %v", diagnostics)
	}
	for _, detail := range append(details, idpConfigTestName, "may still exist and be active") {
		if !strings.Contains(diagnostics[0].Detail(), detail) {
			t.Errorf("expected the warning to contain %q, got %q", detail, diagnostics[0].Detail())
		}
	}
}

// The acceptance tests cannot observe warnings, so these call the resource
// directly against a server that has no configuration.
func TestIDPConfigResourceWarnsWhenReadReportsConfigAbsent(t *testing.T) {
	service, server := startIDPConfigTestServer(t)
	r := configuredIDPConfigResource(t, server.URL, iam.NewIDPConfigResourceWithReadBackPolicy(200*time.Millisecond, testReadBackInitialDelay, testReadBackMaxDelay))

	t.Run("refresh removes the resource from state", func(t *testing.T) {
		resp := frameworkresource.ReadResponse{State: idpConfigResourceState(t, r, false)}
		r.Read(t.Context(), frameworkresource.ReadRequest{State: idpConfigResourceState(t, r, false)}, &resp)
		if !resp.State.Raw.IsNull() {
			t.Fatalf("expected the resource removed from state, got %v", resp.State.Raw)
		}
		checkIDPConfigNotFoundWarning(t, resp.Diagnostics, "removed it from state", "terraform import <resource-address> "+idpConfigTestName)
	})

	t.Run("import leaves the report to Terraform", func(t *testing.T) {
		service, server := startIDPConfigTestServer(t)
		var gets atomic.Int32
		service.beforeGet = func() { gets.Add(1) }
		r := configuredIDPConfigResource(t, server.URL, iam.NewIDPConfigResource())
		resp := frameworkresource.ReadResponse{State: idpConfigResourceState(t, r, true)}
		r.Read(t.Context(), frameworkresource.ReadRequest{State: idpConfigResourceState(t, r, true)}, &resp)
		if !resp.State.Raw.IsNull() {
			t.Fatalf("expected the resource removed from state, got %v", resp.State.Raw)
		}
		if len(resp.Diagnostics) != 0 {
			t.Fatalf("expected no diagnostics, got %v", resp.Diagnostics)
		}
		if got := gets.Load(); got != 1 {
			t.Fatalf("expected one read, got %d", got)
		}
	})

	t.Run("destroy succeeds without deactivating", func(t *testing.T) {
		resp := frameworkresource.DeleteResponse{State: idpConfigResourceState(t, r, false)}
		r.Delete(t.Context(), frameworkresource.DeleteRequest{State: idpConfigResourceState(t, r, false)}, &resp)
		checkIDPConfigNotFoundWarning(t, resp.Diagnostics, "without deactivating it", "deactivate it outside Terraform", "destroy it again")
		if err := service.checkApplyCount(0)(nil); err != nil {
			t.Fatal(err)
		}
	})
}

func TestIDPConfigResourceRemoteWithoutSettings(t *testing.T) {
	service, server := startIDPConfigTestServer(t)
	config := idpConfigMetadata(server.URL)
	clearSettings := func(active bool) func() {
		return func() {
			service.update(func(s *idpConfigTestServer) {
				s.config = &directoryv1alpha.IdpConfig{Name: idpConfigTestName, OrgId: "a1b2c3", Active: active}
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
				ResourceName:  idpConfigResourceAddress,
				ImportState:   true,
				ImportStateId: idpConfigTestName,
				ImportStateCheck: func(states []*terraform.InstanceState) error {
					if len(states) != 1 || states[0].Attributes["saml.metadata_url"] != "" || states[0].Attributes["active"] != "false" {
						return fmt.Errorf("expected an imported configuration without settings, got %v", states)
					}
					return nil
				},
			},
			{
				Config: config,
				Check: tfresource.ComposeAggregateTestCheckFunc(
					tfresource.TestCheckResourceAttr(idpConfigResourceAddress, "saml.metadata_url", "https://idp.example.com/metadata"),
					service.checkActive,
				),
			},
			{Config: config, ConfigPlanChecks: idpConfigEmptyPlan},
			{
				PreConfig: clearSettings(false),
				Config:    config,
				Destroy:   true,
				Check:     service.checkApplyCount(2),
			},
		},
	})
}

func TestIDPConfigResourceDestroyReportsActiveConfigWithoutSettings(t *testing.T) {
	service, server := startIDPConfigTestServer(t)
	config := idpConfigMetadata(server.URL)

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
					service.update(func(s *idpConfigTestServer) {
						s.config = &directoryv1alpha.IdpConfig{Name: idpConfigTestName, OrgId: "a1b2c3", Active: true}
					})
				},
				Config:      config,
				Destroy:     true,
				ExpectError: regexp.MustCompile(`(?s)Unable to Deactivate IdP Configuration.*terraform\s+apply`),
			},
			{
				Config: config,
				Check: tfresource.ComposeAggregateTestCheckFunc(
					tfresource.TestCheckResourceAttr(idpConfigResourceAddress, "saml.metadata_url", "https://idp.example.com/metadata"),
					service.checkApplyCount(2),
				),
			},
		},
	})
}

func TestIDPConfigResourceDestroyPreservesRemoteSettings(t *testing.T) {
	const rotatedURL = "https://rotated.example.com/metadata"

	t.Run("rotated metadata URL", func(t *testing.T) {
		service, server := startIDPConfigTestServer(t)
		config := idpConfigMetadata(server.URL)

		tfresource.UnitTest(t, tfresource.TestCase{
			ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
			CheckDestroy: func(*terraform.State) error {
				remote := service.snapshot()
				if remote.GetActive() || remote.GetWorkforceSaml().GetMetadataUrl() != rotatedURL {
					return fmt.Errorf("expected destroy to deactivate without rewriting remote settings, got %v", remote)
				}
				return nil
			},
			Steps: []tfresource.TestStep{
				{Config: config},
				{
					PreConfig: func() {
						service.update(func(s *idpConfigTestServer) { s.config.GetWorkforceSaml().MetadataUrl = rotatedURL })
					},
					Config:  config,
					Destroy: true,
				},
			},
		})
	})

	// The console can store an IdP entity ID beside a metadata URL, and login
	// uses it to choose the IdP in the metadata. The API rejects a request
	// with both, so deactivating through it would erase the entity ID.
	t.Run("entity ID stored beside metadata URL", func(t *testing.T) {
		service, server := startIDPConfigTestServer(t)
		config := idpConfigMetadata(server.URL)
		var stored *directoryv1alpha.IdpConfig

		tfresource.UnitTest(t, tfresource.TestCase{
			ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
			CheckDestroy: func(*terraform.State) error {
				remote := service.snapshot()
				if remote.GetActive() || remote.GetWorkforceSaml().GetIdpEntityId() != "https://console.example.com/entity" {
					return fmt.Errorf("expected the configuration deactivated outside Terraform with its entity ID, got %v", remote)
				}
				return service.checkApplyCount(1)(nil)
			},
			Steps: []tfresource.TestStep{
				{Config: config},
				{
					PreConfig: func() {
						service.update(func(s *idpConfigTestServer) {
							s.config.GetWorkforceSaml().MetadataUrl = rotatedURL
							s.config.GetWorkforceSaml().IdpEntityId = "https://console.example.com/entity"
							stored = proto.Clone(s.config).(*directoryv1alpha.IdpConfig)
						})
					},
					Config:      config,
					Destroy:     true,
					ExpectError: regexp.MustCompile(`(?s)Unable to Deactivate IdP Configuration.*alongside\s+its\s+metadata\s+URL.*retained\s+the\s+resource\s+in\s+state.*outside\s+Terraform.*terraform\s+state\s+rm`),
				},
				{
					PreConfig: func() {
						if remote := service.snapshot(); !proto.Equal(remote, stored) {
							t.Fatalf("the refused destroy changed the remote configuration: %v", remote)
						}
						service.update(func(s *idpConfigTestServer) { s.config.Active = false })
					},
					Config:  config,
					Destroy: true,
				},
			},
		})
	})
}

func TestIDPConfigResourceAcceptsServerDerivedURLChanges(t *testing.T) {
	service, server := startIDPConfigTestServer(t)
	service.rotateServiceProvider = true
	metadata := idpConfigMetadata(server.URL)
	manual := idpConfigManual(server.URL)

	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
		CheckDestroy:             service.checkDeactivated,
		Steps: []tfresource.TestStep{
			{
				Config: metadata,
				Check: tfresource.ComposeAggregateTestCheckFunc(
					tfresource.TestCheckResourceAttr(idpConfigResourceAddress, "saml_service_provider.acs_url", "https://api.coreweave.test/saml/acs/1"),
					tfresource.TestCheckResourceAttr(idpConfigResourceAddress, "saml_service_provider.sp_entity_id", "https://api.coreweave.test/saml/metadata/1"),
				),
			},
			{Config: metadata, ConfigPlanChecks: idpConfigEmptyPlan},
			{
				Config: manual,
				ConfigPlanChecks: tfresource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(idpConfigResourceAddress, plancheck.ResourceActionUpdate),
					plancheck.ExpectUnknownValue(idpConfigResourceAddress, tfjsonpath.New("saml_service_provider")),
				}},
				Check: tfresource.ComposeAggregateTestCheckFunc(
					tfresource.TestCheckResourceAttr(idpConfigResourceAddress, "saml_service_provider.acs_url", "https://api.coreweave.test/saml/acs/2"),
					tfresource.TestCheckResourceAttr(idpConfigResourceAddress, "saml_service_provider.sp_entity_id", "https://api.coreweave.test/saml/metadata/2"),
				),
			},
			{Config: manual, ConfigPlanChecks: idpConfigEmptyPlan},
			{
				// A change made by the service outside an apply is recorded by
				// refresh without planning an update.
				PreConfig: func() {
					service.update(func(s *idpConfigTestServer) {
						s.config.GetWorkforceSaml().AcsUrl = "https://api.coreweave.test/saml/acs/moved"
						s.config.GetWorkforceSaml().SpEntityId = ""
					})
				},
				Config:           manual,
				ConfigPlanChecks: idpConfigEmptyPlan,
				Check: tfresource.ComposeAggregateTestCheckFunc(
					tfresource.TestCheckResourceAttr(idpConfigResourceAddress, "saml_service_provider.acs_url", "https://api.coreweave.test/saml/acs/moved"),
					tfresource.TestCheckNoResourceAttr(idpConfigResourceAddress, "saml_service_provider.sp_entity_id"),
					service.checkApplyCount(2),
				),
			},
		},
	})
}

// ignore_changes = [saml] copies the prior saml object into the
// configuration, which must not pin the server-derived values.
func TestIDPConfigResourceIgnoreChangesSAMLAcceptsServerDerivedURLChanges(t *testing.T) {
	tests := map[string]string{
		"whole saml object": "saml",
		"saml attributes":   "saml.metadata_url, saml.idp_entity_id, saml.sso_url, saml.idp_security_certificate, saml.want_assertion_signed",
	}
	for name, ignore := range tests {
		t.Run(name, func(t *testing.T) {
			service, server := startIDPConfigTestServer(t)
			service.rotateServiceProvider = true
			config := func(active bool, ignore string) string {
				return idpConfig(server.URL, samlBody(active, `    metadata_url = "https://idp.example.com/metadata"`)+`
  lifecycle {
    ignore_changes = [`+ignore+`]
  }
`)
			}

			tfresource.UnitTest(t, tfresource.TestCase{
				ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
				CheckDestroy:             service.checkDeactivated,
				Steps: []tfresource.TestStep{
					{Config: config(false, ignore)},
					{
						Config: config(true, ignore),
						ConfigPlanChecks: tfresource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
							plancheck.ExpectResourceAction(idpConfigResourceAddress, plancheck.ResourceActionUpdate),
							plancheck.ExpectUnknownValue(idpConfigResourceAddress, tfjsonpath.New("saml_service_provider")),
						}},
						Check: tfresource.ComposeAggregateTestCheckFunc(
							tfresource.TestCheckResourceAttr(idpConfigResourceAddress, "active", "true"),
							tfresource.TestCheckResourceAttr(idpConfigResourceAddress, "saml_service_provider.acs_url", "https://api.coreweave.test/saml/acs/2"),
							tfresource.TestCheckResourceAttr(idpConfigResourceAddress, "saml_service_provider.sp_entity_id", "https://api.coreweave.test/saml/metadata/2"),
						),
					},
					{Config: config(true, ignore), ConfigPlanChecks: idpConfigEmptyPlan},
				},
			})
		})
	}
}

// Destroy treats the configuration as Terraform's when the configurable
// settings match, whatever service provider values the service reports.
func TestIDPConfigResourceDestroyIgnoresServiceProviderChanges(t *testing.T) {
	service, server := startIDPConfigTestServer(t)

	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
		CheckDestroy:             service.checkDeactivated,
		Steps: []tfresource.TestStep{
			{Config: idpConfigMetadata(server.URL)},
			{
				PreConfig: func() {
					service.changeOnSecondGet(func(config *directoryv1alpha.IdpConfig) {
						config.GetWorkforceSaml().AcsUrl = "https://api.coreweave.test/saml/acs/moved"
						config.GetWorkforceSaml().SpEntityId = "https://api.coreweave.test/saml/metadata/moved"
					})
				},
				Config: idpConfigProviderOnly(server.URL),
				Check: tfresource.ComposeAggregateTestCheckFunc(
					service.checkDeactivated,
					service.checkApplyCount(2),
				),
			},
		},
	})
}

func TestIDPConfigResourceToleratesServerNormalization(t *testing.T) {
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
		return idpConfig(endpoint, samlBody(true, `
    idp_entity_id            = "https://idp.example.com/entity"
    sso_url                  = "https://idp.example.com/sso "
    idp_security_certificate = <<-EOT
      -----BEGIN CERTIFICATE-----
      MIIBszCCAVmgAwIBAgIU
      -----END CERTIFICATE-----
    EOT`))
	}
	tests := map[string]struct {
		normalize func(*directoryv1alpha.IdpConfig)
		config    func(endpoint string) string
		attribute string
		want      string
	}{
		"certificate trailing newline": {
			normalize: trimCertificate,
			config:    func(endpoint string) string { return idpConfigActiveManual(endpoint, samlTestCertificate+"\n") },
			attribute: "saml.idp_security_certificate",
			want:      samlTestCertificate + "\n",
		},
		"certificate heredoc and SSO URL whitespace": {
			normalize: func(config *directoryv1alpha.IdpConfig) { trimCertificate(config); trimURLs(config) },
			config:    heredocCertificate,
			attribute: "saml.sso_url",
			want:      "https://idp.example.com/sso ",
		},
		"metadata URL whitespace": {
			normalize: trimURLs,
			config: func(endpoint string) string {
				return idpConfig(endpoint, samlBody(true, `    metadata_url = "https://idp.example.com/metadata "`))
			},
			attribute: "saml.metadata_url",
			want:      "https://idp.example.com/metadata ",
		},
		"single-line certificate rewrapped": {
			normalize: reencodeCertificate,
			config:    func(endpoint string) string { return idpConfigActiveManual(endpoint, samlSingleLineCertificate()) },
			attribute: "saml.idp_security_certificate",
			want:      samlSingleLineCertificate(),
		},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			service, server := startIDPConfigTestServer(t)
			service.normalize = test.normalize
			config := test.config(server.URL)

			tfresource.UnitTest(t, tfresource.TestCase{
				ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
				CheckDestroy:             service.checkDeactivated,
				Steps: []tfresource.TestStep{
					{
						Config: config,
						Check: tfresource.ComposeAggregateTestCheckFunc(
							tfresource.TestCheckResourceAttr(idpConfigResourceAddress, test.attribute, test.want),
							service.checkApplyCount(1),
						),
					},
					{Config: config, ConfigPlanChecks: idpConfigEmptyPlan},
					{RefreshState: true},
					{Config: config, ConfigPlanChecks: idpConfigEmptyPlan, Check: service.checkApplyCount(1)},
				},
			})
		})
	}
}

func TestIDPConfigResourceRefreshKeepsEquivalentRemoteValues(t *testing.T) {
	service, server := startIDPConfigTestServer(t)
	config := idpConfigActiveManual(server.URL, samlTestCertificate)

	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
		CheckDestroy:             service.checkDeactivated,
		Steps: []tfresource.TestStep{
			{Config: config},
			{
				PreConfig: func() {
					service.update(func(s *idpConfigTestServer) {
						details := s.config.GetWorkforceSaml()
						details.IdpSecurityCertificate = strings.ReplaceAll(samlTestCertificate, "\n", "\r\n") + "\r\n"
						details.SsoUrl += "\n"
					})
				},
				Config:           config,
				ConfigPlanChecks: idpConfigEmptyPlan,
				Check:            tfresource.TestCheckResourceAttr(idpConfigResourceAddress, "saml.idp_security_certificate", samlTestCertificate),
			},
			{
				PreConfig: func() {
					service.update(func(s *idpConfigTestServer) {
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

func TestIDPConfigResourceDetectsDamagedCertificateBlockDrift(t *testing.T) {
	managed := samlSingleLineCertificate()
	damaged := "-----BEGIN CERTIFICATE-----\nMIIBszCCAVmgAwIBAgIU\n" + managed
	service, server := startIDPConfigTestServer(t)
	config := idpConfigActiveManual(server.URL, managed)

	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
		CheckDestroy:             service.checkDeactivated,
		Steps: []tfresource.TestStep{
			{Config: config},
			{
				PreConfig: func() {
					service.update(func(s *idpConfigTestServer) { s.config.GetWorkforceSaml().IdpSecurityCertificate = damaged })
				},
				Config:             config,
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
			{Config: config, Check: service.checkApplyCount(2)},
		},
	})
}

func TestIDPConfigResourceRejectsInvalidProvisioning(t *testing.T) {
	service, server := startIDPConfigTestServer(t)
	blank := `must\s+not\s+be\s+empty\s+or\s+contain\s+only\s+whitespace`
	manual := func(entityID, ssoURL, certificate string) string {
		return fmt.Sprintf("idp_entity_id = \"%s\"\n  sso_url = \"%s\"\n  idp_security_certificate = \"%s\"", entityID, ssoURL, certificate)
	}
	tests := map[string]struct {
		// body replaces the default resource body built from saml.
		body string
		saml string
		err  string
	}{
		"missing saml": {
			body: "  active = true\n",
			err:  `The argument "saml" is required`,
		},
		"empty saml": {
			saml: "",
			err:  `(?s)not\s+configured:\s+\[saml\.metadata_url,saml\.idp_entity_id,saml\.sso_url,saml\.idp_security_certificate\]`,
		},
		"both metadata and manual": {
			saml: `metadata_url = "https://idp.example.com/metadata"
  idp_entity_id = "https://idp.example.com/entity"
  sso_url = "https://idp.example.com/sso"
  idp_security_certificate = "certificate"`,
			err: `(?s)cannot\s+be\s+configured\s+together:\s+\[saml\.metadata_url,saml\.idp_entity_id,saml\.sso_url,saml\.idp_security_certificate\]`,
		},
		"incomplete manual": {
			saml: `idp_entity_id = "https://idp.example.com/entity"`,
			err:  `(?s)must be configured together.*saml\.sso_url`,
		},
		"whitespace-only certificate": {
			saml: `idp_entity_id = "https://idp.example.com/entity"
  sso_url = "https://idp.example.com/sso"
  idp_security_certificate = "\n"`,
			err: `saml\.idp_security_certificate\s+must\s+not\s+be\s+empty\s+or\s+contain\s+only\s+whitespace`,
		},
		"whitespace-only metadata URL": {
			saml: `metadata_url = "  "`,
			err:  `saml\.metadata_url\s+` + blank,
		},
		"metadata URL too long": {
			saml: fmt.Sprintf(`metadata_url = "https://idp.example.com/%s"`, strings.Repeat("a", 1024)),
			err:  `(?s)saml\.metadata_url.*between 1 and 1024`,
		},
		"no-break space metadata URL":      {saml: `metadata_url = "\u00a0"`, err: blank},
		"vertical tab metadata URL":        {saml: `metadata_url = "\u000b"`, err: blank},
		"next line metadata URL":           {saml: `metadata_url = "\u0085"`, err: blank},
		"em space entity ID":               {saml: manual(`\u2003`, "https://idp.example.com/sso", "certificate"), err: blank},
		"ideographic space SSO URL":        {saml: manual("https://idp.example.com/entity", `\u3000`, "certificate"), err: blank},
		"no-break space certificate":       {saml: manual("https://idp.example.com/entity", "https://idp.example.com/sso", `\u00a0\n`), err: blank},
		"line separator certificate":       {saml: manual("https://idp.example.com/entity", "https://idp.example.com/sso", `\u2028`), err: blank},
		"metadata URL without scheme":      {saml: `metadata_url = "idp.example.com/metadata"`, err: `(?s)saml\.metadata_url\s+must\s+be\s+an\s+absolute\s+HTTP\s+or\s+HTTPS\s+URL\s+with\s+a\s+host`},
		"metadata URL with another scheme": {saml: `metadata_url = "ftp://idp.example.com/metadata"`, err: `(?s)saml\.metadata_url\s+must\s+be\s+an\s+absolute\s+HTTP\s+or\s+HTTPS\s+URL`},
		"SSO URL without scheme":           {saml: manual("urn:example:idp", "idp.example.com/sso", "certificate"), err: `(?s)saml\.sso_url\s+must\s+be\s+an\s+absolute\s+HTTP\s+or\s+HTTPS\s+URL\s+with\s+a\s+host`},
		"SSO URL without host":             {saml: manual("urn:example:idp", "https:///sso", "certificate"), err: `(?s)saml\.sso_url\s+must\s+be\s+an\s+absolute\s+HTTP\s+or\s+HTTPS\s+URL\s+with\s+a\s+host`},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			body := test.body
			if body == "" {
				body = samlBody(true, test.saml)
			}
			config := idpConfig(server.URL, body)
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

// A URL the API would reject must fail while planning a replacement, before
// destroying the previous object deactivates single sign-on. A URN entity ID
// stays valid.
func TestIDPConfigResourceReplacementRejectsInvalidURLBeforeDeactivating(t *testing.T) {
	tests := map[string]struct {
		valid, invalid string
		err            string
	}{
		"metadata URL": {
			valid:   `metadata_url = "https://idp.example.com/metadata"`,
			invalid: `metadata_url = "idp.example.com/metadata"`,
			err:     `saml\.metadata_url`,
		},
		"metadata URL with a trailing newline": {
			valid:   `metadata_url = "https://idp.example.com/metadata"`,
			invalid: `metadata_url = "https://idp.example.com/metadata\n"`,
			err:     `saml\.metadata_url`,
		},
		"SSO URL": {
			valid: fmt.Sprintf(`idp_entity_id = "urn:example:idp"
    sso_url = "https://idp.example.com/sso"
    idp_security_certificate = %q`, samlTestCertificate),
			invalid: fmt.Sprintf(`idp_entity_id = "urn:example:idp"
    sso_url = "idp.example.com/sso"
    idp_security_certificate = %q`, samlTestCertificate),
			err: `saml\.sso_url`,
		},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			service, server := startIDPConfigTestServer(t)
			tfresource.UnitTest(t, tfresource.TestCase{
				ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
				CheckDestroy:             service.checkDeactivated,
				Steps: []tfresource.TestStep{
					{Config: idpConfig(server.URL, samlBody(true, test.valid))},
					{
						Taint:       []string{idpConfigResourceAddress},
						Config:      idpConfig(server.URL, samlBody(true, test.invalid)),
						ExpectError: regexp.MustCompile(`(?s)` + test.err + `\s+must\s+be\s+an\s+absolute\s+HTTP\s+or\s+HTTPS\s+URL\s+with\s+a\s+host`),
					},
					{
						PreConfig: func() {
							if err := service.checkActive(nil); err != nil {
								t.Error(err)
							}
							if err := service.checkApplyCount(1)(nil); err != nil {
								t.Error(err)
							}
						},
						Config: idpConfig(server.URL, samlBody(true, test.valid)),
					},
				},
			})
		})
	}
}

func TestIDPConfigResourceDetectsTrailingSlashDrift(t *testing.T) {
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
			service, server := startIDPConfigTestServer(t)
			config := idpConfig(server.URL, samlBody(true, fmt.Sprintf(`
    idp_entity_id            = %q
    sso_url                  = %q
    idp_security_certificate = "test-certificate"`, test.entityID, test.ssoURL)))

			tfresource.UnitTest(t, tfresource.TestCase{
				ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
				CheckDestroy:             service.checkDeactivated,
				Steps: []tfresource.TestStep{
					{Config: config},
					{
						PreConfig:          func() { service.update(func(s *idpConfigTestServer) { test.drift(s.config.GetWorkforceSaml()) }) },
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

func TestIDPConfigResourceRecoversMismatchedUpdateResponse(t *testing.T) {
	previousRevision := func(s *idpConfigTestServer, input *directoryv1alpha.IdpConfig) (*directoryv1alpha.IdpConfig, bool) {
		previous := proto.Clone(s.config).(*directoryv1alpha.IdpConfig)
		s.applyHook = nil
		if _, err := s.store(input); err != nil {
			panic(err)
		}
		return previous, true
	}
	manual := func(certificate string) string {
		return samlBody(true, fmt.Sprintf(`
    idp_entity_id            = "https://idp.example.com/entity"
    sso_url                  = "https://idp.example.com/sso"
    idp_security_certificate = %q`, certificate))
	}
	tests := map[string]struct{ before, after string }{
		"metadata URL": {
			before: samlBody(true, `    metadata_url = "https://idp.example.com/metadata-v1"`),
			after:  samlBody(true, `    metadata_url = "https://idp.example.com/metadata-v2"`),
		},
		"want_assertion_signed": {
			before: samlBody(true, `    metadata_url = "https://idp.example.com/metadata"`),
			after:  samlBody(true, "    metadata_url = \"https://idp.example.com/metadata\"\n    want_assertion_signed = true"),
		},
		"certificate": {before: manual("old-certificate"), after: manual("new-certificate")},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			service, server := startIDPConfigTestServer(t)
			after := idpConfig(server.URL, test.after)

			tfresource.UnitTest(t, tfresource.TestCase{
				ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
				CheckDestroy:             service.checkDeactivated,
				Steps: []tfresource.TestStep{
					{Config: idpConfig(server.URL, test.before)},
					{
						PreConfig: func() { service.update(func(s *idpConfigTestServer) { s.applyHook = previousRevision }) },
						Config:    after,
						Check:     service.checkApplyCount(2),
					},
					{Config: after, ConfigPlanChecks: idpConfigEmptyPlan, Check: service.checkApplyCount(2)},
				},
			})
		})
	}
}

func TestIDPConfigResourceUpdateReportsMismatchedResult(t *testing.T) {
	tests := map[string]struct {
		readBack func(s *idpConfigTestServer)
		err      string
	}{
		"read-back has the prior settings": {
			readBack: func(*idpConfigTestServer) {},
			err:      `(?s)Unexpected API Response.*metadata URL does not match.*saved\s+the\s+configuration\s+the\s+API\s+reported`,
		},
		"read-back is invalid": {
			readBack: func(s *idpConfigTestServer) {
				s.getHook = func(s *idpConfigTestServer) (*directoryv1alpha.IdpConfig, bool) {
					s.getHook = nil
					return nil, true
				}
			},
			err: `(?s)Unexpected API Response.*kept\s+the\s+prior\s+state`,
		},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			service, server := startIDPConfigTestServer(t)
			before := idpConfig(server.URL, samlBody(true, `    metadata_url = "https://idp.example.com/metadata-v1"`))
			after := idpConfig(server.URL, samlBody(true, "    metadata_url = \"https://idp.example.com/metadata-v2\"\n    want_assertion_signed = true"))

			tfresource.UnitTest(t, tfresource.TestCase{
				ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
				CheckDestroy:             service.checkDeactivated,
				Steps: []tfresource.TestStep{
					{Config: before},
					{
						PreConfig: func() {
							service.update(func(s *idpConfigTestServer) {
								s.applyHook = func(s *idpConfigTestServer, _ *directoryv1alpha.IdpConfig) (*directoryv1alpha.IdpConfig, bool) {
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
							tfresource.TestCheckResourceAttr(idpConfigResourceAddress, "saml.metadata_url", "https://idp.example.com/metadata-v2"),
							service.checkApplyCount(3),
						),
					},
				},
			})
		})
	}
}

// idpConfigStatePath finds the state file of the test working directory under
// dir, which must be the TF_ACC_TEMP_DIR of the test.
func idpConfigStatePath(t *testing.T, dir string) string {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(dir, "*", "work*", "terraform.tfstate"))
	if err != nil || len(paths) != 1 {
		t.Fatalf("expected one state file under %s, got %v (%v)", dir, paths, err)
	}
	return paths[0]
}

// savedIDPConfigAttributes returns the attributes Terraform saved for the
// resource, without refreshing them. Attributes of saml and
// saml_service_provider are keyed by their path, such as saml.metadata_url.
func savedIDPConfigAttributes(t *testing.T, dir string) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(idpConfigStatePath(t, dir))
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
	attributes := state.Resources[0].Instances[0].Attributes
	for _, object := range []string{"saml", "saml_service_provider"} {
		if nested, ok := attributes[object].(map[string]any); ok {
			for name, value := range nested {
				attributes[object+"."+name] = value
			}
		}
	}
	return attributes
}

// untaintIDPConfig does what `terraform untaint` does, which the test
// framework has no step for.
func untaintIDPConfig(t *testing.T, dir string) {
	t.Helper()
	editIDPConfigState(t, dir, func(state map[string]any) {
		for _, resource := range state["resources"].([]any) {
			for _, instance := range resource.(map[string]any)["instances"].([]any) {
				delete(instance.(map[string]any), "status")
			}
		}
	})
}

// removeIDPConfigFromState does what `terraform state rm` does, which the
// test framework has no step for.
func removeIDPConfigFromState(t *testing.T, dir string) {
	t.Helper()
	editIDPConfigState(t, dir, func(state map[string]any) { state["resources"] = []any{} })
}

func editIDPConfigState(t *testing.T, dir string, edit func(state map[string]any)) {
	t.Helper()
	path := idpConfigStatePath(t, dir)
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

func TestIDPConfigResourceFailedApplySavesReportedConfig(t *testing.T) {
	tests := map[string]struct {
		before, after string
		normalize     func(*directoryv1alpha.IdpConfig)
		err           string
	}{
		"create left inactive": {
			after:     samlBody(true, `    metadata_url = "https://idp.example.com/metadata"`),
			normalize: func(config *directoryv1alpha.IdpConfig) { config.Active = false },
			err:       `(?s)Unable to Recover IdP Configuration After Creation.*active is false, expected true.*saved\s+the\s+configuration\s+the\s+API\s+reported.*inactive,\s+so\s+the\s+next\s+apply\s+will\s+replace\s+it.*terraform\s+untaint`,
		},
		"create activated": {
			after:     samlBody(false, `    metadata_url = "https://idp.example.com/metadata"`),
			normalize: func(config *directoryv1alpha.IdpConfig) { config.Active = true },
			err:       `(?s)Unable to Recover IdP Configuration After Creation.*active is true, expected false.*next\s+apply\s+will\s+deactivate\s+single\s+sign-on`,
		},
		"activating update drops want_assertion_signed": {
			before:    samlBody(false, `    metadata_url = "https://idp.example.com/metadata-v1"`),
			after:     samlBody(true, "    metadata_url = \"https://idp.example.com/metadata-v2\"\n    want_assertion_signed = true"),
			normalize: func(config *directoryv1alpha.IdpConfig) { config.GetWorkforceSaml().WantAssertionSigned = false },
			err:       `(?s)Unexpected API Response.*saml\.want_assertion_signed.*saved\s+the\s+configuration\s+the\s+API\s+reported`,
		},
		"update lowercases host": {
			before: samlBody(true, `    metadata_url = "https://idp.example.com/metadata-v1"`),
			after:  samlBody(true, `    metadata_url = "https://IdP.example.com/metadata-v2"`),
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
			service, server := startIDPConfigTestServer(t)
			after := idpConfig(server.URL, test.after)
			var steps []tfresource.TestStep
			if test.before != "" {
				steps = append(steps, tfresource.TestStep{Config: idpConfig(server.URL, test.before)})
			}
			steps = append(steps,
				tfresource.TestStep{
					PreConfig:   func() { service.update(func(s *idpConfigTestServer) { s.normalize = test.normalize }) },
					Config:      after,
					ExpectError: regexp.MustCompile(test.err),
				},
				tfresource.TestStep{
					PreConfig: func() {
						saved := savedIDPConfigAttributes(t, workDir)
						remote := service.snapshot()
						details := remote.GetWorkforceSaml()
						if saved["active"] != remote.GetActive() || saved["saml.metadata_url"] != details.GetMetadataUrl() || saved["saml.want_assertion_signed"] != details.GetWantAssertionSigned() {
							t.Errorf("saved active=%v metadata_url=%v want_assertion_signed=%v, but the API reported %v", saved["active"], saved["saml.metadata_url"], saved["saml.want_assertion_signed"], remote)
						}
						service.update(func(s *idpConfigTestServer) { s.normalize = nil })
					},
					Config:             after,
					PlanOnly:           true,
					ExpectNonEmptyPlan: true,
				},
			)

			// The post-test destroy does not refresh, so it deactivates single
			// sign-on only if the failed apply saved what the API reported.
			tfresource.UnitTest(t, tfresource.TestCase{
				ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
				CheckDestroy:             service.checkDeactivated,
				Steps:                    steps,
			})
		})
	}
}

func TestIDPConfigResourceRecoversTaintedCreateWithIncompleteRemote(t *testing.T) {
	workDir := t.TempDir()
	t.Setenv("TF_ACC_TEMP_DIR", workDir)
	service, server := startIDPConfigTestServer(t)
	service.applyHook = func(s *idpConfigTestServer, input *directoryv1alpha.IdpConfig) (*directoryv1alpha.IdpConfig, bool) {
		s.applyHook = nil
		stored := proto.Clone(input).(*directoryv1alpha.IdpConfig)
		stored.GetWorkforceSaml().IdpSecurityCertificate = ""
		if _, err := s.store(stored); err != nil {
			panic(err)
		}
		return nil, true
	}
	config := idpConfigActiveManual(server.URL, samlTestCertificate)
	refused := regexp.MustCompile(`(?s)Unable to Deactivate IdP Configuration.*terraform\s+untaint`)

	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
		CheckDestroy:             service.checkDeactivated,
		Steps: []tfresource.TestStep{
			{
				Config:      config,
				ExpectError: regexp.MustCompile(`(?s)Unable to Recover IdP Configuration After Creation.*without\s+complete\s+provisioning\s+settings.*terraform\s+untaint.*terraform\s+apply`),
			},
			{Config: config, ExpectError: refused},
			{Config: config, Destroy: true, ExpectError: refused},
			{
				PreConfig: func() { untaintIDPConfig(t, workDir) },
				Config:    config,
				ConfigPlanChecks: tfresource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(idpConfigResourceAddress, plancheck.ResourceActionUpdate),
				}},
				Check: tfresource.ComposeAggregateTestCheckFunc(
					tfresource.TestCheckResourceAttr(idpConfigResourceAddress, "saml.idp_security_certificate", samlTestCertificate),
					service.checkActive,
					service.checkApplyCount(2),
				),
			},
			{Config: config, ConfigPlanChecks: idpConfigEmptyPlan},
		},
	})
}

func TestIDPConfigResourceCreateReportsMismatchedResult(t *testing.T) {
	tests := map[string]func(s *idpConfigTestServer){
		"read-back has other settings": func(s *idpConfigTestServer) {
			s.applyHook = func(s *idpConfigTestServer, input *directoryv1alpha.IdpConfig) (*directoryv1alpha.IdpConfig, bool) {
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
		"server removes trailing slash": func(s *idpConfigTestServer) {
			s.normalize = func(config *directoryv1alpha.IdpConfig) {
				config.GetWorkforceSaml().MetadataUrl = strings.TrimSuffix(config.GetWorkforceSaml().GetMetadataUrl(), "/")
			}
		},
		"server lowercases host": func(s *idpConfigTestServer) {
			s.normalize = func(config *directoryv1alpha.IdpConfig) {
				config.GetWorkforceSaml().MetadataUrl = strings.ToLower(config.GetWorkforceSaml().GetMetadataUrl())
			}
		},
	}
	for name, setup := range tests {
		t.Run(name, func(t *testing.T) {
			service, server := startIDPConfigTestServer(t)
			service.update(setup)
			config := idpConfig(server.URL, samlBody(true, `
    metadata_url            = "https://IdP.example.com/metadata/"
    want_assertion_signed   = true`))

			tfresource.UnitTest(t, tfresource.TestCase{
				ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
				CheckDestroy:             service.checkDeactivated,
				Steps: []tfresource.TestStep{
					{
						Config:      config,
						ExpectError: regexp.MustCompile(`(?s)Unable to Recover IdP Configuration After Creation.*saved\s+the\s+configuration\s+the\s+API\s+reported.*next\s+apply\s+will\s+deactivate\s+single\s+sign-on`),
					},
				},
			})
		})
	}
}

func TestIDPConfigResourceCreateBeforeDestroyFromInactiveConfigKeepsSSOActive(t *testing.T) {
	service, server := startIDPConfigTestServer(t)
	config := func(active bool, metadataURL string) string {
		return idpConfig(server.URL, samlBody(active, fmt.Sprintf(`    metadata_url = %q`, metadataURL))+`
  lifecycle {
    create_before_destroy = true
  }
`)
	}
	replacement := config(true, "https://idp.example.com/metadata-v2")

	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
		CheckDestroy:             service.checkDeactivated,
		Steps: []tfresource.TestStep{
			{Config: config(false, "https://idp.example.com/metadata-v1")},
			{
				Taint:  []string{idpConfigResourceAddress},
				Config: replacement,
				ConfigPlanChecks: tfresource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(idpConfigResourceAddress, plancheck.ResourceActionCreateBeforeDestroy),
				}},
				Check: tfresource.ComposeAggregateTestCheckFunc(
					tfresource.TestCheckResourceAttr(idpConfigResourceAddress, "active", "true"),
					service.checkActive,
					service.checkApplyCount(2),
					tfresource.TestCheckResourceAttr(idpConfigResourceAddress, "saml.metadata_url", "https://idp.example.com/metadata-v2"),
					func(*terraform.State) error {
						if got := service.snapshot().GetWorkforceSaml().GetMetadataUrl(); got != "https://idp.example.com/metadata-v2" {
							return fmt.Errorf("expected the replacement to stay applied, got %q", got)
						}
						return nil
					},
				),
			},
			{Config: replacement, ConfigPlanChecks: idpConfigEmptyPlan},
		},
	})
}

func TestIDPConfigResourceDestroyLeavesChangedRemoteActive(t *testing.T) {
	inactiveMetadata := func(endpoint string) string {
		return idpConfig(endpoint, samlBody(false, `    metadata_url = "https://old-idp.example.com/metadata"`))
	}
	consoleSettings := func(metadataURL, entityID string) func(*directoryv1alpha.IdpConfig) {
		return func(config *directoryv1alpha.IdpConfig) {
			config.Active = true
			config.WorkforceSaml = &directoryv1alpha.WorkforceSamlDetails{
				Provider: "metadata", MetadataUrl: metadataURL, IdpEntityId: entityID,
				AcsUrl: "https://api.coreweave.test/saml/acs", SpEntityId: "https://api.coreweave.test/saml/metadata",
			}
		}
	}
	tests := map[string]struct {
		initial func(endpoint string) string
		change  func(*directoryv1alpha.IdpConfig)
	}{
		"another metadata URL": {
			initial: idpConfigMetadata,
			change: func(config *directoryv1alpha.IdpConfig) {
				config.GetWorkforceSaml().MetadataUrl = "https://other-idp.example.com/metadata"
			},
		},
		"incomplete manual settings instead of a metadata URL": {
			initial: idpConfigMetadata,
			change: func(config *directoryv1alpha.IdpConfig) {
				config.WorkforceSaml = &directoryv1alpha.WorkforceSamlDetails{
					Provider: "manual", IdpEntityId: "https://rotated-idp.example.com/entity", SsoUrl: "https://rotated-idp.example.com/sso",
				}
			},
		},
		"another metadata URL with an IdP entity ID": {
			initial: idpConfigMetadata,
			change:  consoleSettings("https://console-idp.example.com/metadata", "https://console-idp.example.com/entity"),
		},
		"metadata URL with an IdP entity ID instead of manual settings": {
			initial: func(endpoint string) string { return idpConfigActiveManual(endpoint, samlTestCertificate) },
			change:  consoleSettings("https://console-idp.example.com/metadata", "https://console-idp.example.com/entity"),
		},
		"inactive in state, active with a metadata URL and an IdP entity ID": {
			initial: inactiveMetadata,
			change:  consoleSettings("https://console-idp.example.com/metadata", "https://console-idp.example.com/entity"),
		},
		"inactive in state, active with a metadata URL": {
			initial: inactiveMetadata,
			change:  consoleSettings("https://console-idp.example.com/metadata", ""),
		},
		"inactive in state, active without settings": {
			initial: inactiveMetadata,
			change: func(config *directoryv1alpha.IdpConfig) {
				config.Active = true
				config.WorkforceSaml = nil
			},
		},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			service, server := startIDPConfigTestServer(t)
			var changed *directoryv1alpha.IdpConfig
			applies := 1
			unchanged := service.checkUnchangedSince(&changed, &applies)

			tfresource.UnitTest(t, tfresource.TestCase{
				ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
				CheckDestroy:             unchanged,
				Steps: []tfresource.TestStep{
					{Config: test.initial(server.URL)},
					{
						PreConfig: func() {
							service.changeOnSecondGet(func(config *directoryv1alpha.IdpConfig) {
								test.change(config)
								changed = proto.Clone(config).(*directoryv1alpha.IdpConfig)
							})
						},
						Config: idpConfigProviderOnly(server.URL),
						Check:  unchanged,
					},
				},
			})
		})
	}
}

func TestIDPConfigResourceRefusesConcurrentCreatesForSameOrganization(t *testing.T) {
	service, server := startIDPConfigTestServer(t)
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
	config := idpConfigProviderOnly(server.URL) + `
resource "coreweave_iam_idp_config" "a" {
  organization_id = "a1b2c3"
  active          = true
  saml            = { metadata_url = "https://idp-a.example.com/metadata" }
}

resource "coreweave_iam_idp_config" "b" {
  organization_id = "a1b2c3"
  active          = true
  saml            = { metadata_url = "https://idp-b.example.com/metadata" }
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
			ExpectError: regexp.MustCompile(`IdP Configuration Already Exists`),
		}},
	})
}

// lagAfterActiveApply makes the reads after the first active apply report the
// configuration from before it, as a replica that trails the write does. If
// unconfirmed, the apply responds with nothing and the read back fails first,
// so the API never confirms the write.
func (s *idpConfigTestServer) lagAfterActiveApply(unconfirmed bool) {
	s.update(func(s *idpConfigTestServer) {
		s.applyHook = func(s *idpConfigTestServer, input *directoryv1alpha.IdpConfig) (*directoryv1alpha.IdpConfig, bool) {
			if !input.GetActive() {
				return nil, false
			}
			s.applyHook = nil
			previous := s.config
			stored, err := s.store(input)
			if err != nil {
				panic(err)
			}
			if previous == nil {
				s.notFoundGets = 1
			} else {
				s.getHook = func(s *idpConfigTestServer) (*directoryv1alpha.IdpConfig, bool) {
					s.getHook = nil
					return proto.Clone(previous).(*directoryv1alpha.IdpConfig), true
				}
			}
			if unconfirmed {
				s.failGets = 1
				return nil, true
			}
			return proto.Clone(stored).(*directoryv1alpha.IdpConfig), true
		}
	})
}

func TestIDPConfigResourceRefusesSecondCreateWhenReadTrailsFirst(t *testing.T) {
	inactive := existingActiveIDPConfig()
	inactive.Active = false
	tests := map[string]struct {
		existing    *directoryv1alpha.IdpConfig
		unconfirmed bool
	}{
		"organization had no configuration":                               {},
		"organization had an inactive configuration":                      {existing: inactive},
		"first create was not confirmed and organization had none":        {unconfirmed: true},
		"first create was not confirmed and organization had an inactive": {existing: inactive, unconfirmed: true},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			service, server := startIDPConfigTestServer(t)
			if test.existing != nil {
				service.update(func(s *idpConfigTestServer) { s.config = proto.Clone(test.existing).(*directoryv1alpha.IdpConfig) })
			}
			service.lagAfterActiveApply(test.unconfirmed)
			config := idpConfigProviderOnly(server.URL) + `
resource "coreweave_iam_idp_config" "a" {
  organization_id = "a1b2c3"
  active          = true
  saml            = { metadata_url = "https://idp-a.example.com/metadata" }
}

resource "coreweave_iam_idp_config" "b" {
  organization_id = "a1b2c3"
  active          = true
  saml            = { metadata_url = "https://idp-b.example.com/metadata" }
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
					ExpectError: regexp.MustCompile(`(?s)IdP Configuration Already Exists.*applied\s+an\s+active\s+IdP\s+configuration.*earlier\s+in\s+this\s+run.*did\s+not\s+apply\s+any\s+changes`),
				}},
			})
		})
	}
}

// The provider does not manage or verify group sync, so a group sync value
// other than the one sent must not fail an apply, trigger a read-back, or
// cause a diff.
func TestIDPConfigResourceIgnoresSAMLGroupSyncDifferences(t *testing.T) {
	tests := map[string]struct {
		// stored is the group sync value the apply stores, and response the
		// one its response reports, when the request carries true.
		stored, response bool
	}{
		"response reports the opposite value":   {stored: true, response: false},
		"stored value differs from the request": {stored: false, response: false},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			service, server := startIDPConfigTestServer(t)
			config := idpConfigMetadata(server.URL)
			changed := idpConfig(server.URL, samlBody(true, `    metadata_url = "https://idp.example.com/metadata"`))
			getsAtApply := -1

			tfresource.UnitTest(t, tfresource.TestCase{
				ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
				CheckDestroy:             service.checkDeactivated,
				Steps: []tfresource.TestStep{
					{Config: config},
					{
						PreConfig: func() {
							service.update(func(s *idpConfigTestServer) {
								s.config.GetWorkforceSaml().SamlGroupSyncEnabled = true
								s.applyHook = func(s *idpConfigTestServer, input *directoryv1alpha.IdpConfig) (*directoryv1alpha.IdpConfig, bool) {
									s.applyHook = nil
									if !input.GetWorkforceSaml().GetSamlGroupSyncEnabled() {
										panic("the update did not carry the remote group sync value")
									}
									input.GetWorkforceSaml().SamlGroupSyncEnabled = test.stored
									stored, err := s.store(input)
									if err != nil {
										panic(err)
									}
									getsAtApply = s.getsSinceDeactivation
									response := proto.Clone(stored).(*directoryv1alpha.IdpConfig)
									response.GetWorkforceSaml().SamlGroupSyncEnabled = test.response
									return response, true
								}
							})
						},
						Config: changed,
						Check: tfresource.ComposeAggregateTestCheckFunc(
							tfresource.TestCheckResourceAttr(idpConfigResourceAddress, "saml.want_assertion_signed", "false"),
							service.checkSAMLGroupSyncEnabled(test.stored),
							service.checkApplyCount(2),
							func(*terraform.State) error {
								service.mu.Lock()
								defer service.mu.Unlock()
								if service.getsSinceDeactivation != getsAtApply {
									return fmt.Errorf("expected no read-back after the apply, got %d reads", service.getsSinceDeactivation-getsAtApply)
								}
								return nil
							},
						),
					},
					{Config: changed, ConfigPlanChecks: idpConfigEmptyPlan, Check: service.checkApplyCount(2)},
				},
			})
		})
	}
}

// The Directory API cannot delete a configuration, so an update whose read
// reports one in state absent must not apply without its current settings.
func TestIDPConfigResourceUpdateRefusesWhenReadReportsConfigAbsent(t *testing.T) {
	service, server := startIDPConfigTestServer(t)
	config := idpConfigMetadata(server.URL)
	changed := idpConfig(server.URL, samlBody(true, `    metadata_url = "https://idp.example.com/metadata"`))
	var stored *directoryv1alpha.IdpConfig

	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
		CheckDestroy:             service.checkDeactivated,
		Steps: []tfresource.TestStep{
			{Config: config},
			{
				PreConfig: func() {
					service.update(func(s *idpConfigTestServer) {
						s.config.GetWorkforceSaml().SamlGroupSyncEnabled = true
						stored = proto.Clone(s.config).(*directoryv1alpha.IdpConfig)
						// The refresh sees the configuration and the update's
						// own read does not.
						s.getHook = func(s *idpConfigTestServer) (*directoryv1alpha.IdpConfig, bool) {
							s.getHook = nil
							s.notFoundGets = 1
							return nil, false
						}
					})
				},
				Config:      changed,
				ExpectError: regexp.MustCompile(`(?s)Unable to Update IdP Configuration.*does\s+not\s+exist.*did\s+not\s+apply\s+any\s+changes.*Retry\s+the\s+apply`),
			},
			{
				PreConfig: func() {
					if remote := service.snapshot(); !proto.Equal(remote, stored) {
						t.Fatalf("the refused update changed the remote configuration: %v", remote)
					}
					if err := service.checkApplyCount(1)(nil); err != nil {
						t.Fatal(err)
					}
				},
				Config: changed,
				Check: tfresource.ComposeAggregateTestCheckFunc(
					tfresource.TestCheckResourceAttr(idpConfigResourceAddress, "saml.want_assertion_signed", "false"),
					service.checkApplyCount(2),
					service.checkSAMLGroupSyncEnabled(true),
				),
			},
		},
	})
}

// An update that keeps metadata_url cannot carry the manual settings the
// console stores beside it, so applying it would erase them.
func TestIDPConfigResourceUpdateRefusesToEraseManualSettingsBesideMetadataURL(t *testing.T) {
	tests := map[string]string{
		"want_assertion_signed": `    metadata_url = "https://idp.example.com/metadata"`,
		"active":                "    metadata_url = \"https://idp.example.com/metadata\"\n    want_assertion_signed = true",
	}
	for name, saml := range tests {
		t.Run(name, func(t *testing.T) {
			service, server := startIDPConfigTestServer(t)
			config := idpConfigMetadata(server.URL)
			active := name != "active"
			var stored *directoryv1alpha.IdpConfig

			tfresource.UnitTest(t, tfresource.TestCase{
				ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
				CheckDestroy:             tfresource.ComposeAggregateTestCheckFunc(service.checkDeactivated, service.checkApplyCount(1)),
				Steps: []tfresource.TestStep{
					{Config: config},
					{
						PreConfig: func() {
							service.update(func(s *idpConfigTestServer) {
								s.config.GetWorkforceSaml().IdpEntityId = "https://console.example.com/entity"
								stored = proto.Clone(s.config).(*directoryv1alpha.IdpConfig)
							})
						},
						Config:      idpConfig(server.URL, samlBody(active, saml)),
						ExpectError: regexp.MustCompile(`(?s)Unable to Update IdP Configuration.*alongside\s+its\s+metadata\s+URL.*did\s+not\s+apply\s+any\s+changes.*outside\s+Terraform.*instead\s+of\s+` + "`saml.metadata_url`"),
					},
					{
						PreConfig: func() {
							if remote := service.snapshot(); !proto.Equal(remote, stored) {
								t.Fatalf("the refused update changed the remote configuration: %v", remote)
							}
							service.update(func(s *idpConfigTestServer) { s.config.Active = false })
						},
						Config:  config,
						Destroy: true,
					},
				},
			})
		})
	}
}

func TestIDPConfigResourceImportWithReformattedCertificateSendsEquivalentUpdate(t *testing.T) {
	service, server := startIDPConfigTestServer(t)
	service.config = existingActiveIDPConfig()
	config := idpConfig(server.URL, samlBody(true, `
    idp_entity_id            = "https://prod-idp.example.com/entity"
    sso_url                  = "https://prod-idp.example.com/sso"
    idp_security_certificate = <<-EOT
      prod-certificate
    EOT`))

	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
		CheckDestroy:             service.checkDeactivated,
		Steps: []tfresource.TestStep{
			{
				Config: config + `
import {
  to = coreweave_iam_idp_config.test
  id = "organizations/a1b2c3/idpConfigs/saml"
}
`,
				ConfigPlanChecks: tfresource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(idpConfigResourceAddress, plancheck.ResourceActionUpdate),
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
			{Config: config, ConfigPlanChecks: idpConfigEmptyPlan, Check: service.checkApplyCount(1)},
		},
	})
}

func TestIDPConfigResourceImportWithGeneratedConfig(t *testing.T) {
	metadata := existingActiveIDPConfig()
	metadata.WorkforceSaml = &directoryv1alpha.WorkforceSamlDetails{
		Provider: "okta", MetadataUrl: "https://prod-idp.example.com/metadata",
		IdpEntityId: "https://prod-idp.example.com/entity", SsoUrl: "https://prod-idp.example.com/sso", IdpSecurityCertificate: "derived-certificate",
		AcsUrl: "https://api.coreweave.test/saml/acs", SpEntityId: "https://api.coreweave.test/saml/metadata",
		WantAssertionSigned: true,
	}
	tests := map[string]*directoryv1alpha.IdpConfig{
		"metadata provisioning": metadata,
		"manual provisioning":   existingActiveIDPConfig(),
	}
	for name, existing := range tests {
		t.Run(name, func(t *testing.T) {
			service, server := startIDPConfigTestServer(t)
			service.config = existing

			tfresource.UnitTest(t, tfresource.TestCase{
				ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
				Steps: []tfresource.TestStep{{
					Config:          idpConfigProviderOnly(server.URL),
					ResourceName:    idpConfigResourceAddress,
					ImportState:     true,
					ImportStateKind: tfresource.ImportBlockWithID,
					ImportStateId:   idpConfigTestName,
					GenerateConfig:  true,
				}},
			})
			if err := service.checkApplyCount(0)(nil); err != nil {
				t.Error(err)
			}
		})
	}
}

func TestIDPConfigResourceFailedReadBackDoesNotTrustApplyResponse(t *testing.T) {
	const (
		createErr = `(?s)Unable to Recover IdP Configuration After Creation.*reading\s+it\s+back\s+failed.*preserved\s+the\s+configuration\s+name\s+and\s+planned\s+inputs.*next\s+apply\s+will\s+deactivate\s+single\s+sign-on`
		updateErr = `(?s)Unexpected API Response.*reading\s+it\s+back\s+failed.*kept\s+the\s+prior\s+state`
		v1URL     = "https://idp.example.com/metadata-v1"
		v2URL     = "https://idp.example.com/metadata-v2"
		acsURL    = "https://api.coreweave.test/saml/acs"
	)
	v1Settings := fmt.Sprintf("    metadata_url = %q", v1URL)
	v2Settings := fmt.Sprintf("    metadata_url = %q\n    want_assertion_signed = true", v2URL)
	v1 := samlBody(true, v1Settings)
	v2 := samlBody(true, v2Settings)
	nameOnly := func(_, _ *directoryv1alpha.IdpConfig) *directoryv1alpha.IdpConfig {
		return &directoryv1alpha.IdpConfig{Name: idpConfigTestName}
	}
	withoutSettings := func(_, _ *directoryv1alpha.IdpConfig) *directoryv1alpha.IdpConfig {
		return &directoryv1alpha.IdpConfig{Name: idpConfigTestName, Active: true, WorkforceSaml: &directoryv1alpha.WorkforceSamlDetails{}}
	}
	previousRevision := func(previous, _ *directoryv1alpha.IdpConfig) *directoryv1alpha.IdpConfig { return previous }
	staleWantAssertionSigned := func(_, stored *directoryv1alpha.IdpConfig) *directoryv1alpha.IdpConfig {
		response := proto.Clone(stored).(*directoryv1alpha.IdpConfig)
		response.GetWorkforceSaml().WantAssertionSigned = false
		return response
	}
	inactive := existingActiveIDPConfig()
	inactive.Active = false
	planned := map[string]any{"active": true, "saml.metadata_url": v2URL, "saml.want_assertion_signed": true, "saml_service_provider.acs_url": nil}
	prior := map[string]any{"active": true, "saml.metadata_url": v1URL, "saml.want_assertion_signed": false, "saml_service_provider.acs_url": acsURL}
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
		"deactivating update with previous revision": {before: v1, after: samlBody(false, v1Settings), respond: previousRevision, err: updateErr, want: prior},
		"inactive create with name-only response": {
			after:   samlBody(false, v2Settings),
			respond: nameOnly,
			err:     `(?s)Unable to Recover IdP Configuration After Creation.*preserved\s+the\s+configuration\s+name\s+and\s+planned\s+inputs.*replace\s+it\s+by\s+applying.*terraform\s+untaint`,
			want:    map[string]any{"active": false, "saml.metadata_url": v2URL, "saml.want_assertion_signed": true, "saml_service_provider.acs_url": nil},
		},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			workDir := t.TempDir()
			t.Setenv("TF_ACC_TEMP_DIR", workDir)
			service, server := startIDPConfigTestServer(t)
			service.config = test.existing
			after := idpConfig(server.URL, test.after)
			var steps []tfresource.TestStep
			if test.before != "" {
				steps = append(steps, tfresource.TestStep{Config: idpConfig(server.URL, test.before)})
			}
			check := tfresource.TestStep{
				PreConfig: func() {
					saved := savedIDPConfigAttributes(t, workDir)
					for attribute, want := range test.want {
						if got, ok := saved[attribute]; !ok || got != want {
							t.Errorf("saved %s=%v (present: %t), want %v", attribute, got, ok, want)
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
				check.ConfigPlanChecks = idpConfigEmptyPlan
			}
			steps = append(steps,
				tfresource.TestStep{
					PreConfig: func() {
						service.update(func(s *idpConfigTestServer) {
							s.applyHook = func(s *idpConfigTestServer, input *directoryv1alpha.IdpConfig) (*directoryv1alpha.IdpConfig, bool) {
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

func TestIDPConfigResourceRecoversCreateLeftInactive(t *testing.T) {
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
			service, server := startIDPConfigTestServer(t)
			service.normalize = func(config *directoryv1alpha.IdpConfig) { config.Active = false }
			config := idpConfigMetadata(server.URL)

			tfresource.UnitTest(t, tfresource.TestCase{
				ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
				CheckDestroy:             service.checkDeactivated,
				Steps: []tfresource.TestStep{
					{
						Config:      config,
						ExpectError: regexp.MustCompile(`(?s)Unable to Recover IdP Configuration After Creation.*inactive,\s+so\s+the\s+next\s+apply\s+will\s+replace\s+it.*terraform\s+untaint`),
					},
					{
						PreConfig: func() {
							service.update(func(s *idpConfigTestServer) { s.normalize = nil })
							if test.untaint {
								untaintIDPConfig(t, workDir)
							}
						},
						Config: config,
						ConfigPlanChecks: tfresource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
							plancheck.ExpectResourceAction(idpConfigResourceAddress, test.action),
						}},
						Check: tfresource.ComposeAggregateTestCheckFunc(
							tfresource.TestCheckResourceAttr(idpConfigResourceAddress, "active", "true"),
							service.checkActive,
							service.checkApplyCount(2),
						),
					},
					{Config: config, ConfigPlanChecks: idpConfigEmptyPlan},
				},
			})
		})
	}
}

func TestIDPConfigResourceDestroyRefusalAdviceWhenResourceBlockRemoved(t *testing.T) {
	tests := map[string]struct {
		follow       func(service *idpConfigTestServer, endpoint string, removeFromState func()) []tfresource.TestStep
		checkDestroy func(service *idpConfigTestServer) tfresource.TestCheckFunc
	}{
		"restore the resource block and apply": {
			follow: func(service *idpConfigTestServer, endpoint string, _ func()) []tfresource.TestStep {
				return []tfresource.TestStep{
					{
						Config: idpConfigMetadata(endpoint),
						Check:  tfresource.TestCheckResourceAttr(idpConfigResourceAddress, "saml.metadata_url", "https://idp.example.com/metadata"),
					},
					{Config: idpConfigProviderOnly(endpoint), Check: service.checkDeactivated},
				}
			},
			checkDestroy: func(service *idpConfigTestServer) tfresource.TestCheckFunc { return service.checkDeactivated },
		},
		"deactivate outside Terraform": {
			follow: func(service *idpConfigTestServer, endpoint string, _ func()) []tfresource.TestStep {
				return []tfresource.TestStep{{
					PreConfig: func() { service.update(func(s *idpConfigTestServer) { s.config.Active = false }) },
					Config:    idpConfigProviderOnly(endpoint),
					Check:     tfresource.ComposeAggregateTestCheckFunc(service.checkDeactivated, service.checkApplyCount(1)),
				}}
			},
			checkDestroy: func(service *idpConfigTestServer) tfresource.TestCheckFunc { return service.checkDeactivated },
		},
		"stop managing it": {
			follow: func(service *idpConfigTestServer, endpoint string, removeFromState func()) []tfresource.TestStep {
				return []tfresource.TestStep{{
					PreConfig: removeFromState,
					Config:    idpConfigProviderOnly(endpoint),
					Check:     tfresource.ComposeAggregateTestCheckFunc(service.checkActive, service.checkApplyCount(1)),
				}}
			},
			checkDestroy: func(service *idpConfigTestServer) tfresource.TestCheckFunc { return service.checkActive },
		},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			workDir := t.TempDir()
			t.Setenv("TF_ACC_TEMP_DIR", workDir)
			service, server := startIDPConfigTestServer(t)
			steps := []tfresource.TestStep{
				{Config: idpConfigMetadata(server.URL)},
				{
					PreConfig: func() {
						service.update(func(s *idpConfigTestServer) {
							s.config = &directoryv1alpha.IdpConfig{Name: idpConfigTestName, OrgId: "a1b2c3", Active: true}
						})
					},
					Config:      idpConfigProviderOnly(server.URL),
					ExpectError: regexp.MustCompile(`(?s)Unable to Deactivate IdP Configuration.*restore\s+the\s+resource\s+block.*outside\s+Terraform.*terraform\s+state\s+rm`),
				},
			}

			tfresource.UnitTest(t, tfresource.TestCase{
				ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
				CheckDestroy:             test.checkDestroy(service),
				Steps:                    append(steps, test.follow(service, server.URL, func() { removeIDPConfigFromState(t, workDir) })...),
			})
		})
	}
}

type idpConfigReadBackProvider struct {
	*readBackTestProvider
}

func (p idpConfigReadBackProvider) Resources(ctx context.Context) []func() frameworkresource.Resource {
	resources := p.readBackTestProvider.Resources(ctx)
	for index, factory := range resources {
		if _, ok := factory().(*iam.IDPConfigResource); ok {
			resources[index] = func() frameworkresource.Resource {
				return iam.NewIDPConfigResourceWithReadBackPolicy(p.timeout, testReadBackInitialDelay, testReadBackMaxDelay)
			}
		}
	}
	return resources
}

// idpConfigProviderFactories bounds how long the IdP configuration resource
// waits for a deactivation it made to become visible to reads.
func idpConfigProviderFactories(timeout time.Duration) map[string]func() (tfprotov6.ProviderServer, error) {
	factory := providerserver.NewProtocol6WithError(idpConfigReadBackProvider{&readBackTestProvider{
		Provider: provider.New("test")(),
		timeout:  timeout,
	}})
	return map[string]func() (tfprotov6.ProviderServer, error){"coreweave": factory}
}

// staleReadAfterDeactivation makes the given number of reads after the next
// deactivation return stale(previous), where previous is the configuration
// before it, as the service's read replica can while it trails the write.
func (s *idpConfigTestServer) staleReadAfterDeactivation(reads int, stale func(previous *directoryv1alpha.IdpConfig) *directoryv1alpha.IdpConfig) {
	s.update(func(s *idpConfigTestServer) {
		s.applyHook = func(s *idpConfigTestServer, input *directoryv1alpha.IdpConfig) (*directoryv1alpha.IdpConfig, bool) {
			if input.GetActive() {
				return nil, false
			}
			s.applyHook = nil
			response := stale(proto.Clone(s.config).(*directoryv1alpha.IdpConfig))
			remaining := reads
			s.getHook = func(s *idpConfigTestServer) (*directoryv1alpha.IdpConfig, bool) {
				if remaining--; remaining == 0 {
					s.getHook = nil
				}
				return proto.Clone(response).(*directoryv1alpha.IdpConfig), true
			}
			return nil, false
		}
	})
}

func TestIDPConfigResourceReplacementIgnoresStaleReadOfDeactivatedConfig(t *testing.T) {
	tests := map[string]struct {
		reads int
		stale func(previous *directoryv1alpha.IdpConfig) *directoryv1alpha.IdpConfig
		// err is empty when the replacement must succeed.
		err string
	}{
		"read still reports the deactivated configuration as active": {
			reads: 1,
			stale: func(previous *directoryv1alpha.IdpConfig) *directoryv1alpha.IdpConfig { return previous },
		},
		"several reads still report the deactivated configuration as active": {
			reads: 4,
			stale: func(previous *directoryv1alpha.IdpConfig) *directoryv1alpha.IdpConfig { return previous },
		},
		"read reports another active configuration": {
			reads: 1,
			stale: func(*directoryv1alpha.IdpConfig) *directoryv1alpha.IdpConfig { return existingActiveIDPConfig() },
			err:   `(?s)IdP Configuration Already Exists.*deactivated\s+moments\s+ago\s+as\s+active.*retry\s+the\s+apply`,
		},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			service, server := startIDPConfigTestServer(t)
			config := idpConfigMetadata(server.URL)
			replace := tfresource.TestStep{
				PreConfig: func() {
					service.update(func(s *idpConfigTestServer) { s.config.GetWorkforceSaml().SamlGroupSyncEnabled = true })
					service.staleReadAfterDeactivation(test.reads, test.stale)
				},
				Taint:  []string{idpConfigResourceAddress},
				Config: config,
				ConfigPlanChecks: tfresource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(idpConfigResourceAddress, plancheck.ResourceActionDestroyBeforeCreate),
				}},
			}
			steps := []tfresource.TestStep{{Config: config}}
			if test.err == "" {
				replace.Check = tfresource.ComposeAggregateTestCheckFunc(
					tfresource.TestCheckResourceAttr(idpConfigResourceAddress, "active", "true"),
					service.checkActive,
					service.checkSAMLGroupSyncEnabled(true),
					service.checkApplyCount(3),
				)
				steps = append(steps, replace, tfresource.TestStep{Config: config, ConfigPlanChecks: idpConfigEmptyPlan})
			} else {
				replace.ExpectError = regexp.MustCompile(test.err)
				steps = append(steps, replace)
			}

			tfresource.UnitTest(t, tfresource.TestCase{
				ProtoV6ProviderFactories: idpConfigProviderFactories(5 * time.Second),
				CheckDestroy:             service.checkDeactivated,
				Steps:                    steps,
			})
		})
	}
}

func TestIDPConfigResourceReplacementWhenReadReportsConfigAbsent(t *testing.T) {
	notFound := connect.Errorf(connect.CodeNotFound, "IdP configuration not found")
	outsideMetadataURL := "https://console-idp.example.com/metadata"
	// The replacement reads the configuration to plan (read 1) and to
	// destroy it (read 2), then checks it before creating (read 3 onwards).
	tests := map[string]struct {
		active bool
		read   func(s *idpConfigTestServer, read int) (*directoryv1alpha.IdpConfig, error)
		// err is empty when the replacement must succeed.
		err     string
		applies int
		// changedOutside is set when the configuration changed outside
		// Terraform must be kept.
		changedOutside bool
		// stall, when set, is the read that the server holds past the read-back
		// bound.
		stall int32
	}{
		"wait for the deactivation is cut off after reading the configuration as absent, then reads it inactive": {
			active: true,
			read: func(s *idpConfigTestServer, read int) (*directoryv1alpha.IdpConfig, error) {
				switch read {
				case 3:
					stale := proto.Clone(s.config).(*directoryv1alpha.IdpConfig)
					stale.Active = true
					return stale, nil
				case 4:
					return nil, notFound
				}
				return nil, nil
			},
			stall:   5,
			applies: 3,
		},
		"wait for the deactivation keeps reading the configuration as absent and is cut off": {
			active: true,
			read: func(s *idpConfigTestServer, read int) (*directoryv1alpha.IdpConfig, error) {
				switch {
				case read == 3:
					stale := proto.Clone(s.config).(*directoryv1alpha.IdpConfig)
					stale.Active = true
					return stale, nil
				case read > 3:
					return nil, notFound
				}
				return nil, nil
			},
			stall:   5,
			err:     `(?s)Unable to Create IdP Configuration.*does\s+not\s+exist.*did\s+not\s+apply\s+any\s+changes`,
			applies: 2,
		},
		"wait for the deactivation keeps reading the configuration as active and is cut off": {
			active: true,
			read: func(s *idpConfigTestServer, read int) (*directoryv1alpha.IdpConfig, error) {
				if read >= 3 {
					stale := proto.Clone(s.config).(*directoryv1alpha.IdpConfig)
					stale.Active = true
					return stale, nil
				}
				return nil, nil
			},
			stall:   5,
			err:     `(?s)IdP Configuration Already Exists.*still\s+reports\s+the\s+configuration\s+as\s+active`,
			applies: 2,
		},
		"destroy is cut off after reading the configuration as absent and then fails to read it": {
			active: true,
			read: func(_ *idpConfigTestServer, read int) (*directoryv1alpha.IdpConfig, error) {
				switch {
				case read == 4:
					return nil, connect.Errorf(connect.CodeAborted, "transient read failure")
				case read >= 2:
					return nil, notFound
				}
				return nil, nil
			},
			stall:   3,
			err:     `transient read failure`,
			applies: 1,
		},
		"existence check reads the active configuration as absent": {
			active: true,
			read: func(_ *idpConfigTestServer, read int) (*directoryv1alpha.IdpConfig, error) {
				if read == 3 {
					return nil, notFound
				}
				return nil, nil
			},
			applies: 3,
		},
		"existence check reads the configuration as absent twice": {
			active: true,
			read: func(_ *idpConfigTestServer, read int) (*directoryv1alpha.IdpConfig, error) {
				if read == 3 || read == 4 {
					return nil, notFound
				}
				return nil, nil
			},
			applies: 3,
		},
		"wait for the deactivation reads the configuration as absent": {
			active: true,
			read: func(s *idpConfigTestServer, read int) (*directoryv1alpha.IdpConfig, error) {
				switch read {
				case 3:
					stale := proto.Clone(s.config).(*directoryv1alpha.IdpConfig)
					stale.Active = true
					return stale, nil
				case 4:
					return nil, notFound
				}
				return nil, nil
			},
			applies: 3,
		},
		"wait for the deactivation keeps reading the configuration as absent": {
			active: true,
			read: func(s *idpConfigTestServer, read int) (*directoryv1alpha.IdpConfig, error) {
				switch {
				case read == 3:
					stale := proto.Clone(s.config).(*directoryv1alpha.IdpConfig)
					stale.Active = true
					return stale, nil
				case read > 3:
					return nil, notFound
				}
				return nil, nil
			},
			err:     `(?s)Unable to Create IdP Configuration.*does\s+not\s+exist.*did\s+not\s+apply\s+any\s+changes`,
			applies: 2,
		},
		"destroy and existence check read the configuration as absent": {
			active: true,
			read: func(_ *idpConfigTestServer, read int) (*directoryv1alpha.IdpConfig, error) {
				if read >= 2 {
					return nil, notFound
				}
				return nil, nil
			},
			err:     `(?s)Unable to Create IdP Configuration.*does\s+not\s+exist.*read\s+or\s+applied\s+it\s+earlier\s+in\s+this\s+run.*did\s+not\s+apply\s+any\s+changes`,
			applies: 1,
		},
		"existence check reads the inactive configuration as absent": {
			read: func(_ *idpConfigTestServer, read int) (*directoryv1alpha.IdpConfig, error) {
				if read == 3 {
					return nil, notFound
				}
				return nil, nil
			},
			applies: 2,
		},
		"configuration changed outside Terraform reads as absent": {
			active: true,
			read: func(s *idpConfigTestServer, read int) (*directoryv1alpha.IdpConfig, error) {
				switch read {
				case 2:
					s.config.GetWorkforceSaml().MetadataUrl = outsideMetadataURL
				case 3:
					return nil, notFound
				}
				return nil, nil
			},
			err:            `(?s)IdP Configuration Already Exists.*will\s+not\s+overwrite\s+live\s+single\s+sign-on`,
			applies:        1,
			changedOutside: true,
		},
		"configuration keeps reading as absent": {
			active: true,
			read: func(_ *idpConfigTestServer, read int) (*directoryv1alpha.IdpConfig, error) {
				if read >= 3 {
					return nil, notFound
				}
				return nil, nil
			},
			err:     `(?s)Unable to Create IdP Configuration.*does\s+not\s+exist.*read\s+or\s+applied\s+it\s+earlier\s+in\s+this\s+run.*did\s+not\s+apply\s+any\s+changes`,
			applies: 2,
		},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			service, server := startIDPConfigTestServer(t)
			config := idpConfig(server.URL, samlBody(test.active, `
    metadata_url = "https://idp.example.com/metadata"`))
			replace := tfresource.TestStep{
				PreConfig: func() {
					service.update(func(s *idpConfigTestServer) {
						s.config.GetWorkforceSaml().SamlGroupSyncEnabled = true
						reads := 0
						s.readHook = func(s *idpConfigTestServer) (*directoryv1alpha.IdpConfig, error) {
							reads++
							return test.read(s, reads)
						}
						var gets atomic.Int32
						s.beforeGet = func() {
							if gets.Add(1) == test.stall {
								time.Sleep(time.Second)
							}
						}
					})
				},
				Taint:  []string{idpConfigResourceAddress},
				Config: config,
				ConfigPlanChecks: tfresource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(idpConfigResourceAddress, plancheck.ResourceActionDestroyBeforeCreate),
				}},
			}
			checks := []tfresource.TestCheckFunc{service.checkSAMLGroupSyncEnabled(true), service.checkApplyCount(test.applies)}
			if test.err == "" {
				replace.Check = tfresource.ComposeAggregateTestCheckFunc(checks...)
			} else {
				replace.ExpectError = regexp.MustCompile(test.err)
			}
			// A failed replacement leaves the resource in state only when
			// destroying it failed, and the destroy that ends the test then
			// reads the configuration as absent.
			tfresource.UnitTest(t, tfresource.TestCase{
				ProtoV6ProviderFactories: idpConfigProviderFactories(300 * time.Millisecond),
				Steps:                    []tfresource.TestStep{{Config: config}, replace},
			})
			if test.err != "" {
				for _, check := range checks {
					if err := check(nil); err != nil {
						t.Error(err)
					}
				}
				if remote := service.snapshot(); test.changedOutside && (!remote.GetActive() || remote.GetWorkforceSaml().GetMetadataUrl() != outsideMetadataURL) {
					t.Errorf("expected the active configuration changed outside Terraform to be kept, got %v", remote)
				}
			}
		})
	}
}

// changeAfterInactiveApply lets the next inactive apply succeed and then,
// before any later read, applies outside to the stored configuration, as an
// administrator turning single sign-on on in the console would. It records
// the result and the number of applies at that moment.
func (s *idpConfigTestServer) changeAfterInactiveApply(outside func(*directoryv1alpha.IdpConfig), reactivated **directoryv1alpha.IdpConfig, applies *int) {
	s.update(func(s *idpConfigTestServer) {
		s.applyHook = func(s *idpConfigTestServer, input *directoryv1alpha.IdpConfig) (*directoryv1alpha.IdpConfig, bool) {
			if input.GetActive() {
				return nil, false
			}
			s.applyHook = nil
			stored, err := s.store(input)
			if err != nil {
				panic(err)
			}
			response := proto.Clone(stored).(*directoryv1alpha.IdpConfig)
			outside(s.config)
			*reactivated = proto.Clone(s.config).(*directoryv1alpha.IdpConfig)
			*applies = s.applyCount
			return response, true
		}
	})
}

// checkUnchangedSince reports whether the remote configuration is exactly
// want and no apply followed the applies counted with it.
func (s *idpConfigTestServer) checkUnchangedSince(want **directoryv1alpha.IdpConfig, applies *int) tfresource.TestCheckFunc {
	return func(*terraform.State) error {
		if remote := s.snapshot(); !proto.Equal(remote, *want) {
			return fmt.Errorf("remote configuration changed after the outside change: got %v, want %v", remote, *want)
		}
		return s.checkApplyCount(*applies)(nil)
	}
}

func TestIDPConfigResourceReplacementRefusesConfigReactivatedOutsideTerraform(t *testing.T) {
	const timeout = 300 * time.Millisecond
	tests := map[string]struct {
		outside func(*directoryv1alpha.IdpConfig)
		err     string
		// minGets is the least number of reads after the deactivation.
		minGets int
	}{
		"reactivated with an IdP entity ID added beside the metadata URL": {
			outside: func(config *directoryv1alpha.IdpConfig) {
				config.Active = true
				config.GetWorkforceSaml().IdpEntityId = "https://console-idp.example.com/entity"
			},
			err:     `(?s)IdP Configuration Already Exists.*will\s+not\s+overwrite\s+live\s+single\s+sign-on`,
			minGets: 1,
		},
		"reactivated with the same settings": {
			outside: func(config *directoryv1alpha.IdpConfig) { config.Active = true },
			err:     `(?s)IdP Configuration Already Exists.*waited\s+300ms\s+for\s+the\s+deactivation\s+to\s+become\s+visible.*still\s+reports\s+the\s+configuration\s+as\s+active.*reactivated\s+outside\s+Terraform.*did\s+not\s+change\s+it`,
			// The existence check, then rereads for the whole bound.
			minGets: 3,
		},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			service, server := startIDPConfigTestServer(t)
			var reactivated *directoryv1alpha.IdpConfig
			var applies int
			unchanged := service.checkUnchangedSince(&reactivated, &applies)

			tfresource.UnitTest(t, tfresource.TestCase{
				ProtoV6ProviderFactories: idpConfigProviderFactories(timeout),
				CheckDestroy:             unchanged,
				Steps: []tfresource.TestStep{
					{Config: idpConfigMetadata(server.URL)},
					{
						PreConfig: func() { service.changeAfterInactiveApply(test.outside, &reactivated, &applies) },
						Taint:     []string{idpConfigResourceAddress},
						Config: idpConfig(server.URL, samlBody(true, `
    metadata_url = "https://new-idp.example.com/metadata"`)),
						ConfigPlanChecks: tfresource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
							plancheck.ExpectResourceAction(idpConfigResourceAddress, plancheck.ResourceActionDestroyBeforeCreate),
						}},
						ExpectError: regexp.MustCompile(test.err),
					},
					{
						PreConfig: func() {
							if err := unchanged(nil); err != nil {
								t.Fatal(err)
							}
							service.update(func(s *idpConfigTestServer) {
								if s.getsSinceDeactivation < test.minGets {
									t.Errorf("expected at least %d reads after the deactivation, got %d", test.minGets, s.getsSinceDeactivation)
								}
							})
						},
						Config:   idpConfigProviderOnly(server.URL),
						PlanOnly: true,
					},
				},
			})
		})
	}
}

func TestIDPConfigResourceCreateRefusesConfigActivatedAfterInactiveCreate(t *testing.T) {
	service, server := startIDPConfigTestServer(t)
	var activated *directoryv1alpha.IdpConfig
	var applies int
	unchanged := service.checkUnchangedSince(&activated, &applies)
	// The first resource creates the configuration inactive, then an
	// administrator activates it before the second resource is created.
	service.changeAfterInactiveApply(func(config *directoryv1alpha.IdpConfig) { config.Active = true }, &activated, &applies)
	config := idpConfigProviderOnly(server.URL) + `
resource "coreweave_iam_idp_config" "first" {
  organization_id = "a1b2c3"
  active          = false
  saml = {
    metadata_url = "https://idp.example.com/metadata"
  }
}

resource "coreweave_iam_idp_config" "second" {
  depends_on      = [coreweave_iam_idp_config.first]
  organization_id = "a1b2c3"
  active          = true
  saml = {
    metadata_url = "https://other-idp.example.com/metadata"
  }
}
`

	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: idpConfigProviderFactories(5 * time.Second),
		CheckDestroy:             unchanged,
		Steps: []tfresource.TestStep{{
			Config:      config,
			ExpectError: regexp.MustCompile(`(?s)IdP Configuration Already Exists.*will\s+not\s+overwrite\s+live\s+single\s+sign-on`),
		}},
	})
	if err := unchanged(nil); err != nil {
		t.Error(err)
	}
}

func TestIDPConfigResourceDestroyExplainsRejectedDeactivation(t *testing.T) {
	service, server := startIDPConfigTestServer(t)
	config := idpConfigActiveManual(server.URL, samlTestCertificate)
	expired := func(input *directoryv1alpha.IdpConfig) error {
		if input.GetActive() {
			return nil
		}
		detail, err := connectproto.NewErrorDetail(&errdetails.BadRequest{FieldViolations: []*errdetails.BadRequest_FieldViolation{{
			Field: "idp_config.workforce_saml.idp_security_certificate", Description: "certificate is expired",
		}}})
		if err != nil {
			panic(err)
		}
		return connect.Errorf(connect.CodeInvalidArgument, "invalid request").WithDetail(detail)
	}

	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
		CheckDestroy:             service.checkDeactivated,
		Steps: []tfresource.TestStep{
			{Config: config},
			{
				PreConfig:   func() { service.update(func(s *idpConfigTestServer) { s.validate = expired }) },
				Config:      idpConfigProviderOnly(server.URL),
				ExpectError: regexp.MustCompile(`(?s)Unable to Deactivate IdP Configuration.*invalid\s+request:\s+idp_config\.workforce_saml\.idp_security_certificate:\s+certificate\s+is\s+expired.*still\s+active.*retained\s+the\s+resource\s+in\s+state.*current\s+certificate.*terraform\s+apply.*outside\s+Terraform.*terraform\s+state\s+rm`),
			},
			{
				PreConfig: func() {
					if err := service.checkActive(nil); err != nil {
						t.Fatal(err)
					}
					service.update(func(s *idpConfigTestServer) { s.validate = nil })
				},
				Config:           config,
				ConfigPlanChecks: idpConfigEmptyPlan,
				Check:            service.checkApplyCount(1),
			},
			{Config: idpConfigProviderOnly(server.URL), Check: service.checkDeactivated},
		},
	})
}

func TestIDPConfigResourceRejectsImpossibleSAMLWithUnknownValues(t *testing.T) {
	config := func(endpoint, saml string) string {
		return idpConfigProviderOnly(endpoint) + fmt.Sprintf(`
resource "terraform_data" "unknown" {}

resource "coreweave_iam_idp_config" "test" {
  organization_id = "a1b2c3"
  active          = true
  saml = {
%s
  }
}
`, saml)
	}
	conflicts := func(attributes string) string {
		return `(?s)Invalid Attribute Combination.*cannot\s+be\s+configured\s+together:\s+\[saml\.metadata_url,` + attributes + `\]`
	}
	notConfigured := func(attributes string) string {
		return `(?s)Invalid Attribute Combination.*not\s+configured:\s+\[saml\.metadata_url,` + attributes + `\]`
	}
	tests := map[string]struct{ saml, err string }{
		"metadata URL and SSO URL with unknown certificate": {
			saml: `
    metadata_url             = "https://idp.example.com/metadata"
    sso_url                  = "https://idp.example.com/sso"
    idp_security_certificate = terraform_data.unknown.id`,
			err: conflicts(`saml\.sso_url`),
		},
		"metadata URL and certificate with unknown SSO URL": {
			saml: fmt.Sprintf(`
    metadata_url             = "https://idp.example.com/metadata"
    sso_url                  = "https://idp.example.com/${terraform_data.unknown.id}"
    idp_security_certificate = %q`, samlTestCertificate),
			err: conflicts(`saml\.idp_security_certificate`),
		},
		"metadata URL and manual settings with unknown entity ID": {
			saml: fmt.Sprintf(`
    metadata_url             = "https://idp.example.com/metadata"
    idp_entity_id            = "https://idp.example.com/${terraform_data.unknown.id}"
    sso_url                  = "https://idp.example.com/sso"
    idp_security_certificate = %q`, samlTestCertificate),
			err: conflicts(`saml\.sso_url,saml\.idp_security_certificate`),
		},
		"entity ID without SSO URL and with unknown certificate": {
			saml: `
    idp_entity_id            = "https://idp.example.com/entity"
    idp_security_certificate = terraform_data.unknown.id`,
			err: `(?s)Invalid Attribute Combination.*must\s+be\s+configured\s+together:\s+\[saml\.idp_entity_id,saml\.sso_url,saml\.idp_security_certificate\],\s+but\s+\[saml\.sso_url\]\s+are\s+not\s+configured`,
		},
		"unknown entity ID alone": {
			saml: `
    idp_entity_id = terraform_data.unknown.id`,
			err: notConfigured(`saml\.sso_url,saml\.idp_security_certificate`),
		},
		"unknown entity ID and SSO URL without certificate": {
			saml: `
    idp_entity_id = terraform_data.unknown.id
    sso_url       = "https://idp.example.com/${terraform_data.unknown.id}"`,
			err: notConfigured(`saml\.idp_security_certificate`),
		},
		"unknown entity ID and certificate without SSO URL": {
			saml: `
    idp_entity_id            = terraform_data.unknown.id
    idp_security_certificate = terraform_data.unknown.id`,
			err: notConfigured(`saml\.sso_url`),
		},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			service, server := startIDPConfigTestServer(t)
			tfresource.UnitTest(t, tfresource.TestCase{
				ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
				Steps: []tfresource.TestStep{{
					Config:      config(server.URL, test.saml),
					PlanOnly:    true,
					ExpectError: regexp.MustCompile(test.err),
				}},
			})
			if err := service.checkApplyCount(0)(nil); err != nil {
				t.Error(err)
			}
		})
	}

	t.Run("manual settings with unknown certificate", func(t *testing.T) {
		service, server := startIDPConfigTestServer(t)
		valid := config(server.URL, fmt.Sprintf(`
    idp_entity_id            = "https://idp.example.com/entity"
    sso_url                  = "https://idp.example.com/sso"
    idp_security_certificate = terraform_data.unknown.id != "" ? %q : ""`, samlTestCertificate))
		tfresource.UnitTest(t, tfresource.TestCase{
			ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
			CheckDestroy:             service.checkDeactivated,
			Steps: []tfresource.TestStep{
				{
					Config: valid,
					Check: tfresource.ComposeAggregateTestCheckFunc(
						tfresource.TestCheckResourceAttr(idpConfigResourceAddress, "saml.idp_security_certificate", samlTestCertificate),
						service.checkApplyCount(1),
					),
				},
				{Config: valid, ConfigPlanChecks: idpConfigEmptyPlan},
			},
		})
	})
}

func TestIDPConfigResourceCreateBeforeDestroySameSettingsKeepsReplacementActive(t *testing.T) {
	tests := map[string]bool{
		"deactivated before the plan":            false,
		"deactivated between the plan and apply": true,
	}
	for name, afterPlan := range tests {
		t.Run(name, func(t *testing.T) {
			service, server := startIDPConfigTestServer(t)
			config := idpConfig(server.URL, samlBody(true, `    metadata_url = "https://idp.example.com/metadata"`)+`
  lifecycle {
    create_before_destroy = true
  }
`)
			deactivate := func(config *directoryv1alpha.IdpConfig) { config.Active = false }

			// The post-test destroy runs in a later Terraform run, so it
			// deactivates the replacement.
			tfresource.UnitTest(t, tfresource.TestCase{
				ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
				CheckDestroy:             service.checkDeactivated,
				Steps: []tfresource.TestStep{
					{Config: config},
					{
						PreConfig: func() {
							if afterPlan {
								// The step plans (first read) and then applies the
								// saved plan without refreshing (second read).
								service.changeOnSecondGet(deactivate)
							} else {
								service.update(func(s *idpConfigTestServer) { deactivate(s.config) })
							}
						},
						Taint:  []string{idpConfigResourceAddress},
						Config: config,
						ConfigPlanChecks: tfresource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
							plancheck.ExpectResourceAction(idpConfigResourceAddress, plancheck.ResourceActionCreateBeforeDestroy),
						}},
						Check: tfresource.ComposeAggregateTestCheckFunc(
							tfresource.TestCheckResourceAttr(idpConfigResourceAddress, "active", "true"),
							service.checkActive,
							service.checkApplyCount(2),
						),
					},
					{Config: config, ConfigPlanChecks: idpConfigEmptyPlan},
				},
			})
		})
	}
}
