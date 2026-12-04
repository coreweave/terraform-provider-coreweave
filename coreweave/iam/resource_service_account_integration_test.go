package iam_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"buf.build/gen/go/coreweave/directory/connectrpc/go/v2/coreweave/directory/v1alpha/directoryv1alphaconnect"
	directoryv1alpha "buf.build/gen/go/coreweave/directory/protocolbuffers/go/coreweave/directory/v1alpha"
	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/coreweave/terraform-provider-coreweave/coreweave/iam"
	"github.com/coreweave/terraform-provider-coreweave/internal/provider"
	frameworkfunction "github.com/hashicorp/terraform-plugin-framework/function"
	frameworkprovider "github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	frameworkresource "github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	tfresource "github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"
	"google.golang.org/protobuf/types/known/timestamppb"
)

const serviceAccountResourceAddress = "coreweave_iam_service_account.test"

type serviceAccountTestServer struct {
	directoryv1alphaconnect.UnimplementedDirectoryServiceHandler

	mu          sync.Mutex
	accounts    map[string]*directoryv1alpha.ServiceAccount
	creates     int
	updates     int
	activates   int
	deactivates int

	emptyCreateResponse       bool
	emptyCreateResponseUID    bool
	emptyCreateResponseActive bool
	emptyNextGetResponse      bool
	notFoundGetResponses      int
	staleActiveGetResponses   int
	staleActiveValue          bool
	frozenReplica             map[string]*directoryv1alpha.ServiceAccount
	frozenReplicaGetResponses int
	emptyUpdateResponse       bool
	emptyActivationResponse   bool
	notFoundOnNextUpdateCall  bool
	failActivationChange      bool
	ignoreActivationChange    bool
	cancelDeactivations       bool
}

type planCheckFunc func()

func (check planCheckFunc) CheckPlan(_ context.Context, _ plancheck.CheckPlanRequest, _ *plancheck.CheckPlanResponse) {
	check()
}

// savedStateCheck fails unless the state saved by the previous apply holds
// want for attribute. It only sees that state in a plan made without a
// refresh, so use it as a PostApplyPreRefresh check.
type savedStateCheck struct {
	attribute string
	want      any
}

func (check savedStateCheck) CheckPlan(_ context.Context, request plancheck.CheckPlanRequest, response *plancheck.CheckPlanResponse) {
	for _, change := range request.Plan.ResourceChanges {
		if change.Address != serviceAccountResourceAddress {
			continue
		}
		saved, _ := change.Change.Before.(map[string]any)
		if got := saved[check.attribute]; got != check.want {
			response.Error = fmt.Errorf("the previous apply saved %s=%#v in state, want %#v", check.attribute, got, check.want)
		}
		return
	}
	response.Error = fmt.Errorf("%s is missing from the plan", serviceAccountResourceAddress)
}

// Recovery tests retry quickly so that only the recovery window differs
// between a read-back that eventually succeeds and one that is exhausted.
const (
	testReadBackInitialDelay = time.Millisecond
	testReadBackMaxDelay     = 2 * time.Millisecond
)

type readBackTestProvider struct {
	frameworkprovider.Provider
	timeout time.Duration
}

var _ frameworkprovider.ProviderWithFunctions = &readBackTestProvider{}

func (p *readBackTestProvider) Resources(ctx context.Context) []func() frameworkresource.Resource {
	resources := p.Provider.Resources(ctx)
	for index, factory := range resources {
		switch factory().(type) {
		case *iam.ServiceAccountResource:
			resources[index] = func() frameworkresource.Resource {
				return iam.NewServiceAccountResourceWithReadBackPolicy(p.timeout, testReadBackInitialDelay, testReadBackMaxDelay)
			}
		case *iam.AccessPolicyResource:
			resources[index] = func() frameworkresource.Resource {
				return iam.NewAccessPolicyResourceWithReadBackPolicy(p.timeout, testReadBackInitialDelay, testReadBackMaxDelay)
			}
		}
	}
	return resources
}

func (p *readBackTestProvider) Functions(ctx context.Context) []func() frameworkfunction.Function {
	if providerWithFunctions, ok := p.Provider.(frameworkprovider.ProviderWithFunctions); ok {
		return providerWithFunctions.Functions(ctx)
	}
	return nil
}

func providerFactoriesWithReadBackTimeout(timeout time.Duration) map[string]func() (tfprotov6.ProviderServer, error) {
	factory := providerserver.NewProtocol6WithError(&readBackTestProvider{
		Provider: provider.New("test")(),
		timeout:  timeout,
	})
	return map[string]func() (tfprotov6.ProviderServer, error){"coreweave": factory}
}

func newServiceAccountTestServer() *serviceAccountTestServer {
	return &serviceAccountTestServer{accounts: make(map[string]*directoryv1alpha.ServiceAccount)}
}

func cloneServiceAccount(account *directoryv1alpha.ServiceAccount) *directoryv1alpha.ServiceAccount {
	return proto.Clone(account).(*directoryv1alpha.ServiceAccount)
}

func (s *serviceAccountTestServer) CreateServiceAccount(_ context.Context, request *directoryv1alpha.CreateServiceAccountRequest) (*directoryv1alpha.ServiceAccount, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	name := request.GetParent() + "/serviceAccounts/" + request.GetServiceAccountId()
	if _, exists := s.accounts[name]; exists {
		return nil, connect.Errorf(connect.CodeAlreadyExists, "service account exists")
	}
	s.creates++
	account := &directoryv1alpha.ServiceAccount{
		Name: name, Uid: proto.String(fmt.Sprintf("c4f985e4-a2f0-44f8-937e-%012d", s.creates)), OrgId: proto.String("a1b2c3"),
		Creator: proto.String("organizations/a1b2c3/users/test-user"), DisplayName: request.GetServiceAccount().DisplayName,
		SystemManaged: proto.Bool(false), Active: proto.Bool(true), CreateTime: timestamppb.Now(),
	}
	s.accounts[name] = account
	if s.emptyCreateResponse {
		s.emptyCreateResponse = false
		return nil, nil
	}
	response := cloneServiceAccount(account)
	if s.emptyCreateResponseUID {
		s.emptyCreateResponseUID = false
		response.Uid = nil
	}
	if s.emptyCreateResponseActive {
		s.emptyCreateResponseActive = false
		response.Active = nil
	}
	return response, nil
}

func (s *serviceAccountTestServer) GetServiceAccount(_ context.Context, request *directoryv1alpha.GetServiceAccountRequest) (*directoryv1alpha.ServiceAccount, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.notFoundGetResponses > 0 {
		s.notFoundGetResponses--
		return nil, connect.Errorf(connect.CodeNotFound, "service account not yet visible")
	}
	if s.emptyNextGetResponse {
		s.emptyNextGetResponse = false
		return nil, nil
	}
	if s.frozenReplicaGetResponses > 0 {
		s.frozenReplicaGetResponses--
		account, exists := s.frozenReplica[request.GetName()]
		if !exists {
			return nil, connect.Errorf(connect.CodeNotFound, "service account not found")
		}
		return cloneServiceAccount(account), nil
	}

	account, exists := s.accounts[request.GetName()]
	if !exists {
		return nil, connect.Errorf(connect.CodeNotFound, "service account not found")
	}
	response := cloneServiceAccount(account)
	if s.staleActiveGetResponses > 0 {
		s.staleActiveGetResponses--
		response.Active = proto.Bool(s.staleActiveValue)
	}
	return response, nil
}

func (s *serviceAccountTestServer) UpdateServiceAccount(_ context.Context, request *directoryv1alpha.UpdateServiceAccountRequest) (*directoryv1alpha.ServiceAccount, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.notFoundOnNextUpdateCall {
		s.notFoundOnNextUpdateCall = false
		return nil, connect.Errorf(connect.CodeNotFound, "service account not found")
	}
	account, exists := s.accounts[request.GetServiceAccount().GetName()]
	if !exists {
		return nil, connect.Errorf(connect.CodeNotFound, "service account not found")
	}
	s.updates++
	for _, field := range request.GetUpdateMask().GetPaths() {
		if field == "display_name" {
			account.DisplayName = request.GetServiceAccount().DisplayName
		}
	}
	if s.emptyUpdateResponse {
		s.emptyUpdateResponse = false
		return nil, nil
	}
	return cloneServiceAccount(account), nil
}

func (s *serviceAccountTestServer) ActivateServiceAccount(_ context.Context, request *directoryv1alpha.ActivateServiceAccountRequest) (*directoryv1alpha.ServiceAccount, error) {
	return s.changeServiceAccountActivation(request.GetName(), true)
}

func (s *serviceAccountTestServer) DeactivateServiceAccount(_ context.Context, request *directoryv1alpha.DeactivateServiceAccountRequest) (*directoryv1alpha.ServiceAccount, error) {
	return s.changeServiceAccountActivation(request.GetName(), false)
}

func (s *serviceAccountTestServer) changeServiceAccountActivation(name string, active bool) (*directoryv1alpha.ServiceAccount, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	account, exists := s.accounts[name]
	if !exists {
		return nil, connect.Errorf(connect.CodeNotFound, "service account not found")
	}
	if s.failActivationChange {
		s.failActivationChange = false
		return nil, connect.Errorf(connect.CodePermissionDenied, "activation change denied")
	}
	if s.ignoreActivationChange {
		s.ignoreActivationChange = false
		return cloneServiceAccount(account), nil
	}
	if s.cancelDeactivations && !active {
		// The write never commits, but the next read is served by a replica
		// that still reports an earlier deactivation.
		s.staleActiveGetResponses = 1
		s.staleActiveValue = false
		return nil, connect.Errorf(connect.CodeCanceled, "deactivation write canceled")
	}
	account.Active = proto.Bool(active)
	account.UpdateTime = timestamppb.Now()
	if active {
		s.activates++
	} else {
		s.deactivates++
	}
	if s.emptyActivationResponse {
		s.emptyActivationResponse = false
		return nil, nil
	}
	return cloneServiceAccount(account), nil
}

func (s *serviceAccountTestServer) DeleteServiceAccount(_ context.Context, request *directoryv1alpha.DeleteServiceAccountRequest) (*emptypb.Empty, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if _, exists := s.accounts[request.GetName()]; !exists {
		return nil, connect.Errorf(connect.CodeNotFound, "service account not found")
	}
	delete(s.accounts, request.GetName())
	return &emptypb.Empty{}, nil
}

func (s *serviceAccountTestServer) checkEmpty(*terraform.State) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.accounts) != 0 {
		return fmt.Errorf("expected all service accounts deleted, found %d", len(s.accounts))
	}
	return nil
}

func (s *serviceAccountTestServer) checkCreateCount(expected int) tfresource.TestCheckFunc {
	return func(*terraform.State) error {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.creates != expected {
			return fmt.Errorf("expected %d service account create calls, got %d", expected, s.creates)
		}
		return nil
	}
}

func (s *serviceAccountTestServer) checkActivationCounts(activates, deactivates int) tfresource.TestCheckFunc {
	return func(*terraform.State) error {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.activates != activates || s.deactivates != deactivates {
			return fmt.Errorf("expected %d activate and %d deactivate calls, got %d and %d", activates, deactivates, s.activates, s.deactivates)
		}
		return nil
	}
}

// checkActive reports the activation state held by the writer, which reads
// from a stale replica cannot change.
func (s *serviceAccountTestServer) checkActive(expected bool) tfresource.TestCheckFunc {
	return func(*terraform.State) error {
		s.mu.Lock()
		defer s.mu.Unlock()
		for name, account := range s.accounts {
			if account.GetActive() != expected {
				return fmt.Errorf("expected remote service account %q to have active=%t, got %t", name, expected, account.GetActive())
			}
		}
		return nil
	}
}

func (s *serviceAccountTestServer) checkUpdatedAtMatchesRemote(address string) tfresource.TestCheckFunc {
	return func(state *terraform.State) error {
		s.mu.Lock()
		defer s.mu.Unlock()
		resourceState, exists := state.RootModule().Resources[address]
		if !exists {
			return fmt.Errorf("resource %q is missing from state", address)
		}
		name := resourceState.Primary.Attributes["name"]
		account, exists := s.accounts[name]
		if !exists {
			return fmt.Errorf("service account %q is missing from the fake server", name)
		}
		if account.GetUpdateTime() == nil {
			return fmt.Errorf("service account %q has no remote update time", name)
		}
		want := account.GetUpdateTime().AsTime().Format(time.RFC3339)
		if got := resourceState.Primary.Attributes["updated_at"]; got != want {
			return fmt.Errorf("updated_at does not match the remote service account: got %q, want %q", got, want)
		}
		return nil
	}
}

func (s *serviceAccountTestServer) checkUpdateCount(expected int) tfresource.TestCheckFunc {
	return func(*terraform.State) error {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.updates != expected {
			return fmt.Errorf("expected %d service account update calls, got %d", expected, s.updates)
		}
		return nil
	}
}

func (s *serviceAccountTestServer) removeAll() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.accounts = make(map[string]*directoryv1alpha.ServiceAccount)
}

func (s *serviceAccountTestServer) deactivateAll() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, account := range s.accounts {
		account.Active = proto.Bool(false)
	}
}

func (s *serviceAccountTestServer) setAllDisplayNames(displayName string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, account := range s.accounts {
		account.DisplayName = proto.String(displayName)
	}
}

func (s *serviceAccountTestServer) returnEmptyCreateResponse() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.emptyCreateResponse = true
}

func (s *serviceAccountTestServer) returnEmptyCreateResponseUID() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.emptyCreateResponseUID = true
}

func (s *serviceAccountTestServer) returnEmptyCreateResponseActive() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.emptyCreateResponseActive = true
}

func (s *serviceAccountTestServer) returnEmptyNextGetResponse() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.emptyNextGetResponse = true
}

func (s *serviceAccountTestServer) returnNotFoundOnNextGets(count int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.notFoundGetResponses = count
}

func (s *serviceAccountTestServer) returnStaleActiveOnNextGets(count int, active bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.staleActiveGetResponses = count
	s.staleActiveValue = active
}

// freezeReplica records the current accounts as the view of a read replica
// that stops following the writer.
func (s *serviceAccountTestServer) freezeReplica() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.frozenReplica = make(map[string]*directoryv1alpha.ServiceAccount, len(s.accounts))
	for name, account := range s.accounts {
		s.frozenReplica[name] = cloneServiceAccount(account)
	}
}

func (s *serviceAccountTestServer) returnFrozenReplicaOnNextGets(count int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.frozenReplicaGetResponses = count
}

func (s *serviceAccountTestServer) returnEmptyUpdateResponse() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.emptyUpdateResponse = true
}

func (s *serviceAccountTestServer) returnNotFoundOnNextUpdate() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.notFoundOnNextUpdateCall = true
}

func (s *serviceAccountTestServer) returnEmptyActivationResponse() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.emptyActivationResponse = true
}

func (s *serviceAccountTestServer) failNextActivationChange() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failActivationChange = true
}

func (s *serviceAccountTestServer) ignoreNextActivationChange() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ignoreActivationChange = true
}

// cancelDeactivationsAndReturnStaleRead fails every deactivation with an
// ambiguous error before it commits, and makes the read that follows each
// failure report the account as inactive.
func (s *serviceAccountTestServer) cancelDeactivationsAndReturnStaleRead() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cancelDeactivations = true
}

func startServiceAccountTestServer(t *testing.T) (*serviceAccountTestServer, *httptest.Server) {
	t.Helper()
	service := newServiceAccountTestServer()
	rpcServer := connect.NewServer()
	directoryv1alphaconnect.RegisterDirectoryServiceHandler(rpcServer, service)
	mux := http.NewServeMux()
	connecthttp.Mount(mux, rpcServer, connecthttp.WithReadMaxBytes(0))
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)

	// Provider environment variables take precedence over the test provider
	// block, so force these hermetic tests to use the local fake service.
	t.Setenv(provider.CoreweaveApiEndpointEnvVar, server.URL)
	t.Setenv(provider.CoreweaveApiTokenEnvVar, "test-token")
	return service, server
}

func serviceAccountTestConfig(endpoint, displayName string) string {
	displayNameAttribute := ""
	if displayName != "" {
		displayNameAttribute = fmt.Sprintf("  display_name = %q\n", displayName)
	}
	return fmt.Sprintf(`
provider "coreweave" {
  endpoint = %q
  token    = "test-token"
}

resource "coreweave_iam_service_account" "test" {
  id              = "ci-agent"
  organization_id = "a1b2c3"
%s
}
`, endpoint, displayNameAttribute)
}

func serviceAccountTestConfigWithActive(endpoint, displayName string, active bool) string {
	return fmt.Sprintf(`
provider "coreweave" {
  endpoint = %q
  token    = "test-token"
}

resource "coreweave_iam_service_account" "test" {
  id              = "ci-agent"
  organization_id = "a1b2c3"
  display_name    = %q
  active          = %t
}
`, endpoint, displayName, active)
}

func serviceAccountTestConfigWithIgnoredActive(endpoint, displayName string) string {
	return fmt.Sprintf(`
provider "coreweave" {
  endpoint = %q
  token    = "test-token"
}

resource "coreweave_iam_service_account" "test" {
  id              = "ci-agent"
  organization_id = "a1b2c3"
  display_name    = %q
  active          = true

  lifecycle {
    ignore_changes = [active]
  }
}
`, endpoint, displayName)
}

func serviceAccountTestConfigWithExplicitDisplayName(endpoint, displayName string) string {
	return fmt.Sprintf(`
provider "coreweave" {
  endpoint = %q
  token    = "test-token"
}

resource "coreweave_iam_service_account" "test" {
  id              = "ci-agent"
  organization_id = "a1b2c3"
  display_name    = %q
}
`, endpoint, displayName)
}

func serviceAccountTestConfigWithReplacedDisplayName(endpoint, replacement string) string {
	return fmt.Sprintf(`
provider "coreweave" {
  endpoint = %q
  token    = "test-token"
}

resource "terraform_data" "display_name" {
  input            = "stable display name"
  triggers_replace = %q
}

resource "coreweave_iam_service_account" "test" {
  id              = "ci-agent"
  organization_id = "a1b2c3"
  display_name    = terraform_data.display_name.output
}
`, endpoint, replacement)
}

func serviceAccountTestConfigWithIdentity(endpoint, id, organizationID, displayName string) string {
	return fmt.Sprintf(`
provider "coreweave" {
  endpoint = %q
  token    = "test-token"
}

resource "coreweave_iam_service_account" "test" {
  id              = %q
  organization_id = %q
  display_name    = %q
}
`, endpoint, id, organizationID, displayName)
}

func TestServiceAccountResourceLifecycle(t *testing.T) {
	service, server := startServiceAccountTestServer(t)
	initial := serviceAccountTestConfig(server.URL, "CI agent")
	updated := serviceAccountTestConfig(server.URL, "")

	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
		CheckDestroy:             service.checkEmpty,
		Steps: []tfresource.TestStep{
			{
				Config: initial,
				Check: tfresource.ComposeAggregateTestCheckFunc(
					tfresource.TestCheckResourceAttr(serviceAccountResourceAddress, "name", "organizations/a1b2c3/serviceAccounts/ci-agent"),
					tfresource.TestCheckResourceAttr(serviceAccountResourceAddress, "active", "true"),
					tfresource.TestCheckResourceAttr(serviceAccountResourceAddress, "display_name", "CI agent"),
					tfresource.TestCheckResourceAttrSet(serviceAccountResourceAddress, "uid"),
					tfresource.TestCheckResourceAttrSet(serviceAccountResourceAddress, "created_at"),
					tfresource.TestCheckNoResourceAttr(serviceAccountResourceAddress, "updated_at"),
				),
			},
			{
				ResourceName:      serviceAccountResourceAddress,
				ImportState:       true,
				ImportStateId:     "organizations/a1b2c3/serviceAccounts/ci-agent",
				ImportStateVerify: true,
			},
			{
				Config: updated,
				Check: tfresource.ComposeAggregateTestCheckFunc(
					tfresource.TestCheckResourceAttr(serviceAccountResourceAddress, "active", "true"),
					tfresource.TestCheckNoResourceAttr(serviceAccountResourceAddress, "display_name"),
				),
			},
		},
	})
}

func TestServiceAccountResourceManagesActivationLifecycle(t *testing.T) {
	service, server := startServiceAccountTestServer(t)
	deactivated := serviceAccountTestConfigWithActive(server.URL, "Managed activation", false)
	activated := serviceAccountTestConfigWithActive(server.URL, "Managed activation", true)
	var uid string

	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
		CheckDestroy:             service.checkEmpty,
		Steps: []tfresource.TestStep{
			{
				Config: deactivated,
				Check: tfresource.ComposeAggregateTestCheckFunc(
					tfresource.TestCheckResourceAttr(serviceAccountResourceAddress, "active", "false"),
					service.checkActivationCounts(0, 1),
					func(state *terraform.State) error {
						uid = state.RootModule().Resources[serviceAccountResourceAddress].Primary.Attributes["uid"]
						return nil
					},
				),
			},
			{
				Config: activated,
				ConfigPlanChecks: tfresource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(serviceAccountResourceAddress, plancheck.ResourceActionUpdate),
				}},
				Check: tfresource.ComposeAggregateTestCheckFunc(
					tfresource.TestCheckResourceAttr(serviceAccountResourceAddress, "active", "true"),
					service.checkActivationCounts(1, 1),
					func(state *terraform.State) error {
						if got := state.RootModule().Resources[serviceAccountResourceAddress].Primary.Attributes["uid"]; got != uid {
							return fmt.Errorf("UID changed during activation: %q -> %q", uid, got)
						}
						return nil
					},
				),
			},
			{
				Config: deactivated,
				Check: tfresource.ComposeAggregateTestCheckFunc(
					tfresource.TestCheckResourceAttr(serviceAccountResourceAddress, "active", "false"),
					service.checkActivationCounts(1, 2),
				),
			},
		},
	})
}

func TestServiceAccountResourceCreateDeactivationFailureExplainsUntaintRecovery(t *testing.T) {
	service, server := startServiceAccountTestServer(t)
	service.failNextActivationChange()

	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
		CheckDestroy:             service.checkEmpty,
		Steps: []tfresource.TestStep{{
			Config:      serviceAccountTestConfigWithActive(server.URL, "Deactivation failure", false),
			ExpectError: regexp.MustCompile(`(?s)created.*could not deactivate.*terraform untaint.*retry.*in place`),
		}},
	})
}

func TestServiceAccountResourceCreateActivationMismatchExplainsUntaintRecovery(t *testing.T) {
	service, server := startServiceAccountTestServer(t)
	service.ignoreNextActivationChange()

	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: providerFactoriesWithReadBackTimeout(15 * time.Millisecond),
		CheckDestroy:             service.checkEmpty,
		Steps: []tfresource.TestStep{{
			Config:      serviceAccountTestConfigWithActive(server.URL, "Deactivation mismatch", false),
			ExpectError: regexp.MustCompile(`(?s)created.*did not apply active=false.*terraform untaint.*retry.*in place`),
		}},
	})
}

func TestServiceAccountResourceCreateRecoversActivationNotFound(t *testing.T) {
	service, server := startServiceAccountTestServer(t)
	service.returnEmptyActivationResponse()
	service.returnNotFoundOnNextGets(1)

	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: providerFactoriesWithReadBackTimeout(100 * time.Millisecond),
		CheckDestroy:             service.checkEmpty,
		Steps: []tfresource.TestStep{{
			Config: serviceAccountTestConfigWithActive(server.URL, "Eventually visible deactivation", false),
			Check: tfresource.ComposeAggregateTestCheckFunc(
				tfresource.TestCheckResourceAttr(serviceAccountResourceAddress, "active", "false"),
				service.checkActivationCounts(0, 1),
				service.checkCreateCount(1),
			),
		}},
	})
}

func TestServiceAccountResourceCreateRecoversStaleActivationRead(t *testing.T) {
	service, server := startServiceAccountTestServer(t)
	service.returnEmptyActivationResponse()
	service.returnStaleActiveOnNextGets(1, true)

	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: providerFactoriesWithReadBackTimeout(100 * time.Millisecond),
		CheckDestroy:             service.checkEmpty,
		Steps: []tfresource.TestStep{{
			Config: serviceAccountTestConfigWithActive(server.URL, "Eventually consistent deactivation", false),
			Check: tfresource.ComposeAggregateTestCheckFunc(
				tfresource.TestCheckResourceAttr(serviceAccountResourceAddress, "active", "false"),
				service.checkActivationCounts(0, 1),
				service.checkCreateCount(1),
			),
		}},
	})
}

func TestServiceAccountResourceRecoversEmptyActivationResponse(t *testing.T) {
	service, server := startServiceAccountTestServer(t)
	initial := serviceAccountTestConfigWithActive(server.URL, "Activation recovery", true)
	deactivated := serviceAccountTestConfigWithActive(server.URL, "Activation recovery", false)

	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
		CheckDestroy:             service.checkEmpty,
		Steps: []tfresource.TestStep{
			{Config: initial},
			{
				Config:    deactivated,
				PreConfig: service.returnEmptyActivationResponse,
				Check: tfresource.ComposeAggregateTestCheckFunc(
					tfresource.TestCheckResourceAttr(serviceAccountResourceAddress, "active", "false"),
					service.checkActivationCounts(0, 1),
				),
			},
		},
	})
}

func TestServiceAccountResourcePreservesDisplayNameWhenActivationFails(t *testing.T) {
	service, server := startServiceAccountTestServer(t)
	initial := serviceAccountTestConfigWithActive(server.URL, "Initial", true)
	updated := serviceAccountTestConfigWithActive(server.URL, "Updated", false)

	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
		CheckDestroy:             service.checkEmpty,
		Steps: []tfresource.TestStep{
			{Config: initial},
			{
				Config:      updated,
				PreConfig:   service.failNextActivationChange,
				ExpectError: regexp.MustCompile("activation change denied"),
			},
			{
				Config: updated,
				Check: tfresource.ComposeAggregateTestCheckFunc(
					tfresource.TestCheckResourceAttr(serviceAccountResourceAddress, "display_name", "Updated"),
					tfresource.TestCheckResourceAttr(serviceAccountResourceAddress, "active", "false"),
					service.checkUpdateCount(1),
				),
			},
		},
	})
}

func TestServiceAccountResourceReturnsErrorWhenDeactivationIsUnconfirmed(t *testing.T) {
	service, server := startServiceAccountTestServer(t)
	inactive := serviceAccountTestConfigWithActive(server.URL, "Write failure", false)
	active := serviceAccountTestConfigWithActive(server.URL, "Write failure", true)

	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: providerFactoriesWithReadBackTimeout(100 * time.Millisecond),
		CheckDestroy:             service.checkEmpty,
		Steps: []tfresource.TestStep{
			{Config: inactive},
			{Config: active},
			{
				Config:      inactive,
				PreConfig:   service.cancelDeactivationsAndReturnStaleRead,
				ExpectError: regexp.MustCompile("deactivation write canceled"),
			},
		},
	})
}

func TestServiceAccountResourceCorrectsManagedActivationDrift(t *testing.T) {
	service, server := startServiceAccountTestServer(t)
	config := serviceAccountTestConfigWithActive(server.URL, "Managed drift", true)

	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
		CheckDestroy:             service.checkEmpty,
		Steps: []tfresource.TestStep{
			{Config: config},
			{
				Config:    config,
				PreConfig: service.deactivateAll,
				ConfigPlanChecks: tfresource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(serviceAccountResourceAddress, plancheck.ResourceActionUpdate),
				}},
				Check: tfresource.ComposeAggregateTestCheckFunc(
					tfresource.TestCheckResourceAttr(serviceAccountResourceAddress, "active", "true"),
					service.checkActivationCounts(1, 0),
				),
			},
		},
	})
}

func TestServiceAccountResourceHonorsIgnoredActivationChanges(t *testing.T) {
	service, server := startServiceAccountTestServer(t)
	initial := serviceAccountTestConfigWithIgnoredActive(server.URL, "Initial")
	updated := serviceAccountTestConfigWithIgnoredActive(server.URL, "Updated")

	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
		CheckDestroy:             service.checkEmpty,
		Steps: []tfresource.TestStep{
			{Config: initial},
			{
				Config:    updated,
				PreConfig: service.deactivateAll,
				ConfigPlanChecks: tfresource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(serviceAccountResourceAddress, plancheck.ResourceActionUpdate),
				}},
				Check: tfresource.ComposeAggregateTestCheckFunc(
					tfresource.TestCheckResourceAttr(serviceAccountResourceAddress, "display_name", "Updated"),
					tfresource.TestCheckResourceAttr(serviceAccountResourceAddress, "active", "false"),
					service.checkActivationCounts(0, 0),
				),
			},
		},
	})
}

func TestServiceAccountResourceDoesNotApplyUnplannedIgnoredActivationDrift(t *testing.T) {
	service, server := startServiceAccountTestServer(t)
	initial := serviceAccountTestConfigWithIgnoredActive(server.URL, "Initial")
	updated := serviceAccountTestConfigWithIgnoredActive(server.URL, "Updated")

	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
		CheckDestroy:             service.checkEmpty,
		Steps: []tfresource.TestStep{
			{Config: initial},
			{
				Config: updated,
				ConfigPlanChecks: tfresource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(serviceAccountResourceAddress, plancheck.ResourceActionUpdate),
					planCheckFunc(service.deactivateAll),
				}},
				Check: tfresource.ComposeAggregateTestCheckFunc(
					tfresource.TestCheckResourceAttr(serviceAccountResourceAddress, "display_name", "Updated"),
					tfresource.TestCheckResourceAttr(serviceAccountResourceAddress, "active", "true"),
					service.checkActivationCounts(0, 0),
				),
			},
		},
	})
}

func TestServiceAccountResourceDoesNotApplyUnplannedActivationDrift(t *testing.T) {
	service, server := startServiceAccountTestServer(t)
	initial := serviceAccountTestConfigWithActive(server.URL, "Initial", true)
	updated := serviceAccountTestConfigWithActive(server.URL, "Updated", true)

	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
		CheckDestroy:             service.checkEmpty,
		Steps: []tfresource.TestStep{
			{Config: initial},
			{
				Config:             updated,
				ExpectNonEmptyPlan: true,
				ConfigPlanChecks: tfresource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					planCheckFunc(service.deactivateAll),
				}},
				Check: tfresource.ComposeAggregateTestCheckFunc(
					tfresource.TestCheckResourceAttr(serviceAccountResourceAddress, "display_name", "Updated"),
					tfresource.TestCheckResourceAttr(serviceAccountResourceAddress, "active", "true"),
					service.checkActivationCounts(0, 0),
				),
			},
		},
	})
}

func TestServiceAccountResourceHonorsPlannedDeactivation(t *testing.T) {
	service, server := startServiceAccountTestServer(t)
	inactive := serviceAccountTestConfigWithActive(server.URL, "Replica lag", false)
	active := serviceAccountTestConfigWithActive(server.URL, "Replica lag", true)

	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
		CheckDestroy:             service.checkEmpty,
		Steps: []tfresource.TestStep{
			{Config: inactive},
			{Config: active},
			{
				Config: inactive,
				ConfigPlanChecks: tfresource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(serviceAccountResourceAddress, plancheck.ResourceActionUpdate),
					planCheckFunc(func() { service.returnStaleActiveOnNextGets(1, false) }),
				}},
				Check: tfresource.ComposeAggregateTestCheckFunc(
					tfresource.TestCheckResourceAttr(serviceAccountResourceAddress, "active", "false"),
					service.checkActivationCounts(1, 2),
				),
			},
		},
	})
}

func TestServiceAccountResourceDeactivatesWhenReplicaReadFails(t *testing.T) {
	service, server := startServiceAccountTestServer(t)
	active := serviceAccountTestConfigWithActive(server.URL, "Replica lag", true)
	inactive := serviceAccountTestConfigWithActive(server.URL, "Replica lag", false)

	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
		CheckDestroy:             service.checkEmpty,
		Steps: []tfresource.TestStep{
			{Config: active},
			{
				Config: inactive,
				ConfigPlanChecks: tfresource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(serviceAccountResourceAddress, plancheck.ResourceActionUpdate),
					// The writer holds the account, but no read finds it during the apply.
					planCheckFunc(func() { service.returnNotFoundOnNextGets(1000) }),
				}},
				Check: tfresource.ComposeAggregateTestCheckFunc(
					tfresource.TestCheckResourceAttr(serviceAccountResourceAddress, "active", "false"),
					service.checkActivationCounts(0, 1),
					service.checkActive(false),
					// The replica catches up before the test harness refreshes.
					func(*terraform.State) error { service.returnNotFoundOnNextGets(0); return nil },
				),
			},
		},
	})
}

func TestServiceAccountResourceDeactivatesAfterEmptyUpdateResponseWhenReplicaReadFails(t *testing.T) {
	service, server := startServiceAccountTestServer(t)
	initial := serviceAccountTestConfigWithActive(server.URL, "Initial", true)
	updated := serviceAccountTestConfigWithActive(server.URL, "Updated", false)

	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: providerFactoriesWithReadBackTimeout(20 * time.Millisecond),
		CheckDestroy:             service.checkEmpty,
		Steps: []tfresource.TestStep{
			{Config: initial},
			{
				Config: updated,
				ConfigPlanChecks: tfresource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(serviceAccountResourceAddress, plancheck.ResourceActionUpdate),
					planCheckFunc(func() {
						// The rename succeeds with an empty response, and no read
						// finds the account during the apply.
						service.returnEmptyUpdateResponse()
						service.returnNotFoundOnNextGets(1000)
					}),
				}},
				Check: tfresource.ComposeAggregateTestCheckFunc(
					tfresource.TestCheckResourceAttr(serviceAccountResourceAddress, "display_name", "Updated"),
					tfresource.TestCheckResourceAttr(serviceAccountResourceAddress, "active", "false"),
					service.checkUpdateCount(1),
					service.checkActivationCounts(0, 1),
					service.checkActive(false),
					service.checkUpdatedAtMatchesRemote(serviceAccountResourceAddress),
					// The replica catches up before the test harness refreshes.
					func(*terraform.State) error { service.returnNotFoundOnNextGets(0); return nil },
				),
			},
		},
	})
}

func TestServiceAccountResourcePreservesPlannedDisplayNameDuringActivation(t *testing.T) {
	service, server := startServiceAccountTestServer(t)
	initial := serviceAccountTestConfigWithActive(server.URL, "Planned display name", true)
	deactivated := serviceAccountTestConfigWithActive(server.URL, "Planned display name", false)

	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
		CheckDestroy:             service.checkEmpty,
		Steps: []tfresource.TestStep{
			{Config: initial},
			{
				Config:             deactivated,
				ExpectNonEmptyPlan: true,
				ConfigPlanChecks: tfresource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					planCheckFunc(func() { service.setAllDisplayNames("Remote drift after planning") }),
				}},
				Check: tfresource.ComposeAggregateTestCheckFunc(
					tfresource.TestCheckResourceAttr(serviceAccountResourceAddress, "display_name", "Planned display name"),
					tfresource.TestCheckResourceAttr(serviceAccountResourceAddress, "active", "false"),
					service.checkActivationCounts(0, 1),
					service.checkUpdatedAtMatchesRemote(serviceAccountResourceAddress),
				),
			},
		},
	})
}

func TestServiceAccountResourceCreateDeactivatesWhenCreateReadBackIsStale(t *testing.T) {
	service, server := startServiceAccountTestServer(t)
	config := serviceAccountTestConfigWithActive(server.URL, "Replaced while inactive", false)

	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
		CheckDestroy:             service.checkEmpty,
		Steps: []tfresource.TestStep{
			{Config: config},
			{
				Config: config,
				Taint:  []string{serviceAccountResourceAddress},
				ConfigPlanChecks: tfresource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(serviceAccountResourceAddress, plancheck.ResourceActionDestroyBeforeCreate),
					planCheckFunc(func() {
						// The read that recovers the empty create response still
						// reports the inactive account that is being replaced.
						service.freezeReplica()
						service.returnFrozenReplicaOnNextGets(1)
						service.returnEmptyCreateResponse()
					}),
				}},
				Check: tfresource.ComposeAggregateTestCheckFunc(
					tfresource.TestCheckResourceAttr(serviceAccountResourceAddress, "active", "false"),
					tfresource.TestCheckResourceAttr(serviceAccountResourceAddress, "uid", "c4f985e4-a2f0-44f8-937e-000000000002"),
					service.checkCreateCount(2),
					service.checkActivationCounts(0, 2),
					service.checkActive(false),
				),
			},
		},
	})
}

func TestServiceAccountResourceCreateDeactivatesWhenCreateResponseOmitsActive(t *testing.T) {
	service, server := startServiceAccountTestServer(t)
	service.returnEmptyCreateResponseActive()

	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
		CheckDestroy:             service.checkEmpty,
		Steps: []tfresource.TestStep{{
			Config: serviceAccountTestConfigWithActive(server.URL, "Unreported activation state", false),
			Check: tfresource.ComposeAggregateTestCheckFunc(
				tfresource.TestCheckResourceAttr(serviceAccountResourceAddress, "active", "false"),
				service.checkActivationCounts(0, 1),
				service.checkActive(false),
			),
		}},
	})
}

func TestServiceAccountResourceDoesNotAssumeUnreportedActivationState(t *testing.T) {
	service, server := startServiceAccountTestServer(t)
	service.returnEmptyCreateResponseActive()

	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
		CheckDestroy:             service.checkEmpty,
		Steps: []tfresource.TestStep{{
			Config: serviceAccountTestConfig(server.URL, "Unreported activation state"),
			Check: tfresource.ComposeAggregateTestCheckFunc(
				tfresource.TestCheckNoResourceAttr(serviceAccountResourceAddress, "active"),
				service.checkActivationCounts(0, 0),
				service.checkActive(true),
			),
		}},
	})
}

func TestServiceAccountResourceRejectsUnappliedDeactivationDespiteStaleRead(t *testing.T) {
	service, server := startServiceAccountTestServer(t)
	inactive := serviceAccountTestConfigWithActive(server.URL, "Unapplied deactivation", false)
	active := serviceAccountTestConfigWithActive(server.URL, "Unapplied deactivation", true)

	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
		CheckDestroy:             service.checkEmpty,
		Steps: []tfresource.TestStep{
			{Config: inactive},
			{Config: active},
			{
				Config: inactive,
				ConfigPlanChecks: tfresource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(serviceAccountResourceAddress, plancheck.ResourceActionUpdate),
					planCheckFunc(func() {
						// The response reports that the account is still active, while
						// every read still reports the earlier deactivation.
						service.ignoreNextActivationChange()
						service.returnStaleActiveOnNextGets(2, false)
					}),
				}},
				ExpectError: regexp.MustCompile(`did not apply the requested service account activation\s+state`),
			},
			{
				Config:             inactive,
				PreConfig:          func() { service.returnStaleActiveOnNextGets(0, false) },
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
				ConfigPlanChecks: tfresource.ConfigPlanChecks{PostApplyPreRefresh: []plancheck.PlanCheck{
					savedStateCheck{attribute: "active", want: true},
					plancheck.ExpectResourceAction(serviceAccountResourceAddress, plancheck.ResourceActionUpdate),
				}},
			},
			{
				Config: inactive,
				Check: tfresource.ComposeAggregateTestCheckFunc(
					tfresource.TestCheckResourceAttr(serviceAccountResourceAddress, "active", "false"),
					service.checkActivationCounts(1, 2),
					service.checkActive(false),
				),
			},
		},
	})
}

func TestServiceAccountResourceCreateRejectsUnappliedDeactivationDespiteStaleRead(t *testing.T) {
	service, server := startServiceAccountTestServer(t)
	service.ignoreNextActivationChange()
	service.returnStaleActiveOnNextGets(1, false)

	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
		CheckDestroy:             service.checkEmpty,
		Steps: []tfresource.TestStep{{
			Config:      serviceAccountTestConfigWithActive(server.URL, "Unapplied deactivation", false),
			ExpectError: regexp.MustCompile(`(?s)created.*did not apply active=false.*terraform untaint.*retry.*in place`),
		}},
	})
}

func TestServiceAccountResourceCreateActivationReadBackIgnoresReplacedAccount(t *testing.T) {
	service, server := startServiceAccountTestServer(t)
	config := serviceAccountTestConfigWithActive(server.URL, "Replaced while inactive", false)

	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: providerFactoriesWithReadBackTimeout(5 * time.Second),
		CheckDestroy:             service.checkEmpty,
		Steps: []tfresource.TestStep{
			{Config: config},
			{
				Config: config,
				Taint:  []string{serviceAccountResourceAddress},
				ConfigPlanChecks: tfresource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					planCheckFunc(func() {
						// The read that recovers the empty deactivation response still
						// reports the inactive account that is being replaced.
						service.freezeReplica()
						service.returnFrozenReplicaOnNextGets(1)
						service.returnEmptyActivationResponse()
					}),
				}},
				Check: tfresource.ComposeAggregateTestCheckFunc(
					tfresource.TestCheckResourceAttr(serviceAccountResourceAddress, "active", "false"),
					tfresource.TestCheckResourceAttr(serviceAccountResourceAddress, "uid", "c4f985e4-a2f0-44f8-937e-000000000002"),
					service.checkUpdatedAtMatchesRemote(serviceAccountResourceAddress),
					service.checkActivationCounts(0, 2),
				),
			},
		},
	})
}

func TestServiceAccountResourceKeepsActivationStateWhenDeactivationFails(t *testing.T) {
	service, server := startServiceAccountTestServer(t)
	inactive := serviceAccountTestConfigWithActive(server.URL, "Failed write", false)
	active := serviceAccountTestConfigWithActive(server.URL, "Failed write", true)

	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
		CheckDestroy:             service.checkEmpty,
		Steps: []tfresource.TestStep{
			{Config: inactive},
			{Config: active},
			{
				Config: inactive,
				ConfigPlanChecks: tfresource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					planCheckFunc(func() {
						// Any read during the apply still reports the earlier
						// deactivation, which is also the planned value.
						service.returnStaleActiveOnNextGets(1, false)
						service.failNextActivationChange()
					}),
				}},
				ExpectError: regexp.MustCompile("activation change denied"),
			},
			{
				Config:             inactive,
				PreConfig:          func() { service.returnStaleActiveOnNextGets(0, false) },
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
				ConfigPlanChecks: tfresource.ConfigPlanChecks{PostApplyPreRefresh: []plancheck.PlanCheck{
					savedStateCheck{attribute: "active", want: true},
					plancheck.ExpectResourceAction(serviceAccountResourceAddress, plancheck.ResourceActionUpdate),
				}},
			},
		},
	})
}

func TestServiceAccountResourceKeepsActivationStateWhenDeactivationFailsAfterEmptyUpdateResponse(t *testing.T) {
	service, server := startServiceAccountTestServer(t)
	inactive := serviceAccountTestConfigWithActive(server.URL, "Initial", false)
	active := serviceAccountTestConfigWithActive(server.URL, "Initial", true)
	renamedInactive := serviceAccountTestConfigWithActive(server.URL, "Renamed", false)

	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
		CheckDestroy:             service.checkEmpty,
		Steps: []tfresource.TestStep{
			{Config: inactive},
			{Config: active},
			{
				Config: renamedInactive,
				ConfigPlanChecks: tfresource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					planCheckFunc(func() {
						// The update response is empty, and any read during the apply
						// still reports the earlier deactivation, which is also the
						// planned value.
						service.returnEmptyUpdateResponse()
						service.returnStaleActiveOnNextGets(1, false)
						service.failNextActivationChange()
					}),
				}},
				ExpectError: regexp.MustCompile("activation change denied"),
			},
			{
				Config:             renamedInactive,
				PreConfig:          func() { service.returnStaleActiveOnNextGets(0, false) },
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
				ConfigPlanChecks: tfresource.ConfigPlanChecks{PostApplyPreRefresh: []plancheck.PlanCheck{
					savedStateCheck{attribute: "active", want: true},
					savedStateCheck{attribute: "display_name", want: "Renamed"},
				}},
			},
		},
	})
}

func TestServiceAccountResourceKeepsDisplayNameWhenDeactivationFails(t *testing.T) {
	service, server := startServiceAccountTestServer(t)
	initial := serviceAccountTestConfigWithActive(server.URL, "Old name", true)
	renamed := serviceAccountTestConfigWithActive(server.URL, "New name", true)
	deactivated := serviceAccountTestConfigWithActive(server.URL, "New name", false)

	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
		CheckDestroy:             service.checkEmpty,
		Steps: []tfresource.TestStep{
			{Config: initial},
			{Config: renamed, PreConfig: service.freezeReplica},
			{
				Config: deactivated,
				ConfigPlanChecks: tfresource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					planCheckFunc(func() {
						// Any read during the apply has not seen the rename.
						service.returnFrozenReplicaOnNextGets(1)
						service.failNextActivationChange()
					}),
				}},
				ExpectError: regexp.MustCompile("activation change denied"),
			},
			{
				Config:             deactivated,
				PreConfig:          func() { service.returnFrozenReplicaOnNextGets(0) },
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
				ConfigPlanChecks: tfresource.ConfigPlanChecks{PostApplyPreRefresh: []plancheck.PlanCheck{
					savedStateCheck{attribute: "display_name", want: "New name"},
				}},
			},
		},
	})
}

func TestServiceAccountResourceKeepsUpdatedDisplayNameWhenActivationIsUnconfirmed(t *testing.T) {
	service, server := startServiceAccountTestServer(t)
	initial := serviceAccountTestConfigWithActive(server.URL, "Initial", true)
	updated := serviceAccountTestConfigWithActive(server.URL, "Updated", false)

	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: providerFactoriesWithReadBackTimeout(20 * time.Millisecond),
		CheckDestroy:             service.checkEmpty,
		Steps: []tfresource.TestStep{
			{Config: initial},
			{
				Config: updated,
				ConfigPlanChecks: tfresource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					planCheckFunc(func() {
						// The rename is confirmed by its response. The deactivation
						// response is empty, and the replica sees neither change
						// before the read-back window closes.
						service.freezeReplica()
						service.returnFrozenReplicaOnNextGets(1000)
						service.returnEmptyActivationResponse()
					}),
				}},
				ExpectError: regexp.MustCompile(`did not apply the requested service account activation\s+state`),
			},
			{
				// The replica still lags, so both plans still propose the changes.
				Config:             updated,
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
				ConfigPlanChecks: tfresource.ConfigPlanChecks{PostApplyPreRefresh: []plancheck.PlanCheck{
					savedStateCheck{attribute: "display_name", want: "Updated"},
					savedStateCheck{attribute: "active", want: true},
				}},
			},
			{
				Config:    updated,
				PreConfig: func() { service.returnFrozenReplicaOnNextGets(0) },
				Check: tfresource.ComposeAggregateTestCheckFunc(
					tfresource.TestCheckResourceAttr(serviceAccountResourceAddress, "display_name", "Updated"),
					tfresource.TestCheckResourceAttr(serviceAccountResourceAddress, "active", "false"),
					service.checkUpdateCount(1),
					service.checkActivationCounts(0, 1),
				),
			},
		},
	})
}

func TestServiceAccountResourceKeepsUpdatedDisplayNameWhenUpdateReadBackFails(t *testing.T) {
	service, server := startServiceAccountTestServer(t)
	initial := serviceAccountTestConfig(server.URL, "Initial")
	updated := serviceAccountTestConfig(server.URL, "Updated")

	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
		CheckDestroy:             service.checkEmpty,
		Steps: []tfresource.TestStep{
			{Config: initial},
			{
				Config: updated,
				ConfigPlanChecks: tfresource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					planCheckFunc(func() {
						service.returnEmptyUpdateResponse()
						service.returnEmptyNextGetResponse()
					}),
				}},
				ExpectError: regexp.MustCompile(`mutation\s+response\s+was\s+invalid`),
			},
			{
				Config:   updated,
				PlanOnly: true,
				ConfigPlanChecks: tfresource.ConfigPlanChecks{PostApplyPreRefresh: []plancheck.PlanCheck{
					savedStateCheck{attribute: "display_name", want: "Updated"},
				}},
			},
		},
	})
}

func TestServiceAccountResourceNotFoundRemovesState(t *testing.T) {
	service, server := startServiceAccountTestServer(t)
	config := serviceAccountTestConfig(server.URL, "Not found")

	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
		CheckDestroy:             service.checkEmpty,
		Steps: []tfresource.TestStep{
			{Config: config},
			{
				Config:             config,
				PreConfig:          service.removeAll,
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
		},
	})
}

func TestServiceAccountResourceResolvedNoOpUpdate(t *testing.T) {
	service, server := startServiceAccountTestServer(t)

	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
		CheckDestroy:             service.checkEmpty,
		Steps: []tfresource.TestStep{
			{
				Config: serviceAccountTestConfigWithReplacedDisplayName(server.URL, "initial"),
				Check:  tfresource.TestCheckResourceAttr(serviceAccountResourceAddress, "display_name", "stable display name"),
			},
			{
				Config: serviceAccountTestConfigWithReplacedDisplayName(server.URL, "replacement"),
				Check: tfresource.ComposeAggregateTestCheckFunc(
					tfresource.TestCheckResourceAttr(serviceAccountResourceAddress, "display_name", "stable display name"),
					tfresource.TestCheckResourceAttrSet(serviceAccountResourceAddress, "uid"),
					tfresource.TestCheckResourceAttrSet(serviceAccountResourceAddress, "created_at"),
					tfresource.TestCheckNoResourceAttr(serviceAccountResourceAddress, "updated_at"),
				),
			},
		},
	})
}

func TestServiceAccountResourceRecoversEmptyCreateResponse(t *testing.T) {
	service, server := startServiceAccountTestServer(t)
	service.returnEmptyCreateResponse()

	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
		CheckDestroy:             service.checkEmpty,
		Steps: []tfresource.TestStep{{
			Config: serviceAccountTestConfig(server.URL, "Empty create response"),
			Check: tfresource.ComposeAggregateTestCheckFunc(
				tfresource.TestCheckResourceAttr(serviceAccountResourceAddress, "name", "organizations/a1b2c3/serviceAccounts/ci-agent"),
				tfresource.TestCheckResourceAttrSet(serviceAccountResourceAddress, "uid"),
			),
		}},
	})
}

func TestServiceAccountResourceRecoversCreateResponseWithoutUID(t *testing.T) {
	service, server := startServiceAccountTestServer(t)
	service.returnEmptyCreateResponseUID()

	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
		CheckDestroy:             service.checkEmpty,
		Steps: []tfresource.TestStep{{
			Config: serviceAccountTestConfig(server.URL, "Missing UID"),
			Check: tfresource.ComposeAggregateTestCheckFunc(
				tfresource.TestCheckResourceAttr(serviceAccountResourceAddress, "name", "organizations/a1b2c3/serviceAccounts/ci-agent"),
				tfresource.TestCheckResourceAttrSet(serviceAccountResourceAddress, "uid"),
			),
		}},
	})
}

func TestServiceAccountResourceRetriesNotFoundCreateReadBack(t *testing.T) {
	service, server := startServiceAccountTestServer(t)
	service.returnEmptyCreateResponse()
	service.returnNotFoundOnNextGets(2)

	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: providerFactoriesWithReadBackTimeout(100 * time.Millisecond),
		CheckDestroy:             service.checkEmpty,
		Steps: []tfresource.TestStep{{
			Config: serviceAccountTestConfig(server.URL, "Eventually visible"),
			Check: tfresource.ComposeAggregateTestCheckFunc(
				tfresource.TestCheckResourceAttr(serviceAccountResourceAddress, "name", "organizations/a1b2c3/serviceAccounts/ci-agent"),
				tfresource.TestCheckResourceAttr(serviceAccountResourceAddress, "uid", "c4f985e4-a2f0-44f8-937e-000000000001"),
				service.checkCreateCount(1),
			),
		}},
	})
}

func TestServiceAccountResourceTaintsWhenCreateReadBackRemainsNotFound(t *testing.T) {
	service, server := startServiceAccountTestServer(t)
	service.returnEmptyCreateResponse()
	service.returnNotFoundOnNextGets(1_000)
	config := serviceAccountTestConfig(server.URL, "Create recovery")

	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: providerFactoriesWithReadBackTimeout(15 * time.Millisecond),
		CheckDestroy:             service.checkEmpty,
		Steps: []tfresource.TestStep{
			{
				Config:      config,
				ExpectError: regexp.MustCompile(`(?s)marks.*tainted.*terraform untaint`),
			},
			{
				Config:    config,
				PreConfig: func() { service.returnNotFoundOnNextGets(0) },
				ConfigPlanChecks: tfresource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(serviceAccountResourceAddress, plancheck.ResourceActionDestroyBeforeCreate),
				}},
				Check: tfresource.ComposeAggregateTestCheckFunc(
					tfresource.TestCheckResourceAttr(serviceAccountResourceAddress, "name", "organizations/a1b2c3/serviceAccounts/ci-agent"),
					tfresource.TestCheckResourceAttr(serviceAccountResourceAddress, "uid", "c4f985e4-a2f0-44f8-937e-000000000002"),
					service.checkCreateCount(2),
				),
			},
		},
	})
}

func TestServiceAccountResourceTaintsWhenCreateReadBackIsInvalid(t *testing.T) {
	service, server := startServiceAccountTestServer(t)
	service.returnEmptyCreateResponse()
	service.returnEmptyNextGetResponse()
	config := serviceAccountTestConfig(server.URL, "Invalid read-back")

	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
		CheckDestroy:             service.checkEmpty,
		Steps: []tfresource.TestStep{
			{
				Config:      config,
				ExpectError: regexp.MustCompile(`(?s)marks.*tainted.*terraform untaint`),
			},
			{
				Config: config,
				ConfigPlanChecks: tfresource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(serviceAccountResourceAddress, plancheck.ResourceActionDestroyBeforeCreate),
				}},
				Check: tfresource.ComposeAggregateTestCheckFunc(
					tfresource.TestCheckResourceAttr(serviceAccountResourceAddress, "name", "organizations/a1b2c3/serviceAccounts/ci-agent"),
					tfresource.TestCheckResourceAttr(serviceAccountResourceAddress, "uid", "c4f985e4-a2f0-44f8-937e-000000000002"),
					service.checkCreateCount(2),
				),
			},
		},
	})
}

func TestServiceAccountResourceAcceptsActivationDriftDuringUpdate(t *testing.T) {
	service, server := startServiceAccountTestServer(t)
	initial := serviceAccountTestConfig(server.URL, "Initial")
	updated := serviceAccountTestConfig(server.URL, "Updated")

	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
		CheckDestroy:             service.checkEmpty,
		Steps: []tfresource.TestStep{
			{Config: initial},
			{
				Config: updated,
				ConfigPlanChecks: tfresource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					planCheckFunc(service.deactivateAll),
				}},
				Check: tfresource.ComposeAggregateTestCheckFunc(
					tfresource.TestCheckResourceAttr(serviceAccountResourceAddress, "display_name", "Updated"),
					tfresource.TestCheckResourceAttr(serviceAccountResourceAddress, "active", "true"),
				),
			},
			{
				Config: initial,
				ConfigPlanChecks: tfresource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(serviceAccountResourceAddress, plancheck.ResourceActionUpdate),
				}},
				Check: tfresource.ComposeAggregateTestCheckFunc(
					tfresource.TestCheckResourceAttr(serviceAccountResourceAddress, "display_name", "Initial"),
					tfresource.TestCheckResourceAttr(serviceAccountResourceAddress, "active", "false"),
				),
			},
		},
	})
}

func TestServiceAccountResourceUpdateNotFoundRetainsState(t *testing.T) {
	service, server := startServiceAccountTestServer(t)
	initial := serviceAccountTestConfig(server.URL, "Initial")
	updated := serviceAccountTestConfig(server.URL, "Updated")

	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
		CheckDestroy:             service.checkEmpty,
		Steps: []tfresource.TestStep{
			{Config: initial},
			{
				Config:      updated,
				PreConfig:   service.returnNotFoundOnNextUpdate,
				ExpectError: regexp.MustCompile("[Nn]ot [Ff]ound|not found"),
			},
			{
				Config: updated,
				Check:  tfresource.TestCheckResourceAttr(serviceAccountResourceAddress, "display_name", "Updated"),
			},
		},
	})
}

func TestServiceAccountResourceReportsRemoteDeactivationWithoutUpdate(t *testing.T) {
	service, server := startServiceAccountTestServer(t)
	config := serviceAccountTestConfig(server.URL, "Remote state")

	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
		CheckDestroy:             service.checkEmpty,
		Steps: []tfresource.TestStep{
			{
				Config: config,
				Check:  tfresource.TestCheckResourceAttr(serviceAccountResourceAddress, "active", "true"),
			},
			{
				Config:    config,
				PreConfig: service.deactivateAll,
				ConfigPlanChecks: tfresource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(serviceAccountResourceAddress, plancheck.ResourceActionNoop),
				}},
				Check: tfresource.TestCheckResourceAttr(serviceAccountResourceAddress, "active", "false"),
			},
		},
	})
}

func TestServiceAccountResourceRecoversEmptyUpdateResponse(t *testing.T) {
	service, server := startServiceAccountTestServer(t)
	initial := serviceAccountTestConfig(server.URL, "Initial")
	updated := serviceAccountTestConfig(server.URL, "Updated")

	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
		CheckDestroy:             service.checkEmpty,
		Steps: []tfresource.TestStep{
			{Config: initial},
			{
				Config:    updated,
				PreConfig: service.returnEmptyUpdateResponse,
				Check:     tfresource.TestCheckResourceAttr(serviceAccountResourceAddress, "display_name", "Updated"),
			},
		},
	})
}

func TestServiceAccountResourcePreservesExplicitEmptyDisplayName(t *testing.T) {
	service, server := startServiceAccountTestServer(t)
	config := serviceAccountTestConfigWithExplicitDisplayName(server.URL, "")

	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
		CheckDestroy:             service.checkEmpty,
		Steps: []tfresource.TestStep{{
			Config: config,
			Check:  tfresource.TestCheckResourceAttr(serviceAccountResourceAddress, "display_name", ""),
		}},
	})
}

func TestServiceAccountResourceAcceptsUnicodeByCodePointLength(t *testing.T) {
	service, server := startServiceAccountTestServer(t)
	displayName := strings.Repeat("界", 63)
	config := serviceAccountTestConfig(server.URL, displayName)

	tfresource.UnitTest(t, tfresource.TestCase{
		ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
		CheckDestroy:             service.checkEmpty,
		Steps: []tfresource.TestStep{{
			Config: config,
			Check:  tfresource.TestCheckResourceAttr(serviceAccountResourceAddress, "display_name", displayName),
		}},
	})
}

func TestServiceAccountResourceRejectsInvalidInputs(t *testing.T) {
	tests := map[string]struct {
		id             string
		organizationID string
		displayName    string
		errorPattern   string
	}{
		"uppercase resource ID": {
			id: "CI-agent", organizationID: "a1b2c3", displayName: "CI agent",
			errorPattern: "must start with a lowercase letter",
		},
		"short organization ID": {
			id: "ci-agent", organizationID: "abc12", displayName: "CI agent",
			errorPattern: "must contain exactly six",
		},
		"display name over 63 code points": {
			id: "ci-agent", organizationID: "a1b2c3", displayName: strings.Repeat("界", 64),
			errorPattern: "at most 63",
		},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			service, server := startServiceAccountTestServer(t)
			tfresource.UnitTest(t, tfresource.TestCase{
				ProtoV6ProviderFactories: provider.TestProtoV6ProviderFactories,
				CheckDestroy:             service.checkEmpty,
				Steps: []tfresource.TestStep{{
					Config:      serviceAccountTestConfigWithIdentity(server.URL, test.id, test.organizationID, test.displayName),
					ExpectError: regexp.MustCompile(test.errorPattern),
				}},
			})
		})
	}
}
