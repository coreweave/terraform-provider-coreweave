package iam

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync"

	directoryv1alpha "buf.build/gen/go/coreweave/directory/protocolbuffers/go/coreweave/directory/v1alpha"
	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connectproto"
	"github.com/coreweave/terraform-provider-coreweave/coreweave"
	"github.com/hashicorp/terraform-plugin-framework-validators/helpers/validatordiag"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/protobuf/proto"
)

// idpConfigNotBlankValidator rejects values that the attribute normalizers reduce to
// an empty string, including those made only of Unicode whitespace.
type idpConfigNotBlankValidator struct{}

func (idpConfigNotBlankValidator) Description(context.Context) string {
	return "must not be empty or contain only whitespace"
}

func (v idpConfigNotBlankValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (v idpConfigNotBlankValidator) ValidateString(ctx context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	if strings.TrimSpace(req.ConfigValue.ValueString()) == "" {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid Attribute Value", fmt.Sprintf("Attribute %s %s.", req.Path, v.Description(ctx)))
	}
}

// idpConfigHTTPURLValidator rejects values the Directory API refuses as URLs,
// so a forced replacement fails while planning instead of after destroying
// the previous configuration has disabled single sign-on.
type idpConfigHTTPURLValidator struct{}

func (idpConfigHTTPURLValidator) Description(context.Context) string {
	return "must be an absolute HTTP or HTTPS URL with a host, such as `https://idp.example.com/metadata`"
}

func (v idpConfigHTTPURLValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (v idpConfigHTTPURLValidator) ValidateString(ctx context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	value := strings.TrimSpace(req.ConfigValue.ValueString())
	if value == "" {
		return
	}
	parsed, err := url.Parse(value)
	if err != nil || (!strings.EqualFold(parsed.Scheme, "http") && !strings.EqualFold(parsed.Scheme, "https")) || parsed.Hostname() == "" {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid Attribute Value", fmt.Sprintf("Attribute %s %s, got: %q.", req.Path, v.Description(ctx), value))
	}
}

var (
	_ resource.Resource                     = &IDPConfigResource{}
	_ resource.ResourceWithConfigure        = &IDPConfigResource{}
	_ resource.ResourceWithConfigValidators = &IDPConfigResource{}
	_ resource.ResourceWithImportState      = &IDPConfigResource{}
)

type IDPConfigResource struct {
	client         *coreweave.Client
	readBackPolicy createReadBackPolicy
}

type IDPConfigResourceModel struct {
	OrganizationID types.String                `tfsdk:"organization_id"`
	Name           types.String                `tfsdk:"name"`
	DisplayName    types.String                `tfsdk:"display_name"`
	Active         types.Bool                  `tfsdk:"active"`
	SAML           *IDPConfigSAMLResourceModel `tfsdk:"saml"`
	// SAMLServiceProvider is an object rather than a struct pointer because
	// plans for updates mark the whole object unknown.
	SAMLServiceProvider types.Object `tfsdk:"saml_service_provider"`
}

type IDPConfigSAMLResourceModel struct {
	IDPEntityID            samlURLValue         `tfsdk:"idp_entity_id"`
	SSOURL                 samlURLValue         `tfsdk:"sso_url"`
	MetadataURL            samlURLValue         `tfsdk:"metadata_url"`
	IDPSecurityCertificate samlCertificateValue `tfsdk:"idp_security_certificate"`
	WantAssertionSigned    types.Bool           `tfsdk:"want_assertion_signed"`
}

var samlServiceProviderAttributeTypes = map[string]attr.Type{
	"acs_url":      types.StringType,
	"sp_entity_id": types.StringType,
}

// samlServiceProvider is never null, so references to its attributes do not
// fail when the API reports no service provider settings.
func samlServiceProvider(acsURL, spEntityID types.String) types.Object {
	return types.ObjectValueMust(samlServiceProviderAttributeTypes, map[string]attr.Value{
		"acs_url":      acsURL,
		"sp_entity_id": spEntityID,
	})
}

func NewIDPConfigResource() resource.Resource {
	return newIDPConfigResource(defaultCreateReadBackPolicy())
}

func newIDPConfigResource(policy createReadBackPolicy) resource.Resource {
	return &IDPConfigResource{readBackPolicy: policy}
}

func (r *IDPConfigResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_iam_idp_config"
}

func (r *IDPConfigResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	immutable := []planmodifier.String{stringplanmodifier.RequiresReplace()}
	notBlank := idpConfigNotBlankValidator{}
	entityIDValidators := []validator.String{stringvalidator.UTF8LengthBetween(1, 1024), notBlank}
	urlValidators := []validator.String{stringvalidator.UTF8LengthBetween(1, 1024), notBlank, idpConfigHTTPURLValidator{}}
	manualProvisioningMFA := " Applying manual provisioning deletes all CoreWeave MFA registrations in the organization; see the warning in the resource description."

	resp.Schema = schema.Schema{
		MarkdownDescription: iamPrivateBetaBanner + "\n\nApplies and manages the identity provider (IdP) configuration for a CoreWeave organization, which enables SAML single sign-on with the settings in `saml`. Each organization has one IdP configuration. Destroying this resource deactivates single sign-on before removing it from Terraform state because the Directory API does not provide a delete operation. Destroying never rewrites the remote settings: if the active remote configuration no longer matches this resource, because a replacement or a change outside Terraform applied other settings since Terraform last read it, Terraform leaves single sign-on active, warns, and removes the resource from state. If the remote configuration still matches but Terraform cannot deactivate it without rewriting its settings, because it stores manual provisioning settings alongside a metadata URL, or the API rejects the deactivation, for example because the IdP security certificate has expired, destroying fails and keeps the resource in state. For the same reason, an update that keeps `saml.metadata_url` fails without changing a configuration that stores manual provisioning settings alongside its metadata URL." +
			"\n\nCreating this resource fails if the organization already has an active IdP configuration, so Terraform never silently replaces live single sign-on settings. Import the existing configuration instead, or deactivate it first. An inactive configuration, such as one left behind by destroying this resource, is overwritten. Right after a configuration is deactivated, the API can briefly still report it as active, so creating this resource in the next Terraform run can fail until it catches up. When Terraform replaces this resource, it waits up to 30 seconds for the deactivation it just made to become visible, and if the configuration is still active then, for example because it was reactivated outside Terraform, creating the replacement fails without changing it. Creating this resource also fails if Terraform activated the organization's configuration earlier in the same run for another resource instance, even before the API reports it as active." +
			"\n\n~> **Warning:** Applying manual provisioning settings (`saml.idp_entity_id`, `saml.sso_url`, and `saml.idp_security_certificate`) deletes all existing CoreWeave MFA registrations in the organization. This happens on every apply that sends manual settings: creating or updating the resource, even with `active = false`, and destroying an active resource that uses manual provisioning, because destroying deactivates the configuration by sending its current settings. Provisioning with `saml.metadata_url` leaves MFA registrations untouched." +
			"\n\nDo not use `create_before_destroy` with this resource, because each organization has a single IdP configuration. If the existing configuration is active, the replacement can fail to create. If it is inactive, the replacement is applied and destroying the previous object leaves it active with a warning." +
			"\n\n`saml.idp_security_certificate` ignores PEM formatting, such as line endings, line wrapping, indentation, and blank lines, and the other `saml` string attributes ignore only surrounding whitespace, when comparing configured values with values returned by the API, so the API reformatting a value does not cause a difference. Terraform still compares the configuration with the values in state exactly, so changing only the formatting of a configured value, or importing a configuration formatted differently from yours, plans an update that sends equivalent settings.",
		Attributes: map[string]schema.Attribute{
			"organization_id": schema.StringAttribute{
				Required:            true,
				PlanModifiers:       immutable,
				Validators:          []validator.String{stringvalidator.RegexMatches(organizationIDPattern, "must contain exactly six lowercase letters or digits")},
				MarkdownDescription: "The six-character ID of the CoreWeave organization whose IdP configuration is managed.",
			},
			"name": schema.StringAttribute{
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
				MarkdownDescription: "The canonical resource name in the form `organizations/{organization}/idpConfigs/saml`.",
			},
			"display_name": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "The server-provided display name for the IdP configuration.",
			},
			"active": schema.BoolAttribute{
				Required:            true,
				MarkdownDescription: "Whether single sign-on with this IdP configuration is enabled for the organization.",
			},
			"saml": schema.SingleNestedAttribute{
				Required:            true,
				MarkdownDescription: "The SAML identity provider settings. Configure either `metadata_url`, or `idp_entity_id`, `sso_url`, and `idp_security_certificate` together. The values to configure in the identity provider are in `saml_service_provider`.",
				Attributes: map[string]schema.Attribute{
					"idp_entity_id": schema.StringAttribute{
						Optional:            true,
						CustomType:          samlURLType{},
						Validators:          entityIDValidators,
						MarkdownDescription: "The identity provider entity ID for manual provisioning, such as a URL or URN. Configure this together with `sso_url` and `idp_security_certificate`, or configure `metadata_url` instead." + manualProvisioningMFA,
					},
					"sso_url": schema.StringAttribute{
						Optional:            true,
						CustomType:          samlURLType{},
						Validators:          urlValidators,
						MarkdownDescription: "The identity provider SSO URL for manual provisioning, as an absolute HTTP or HTTPS URL." + manualProvisioningMFA,
					},
					"metadata_url": schema.StringAttribute{
						Optional:            true,
						CustomType:          samlURLType{},
						Validators:          urlValidators,
						MarkdownDescription: "The identity provider metadata URL, as an absolute HTTP or HTTPS URL. This is mutually exclusive with manual provisioning fields. Provisioning with a metadata URL leaves CoreWeave MFA registrations untouched.",
					},
					"idp_security_certificate": schema.StringAttribute{
						Optional:            true,
						CustomType:          samlCertificateType{},
						Validators:          []validator.String{notBlank},
						MarkdownDescription: "The public identity provider certificate for manual provisioning." + manualProvisioningMFA,
					},
					"want_assertion_signed": schema.BoolAttribute{
						Optional:            true,
						Computed:            true,
						Default:             booldefault.StaticBool(false),
						MarkdownDescription: "Whether SAML assertions must be signed. Defaults to `false`.",
					},
				},
			},
			// An object rather than a nested attribute, because Terraform 1.5
			// and 1.6 crash generating configuration for a computed-only
			// nested attribute.
			"saml_service_provider": schema.ObjectAttribute{
				Computed:            true,
				AttributeTypes:      samlServiceProviderAttributeTypes,
				MarkdownDescription: "The CoreWeave service provider settings to configure in the SAML application of your identity provider: `acs_url` is the assertion consumer service (ACS) URL, also called the single sign-on or reply URL, to which the identity provider sends SAML responses, and `sp_entity_id` is the service provider entity ID, also called the audience URI. The service generates these values, and Terraform reads them from the service after every apply and refresh, so they are unknown in plans that update this resource. An attribute is null while the service reports no value for it, for example when the configuration has no SAML settings.",
			},
		},
	}
}

func (r *IDPConfigResource) ConfigValidators(_ context.Context) []resource.ConfigValidator {
	return []resource.ConfigValidator{samlProvisioningValidator{}}
}

// samlProvisioningValidator rejects saml settings that no values of their
// unknown attributes can turn into metadata_url alone or into the three manual
// provisioning attributes together.
type samlProvisioningValidator struct{}

var samlManualAttributes = []string{"idp_entity_id", "sso_url", "idp_security_certificate"}

func (v samlProvisioningValidator) Description(ctx context.Context) string {
	return v.MarkdownDescription(ctx)
}

func (samlProvisioningValidator) MarkdownDescription(context.Context) string {
	return "Configure either saml.metadata_url, or saml.idp_entity_id, saml.sso_url, and saml.idp_security_certificate together."
}

func (v samlProvisioningValidator) ValidateResource(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var saml types.Object
	diagnostics := req.Config.GetAttribute(ctx, path.Root("saml"), &saml)
	resp.Diagnostics.Append(diagnostics...)
	if diagnostics.HasError() || saml.IsNull() || saml.IsUnknown() {
		return
	}
	attributes := saml.Attributes()
	metadataPath := path.Root("saml").AtName("metadata_url")
	metadata := attributes["metadata_url"]
	metadataNull := metadata != nil && metadata.IsNull()
	metadataKnown := metadata != nil && !metadata.IsNull() && !metadata.IsUnknown()
	var manual, configured, missing path.Paths
	for _, name := range samlManualAttributes {
		attributePath := path.Root("saml").AtName(name)
		manual.Append(attributePath)
		switch value := attributes[name]; {
		case value == nil || value.IsUnknown():
		case value.IsNull():
			missing.Append(attributePath)
		default:
			configured.Append(attributePath)
		}
	}
	metadataPossible := !metadataNull && len(configured) == 0
	manualPossible := !metadataKnown && len(missing) == 0
	if metadataPossible || manualPossible {
		return
	}
	modes := v.Description(ctx)
	switch {
	case metadataKnown:
		resp.Diagnostics.Append(validatordiag.InvalidAttributeCombinationDiagnostic(metadataPath,
			fmt.Sprintf("These attributes cannot be configured together: %s. %s", append(path.Paths{metadataPath}, configured...), modes)))
	case len(configured) > 0:
		resp.Diagnostics.Append(validatordiag.InvalidAttributeCombinationDiagnostic(missing[0],
			fmt.Sprintf("These attributes must be configured together: %s, but %s are not configured. %s", manual, missing, modes)))
	default:
		resp.Diagnostics.Append(validatordiag.InvalidAttributeCombinationDiagnostic(metadataPath,
			fmt.Sprintf("These attributes are not configured: %s. %s", append(path.Paths{metadataPath}, missing...), modes)))
	}
}

func (r *IDPConfigResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	client, ok := req.ProviderData.(*coreweave.Client)
	if !ok {
		resp.Diagnostics.AddError("Unexpected Resource Configure Type", fmt.Sprintf("Expected *coreweave.Client, got %T.", req.ProviderData))
		return
	}
	r.client = client
}

func optionalString(value string) types.String {
	if value == "" {
		return types.StringNull()
	}
	return types.StringValue(value)
}

func checkIDPConfigName(config *directoryv1alpha.IdpConfig, name string) error {
	if config == nil {
		return fmt.Errorf("IdP configuration is missing")
	}
	if config.GetName() != name {
		return fmt.Errorf("IdP configuration name %q does not match requested name %q", config.GetName(), name)
	}
	return nil
}

// setFromProto records the remote configuration as-is. Missing or incomplete
// provisioning settings become null so the next plan reapplies them. It
// replaces SAML rather than updating it in place, because copies of the model
// share that pointer.
func (m *IDPConfigResourceModel) setFromProto(config *directoryv1alpha.IdpConfig, name string) error {
	if err := checkIDPConfigName(config, name); err != nil {
		return err
	}
	details := config.GetWorkforceSaml()
	m.Name = types.StringValue(name)
	m.DisplayName = types.StringValue(config.GetDisplayName())
	m.Active = types.BoolValue(config.GetActive())
	m.SAMLServiceProvider = samlServiceProvider(optionalString(details.GetAcsUrl()), optionalString(details.GetSpEntityId()))
	saml := &IDPConfigSAMLResourceModel{
		WantAssertionSigned: types.BoolValue(details.GetWantAssertionSigned()),
	}
	if details.GetMetadataUrl() != "" {
		saml.MetadataURL = normalizedString[urlNormalizer](details.GetMetadataUrl())
		saml.IDPEntityID = normalizedStringNull[urlNormalizer]()
		saml.SSOURL = normalizedStringNull[urlNormalizer]()
		saml.IDPSecurityCertificate = normalizedStringNull[certificateNormalizer]()
	} else {
		saml.MetadataURL = normalizedStringNull[urlNormalizer]()
		saml.IDPEntityID = optionalNormalizedString[urlNormalizer](details.GetIdpEntityId())
		saml.SSOURL = optionalNormalizedString[urlNormalizer](details.GetSsoUrl())
		saml.IDPSecurityCertificate = optionalNormalizedString[certificateNormalizer](details.GetIdpSecurityCertificate())
	}
	m.SAML = saml
	return nil
}

func checkSetting[N stringNormalizer](label, got, want string) error {
	var normalizer N
	if got == "" {
		return fmt.Errorf("SAML %s is missing", label)
	}
	if normalizer.normalize(got) != normalizer.normalize(want) {
		return fmt.Errorf("SAML %s does not match the requested value", label)
	}
	return nil
}

// checkApplied reports the first difference between config and every setting
// in requested, using the same equality as the attribute types so that a
// matching config is consistent with the plan.
func checkApplied(config, requested *directoryv1alpha.IdpConfig) error {
	if err := checkIDPConfigName(config, requested.GetName()); err != nil {
		return err
	}
	if config.GetActive() != requested.GetActive() {
		return fmt.Errorf("IdP configuration active is %t, expected %t", config.GetActive(), requested.GetActive())
	}
	details := config.GetWorkforceSaml()
	if details == nil {
		return fmt.Errorf("SAML settings are missing")
	}
	want := requested.GetWorkforceSaml()
	if want.GetMetadataUrl() != "" {
		if err := checkSetting[urlNormalizer]("metadata URL", details.GetMetadataUrl(), want.GetMetadataUrl()); err != nil {
			return err
		}
	} else {
		if details.GetMetadataUrl() != "" {
			return fmt.Errorf("SAML settings use a metadata URL instead of manual provisioning")
		}
		if err := checkSetting[urlNormalizer]("IdP entity ID", details.GetIdpEntityId(), want.GetIdpEntityId()); err != nil {
			return err
		}
		if err := checkSetting[urlNormalizer]("SSO URL", details.GetSsoUrl(), want.GetSsoUrl()); err != nil {
			return err
		}
		if err := checkSetting[certificateNormalizer]("IdP security certificate", details.GetIdpSecurityCertificate(), want.GetIdpSecurityCertificate()); err != nil {
			return err
		}
	}
	if details.GetWantAssertionSigned() != want.GetWantAssertionSigned() {
		return fmt.Errorf("saml.want_assertion_signed is %t, expected %t", details.GetWantAssertionSigned(), want.GetWantAssertionSigned())
	}
	return nil
}

func (m *IDPConfigResourceModel) setFromApplied(config, requested *directoryv1alpha.IdpConfig) error {
	if err := checkApplied(config, requested); err != nil {
		return err
	}
	return m.setFromProto(config, requested.GetName())
}

// samlSettings returns the SAML settings, all null when state has none.
func (m *IDPConfigResourceModel) samlSettings() IDPConfigSAMLResourceModel {
	if m.SAML == nil {
		return IDPConfigSAMLResourceModel{}
	}
	return *m.SAML
}

func (m *IDPConfigResourceModel) hasProvisioningSettings() bool {
	saml := m.samlSettings()
	if !saml.MetadataURL.IsNull() {
		return true
	}
	return !saml.IDPEntityID.IsNull() && !saml.SSOURL.IsNull() && !saml.IDPSecurityCertificate.IsNull()
}

func (m *IDPConfigResourceModel) applyRequest(name string, active, samlGroupSyncEnabled bool) *directoryv1alpha.ApplyIdpConfigRequest {
	saml := m.samlSettings()
	details := &directoryv1alpha.WorkforceSamlDetails{
		WantAssertionSigned:  saml.WantAssertionSigned.ValueBool(),
		SamlGroupSyncEnabled: samlGroupSyncEnabled,
	}
	if !saml.MetadataURL.IsNull() && !saml.MetadataURL.IsUnknown() {
		details.SetMetadataUrl(saml.MetadataURL.ValueString())
	} else {
		details.SetIdpEntityId(saml.IDPEntityID.ValueString())
		details.SetSsoUrl(saml.SSOURL.ValueString())
		details.SetIdpSecurityCertificate(saml.IDPSecurityCertificate.ValueString())
	}
	config := &directoryv1alpha.IdpConfig{
		Name:          name,
		Active:        active,
		WorkforceSaml: details,
	}
	return &directoryv1alpha.ApplyIdpConfigRequest{IdpConfig: config}
}

func (r *IDPConfigResource) get(ctx context.Context, name string) (*directoryv1alpha.IdpConfig, error) {
	config, err := r.client.Directory.GetIdpConfig(ctx, &directoryv1alpha.GetIdpConfigRequest{Name: name})
	if err == nil && config.GetName() == name {
		r.writes().observe(name)
	}
	return config, err
}

// getManaged reads a configuration known to exist, such as one in state.
// While the read reports it absent, it retries within the read-back policy,
// because GetIdpConfig reads from a replica that can trail the first write of
// a configuration. It returns NotFound only when the last read reported the
// configuration absent, never when that read failed otherwise or ctx ended
// first.
func (r *IDPConfigResource) getManaged(ctx context.Context, name string) (*directoryv1alpha.IdpConfig, error) {
	r.writes().observe(name)
	absent := false
	config, err := readBackCreated(ctx, r.readBackPolicy, "IdP configuration", func(readCtx context.Context) (*directoryv1alpha.IdpConfig, error) {
		config, err := r.get(readCtx, name)
		if err == nil || readCtx.Err() == nil {
			absent = coreweave.IsNotFoundError(err)
		}
		return config, err
	})
	if err != nil && absent && ctx.Err() == nil && !coreweave.IsNotFoundError(err) {
		// The policy ran out during a read that followed reads reporting the
		// configuration absent, so one read without that bound decides.
		config, err = r.get(ctx, name)
	}
	if err != nil && ctx.Err() != nil {
		return nil, fmt.Errorf("reading IdP configuration %q: %w", name, ctx.Err())
	}
	return config, err
}

// apply returns an error describing an invalid result only after
// ApplyIdpConfig itself succeeded; callers can tell the two cases apart with
// the applied flag. With such an error it also returns the configuration read
// back for name, if the read succeeded, so callers can record what the API
// reported instead of what was requested. An apply response that did not
// reflect the request is never returned, because it may be stale or omit
// fields that proto3 then reports as zero values.
func (r *IDPConfigResource) apply(ctx context.Context, data *IDPConfigResourceModel, name string, samlGroupSyncEnabled bool, kind idpConfigWriteKind) (applied bool, observed *directoryv1alpha.IdpConfig, err error) {
	request := data.applyRequest(name, data.Active.ValueBool(), samlGroupSyncEnabled)
	writes := r.writes()
	config, err := r.client.Directory.ApplyIdpConfig(ctx, request)
	if err != nil {
		return false, nil, err
	}
	writes.forget(name)
	responseErr := data.setFromApplied(config, request.GetIdpConfig())
	if responseErr == nil {
		writes.record(request.GetIdpConfig(), kind)
		return true, nil, nil
	}
	readBack, readErr := readBackCreated(ctx, r.readBackPolicy, "IdP configuration", func(readCtx context.Context) (*directoryv1alpha.IdpConfig, error) {
		return r.get(readCtx, name)
	})
	if readErr != nil {
		writes.record(request.GetIdpConfig(), idpConfigUnconfirmed)
		return true, nil, fmt.Errorf("returned an invalid response (%s), and reading it back failed: %w", responseErr.Error(), readErr)
	}
	if readBackErr := data.setFromApplied(readBack, request.GetIdpConfig()); readBackErr != nil {
		writes.record(request.GetIdpConfig(), idpConfigUnconfirmed)
		if checkIDPConfigName(readBack, name) == nil {
			observed = readBack
		}
		return true, observed, fmt.Errorf("neither the apply response nor a subsequent read reflected the requested configuration (%s; read: %w)", responseErr.Error(), readBackErr)
	}
	writes.record(request.GetIdpConfig(), kind)
	return true, nil, nil
}

// idpConfigWrites records, for each configuration name, the last
// configuration that this provider instance applied and the Directory API
// accepted, and whether the API confirmed it. GetIdpConfig reads from a
// replica that can trail a write.
type idpConfigWrites struct {
	mu   sync.Mutex
	last map[string]idpConfigWrite
	// existing holds the names of configurations that a read reported or
	// that ApplyIdpConfig accepted. The API cannot delete a configuration, so
	// a later read that reports one absent trails those.
	existing map[string]bool
}

// idpConfigWriteKind names the operation that applied a recorded write.
type idpConfigWriteKind int

const (
	idpConfigCreated idpConfigWriteKind = iota
	idpConfigUpdated
	idpConfigDeactivated
	// idpConfigUnconfirmed is a create or update that ApplyIdpConfig accepted
	// but neither its response nor a read confirmed.
	idpConfigUnconfirmed
)

type idpConfigWrite struct {
	config *directoryv1alpha.IdpConfig
	kind   idpConfigWriteKind
}

type idpConfigWritesKey struct{}

func (r *IDPConfigResource) writes() *idpConfigWrites {
	value := r.client.InstanceState(idpConfigWritesKey{}, func() any {
		return &idpConfigWrites{last: map[string]idpConfigWrite{}, existing: map[string]bool{}}
	})
	writes, _ := value.(*idpConfigWrites)
	return writes
}

// forget runs once the API accepts an apply, whose outcome is unknown until
// confirmed.
func (w *idpConfigWrites) forget(name string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	delete(w.last, name)
}

func (w *idpConfigWrites) record(config *directoryv1alpha.IdpConfig, kind idpConfigWriteKind) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.last[config.GetName()] = idpConfigWrite{config: proto.Clone(config).(*directoryv1alpha.IdpConfig), kind: kind}
	w.existing[config.GetName()] = true
}

func (w *idpConfigWrites) observe(name string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.existing[name] = true
}

// exists reports whether this provider instance has seen name exist.
func (w *idpConfigWrites) exists(name string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.existing[name]
}

func (w *idpConfigWrites) lookup(name string) (idpConfigWrite, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	write, ok := w.last[name]
	return write, ok
}

// sameExactSettings reports whether remote stores exactly the settings of
// applied, including the hidden group sync value, whether or not it is active.
func sameExactSettings(remote, applied *directoryv1alpha.IdpConfig) bool {
	got, want := remote.GetWorkforceSaml(), applied.GetWorkforceSaml()
	return remote.GetName() == applied.GetName() &&
		got.GetMetadataUrl() == want.GetMetadataUrl() &&
		got.GetIdpEntityId() == want.GetIdpEntityId() &&
		got.GetSsoUrl() == want.GetSsoUrl() &&
		got.GetIdpSecurityCertificate() == want.GetIdpSecurityCertificate() &&
		got.GetWantAssertionSigned() == want.GetWantAssertionSigned() &&
		got.GetSamlGroupSyncEnabled() == want.GetSamlGroupSyncEnabled()
}

// deactivationPending reports whether remote, read as active, could be a
// stale read of the configuration that Delete in this provider instance last
// deactivated for its name. A matching read is not proof of a stale read,
// because someone may have reactivated the same settings since.
func (w *idpConfigWrites) deactivationPending(remote *directoryv1alpha.IdpConfig) bool {
	write, ok := w.lookup(remote.GetName())
	return ok && write.kind == idpConfigDeactivated && sameExactSettings(remote, write.config)
}

// appliedActive reports whether the last write the Directory API accepted
// from this provider instance for name, confirmed or not, was a create or
// update that activated it.
func (w *idpConfigWrites) appliedActive(name string) bool {
	write, ok := w.lookup(name)
	return ok && write.kind != idpConfigDeactivated && write.config.GetActive()
}

var idpConfigLocks sync.Map

// lockIDPConfig serializes operations on an organization's singleton IdP
// configuration within this provider process, so two resources for the same
// organization cannot both pass the check for an active configuration.
func lockIDPConfig(name string) (unlock func()) {
	value, _ := idpConfigLocks.LoadOrStore(name, &sync.Mutex{})
	mu, _ := value.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

// ensureCreatable refuses to take over an active configuration so Create
// never silently replaces live single sign-on. An inactive configuration,
// including the one left by destroying this resource, may be overwritten. It
// returns the configuration to overwrite, if any.
func (r *IDPConfigResource) ensureCreatable(ctx context.Context, organizationID, name string, diagnostics *diag.Diagnostics) (*directoryv1alpha.IdpConfig, bool) {
	writes := r.writes()
	exists := writes.exists(name)
	existing, err := r.get(ctx, name)
	// The read can trail an earlier apply in this run, so whatever it
	// reports, the configuration that apply activated stays.
	if writes.appliedActive(name) {
		diagnostics.AddError(
			"IdP Configuration Already Exists",
			fmt.Sprintf("Terraform applied an active IdP configuration for organization %q earlier in this run, for another resource instance, and will not overwrite it, even though the Directory API may not report it as active yet. Each organization has a single IdP configuration, so manage it with one `coreweave_iam_idp_config` resource. Terraform did not apply any changes.", organizationID),
		)
		return nil, false
	}
	if coreweave.IsNotFoundError(err) && exists {
		// Replacing this resource reads or deactivates the configuration just
		// before this read.
		existing, err = r.getManaged(ctx, name)
		if coreweave.IsNotFoundError(err) {
			addIDPConfigAbsentError(name, diagnostics)
			return nil, false
		}
	}
	if err != nil && !coreweave.IsNotFoundError(err) {
		coreweave.HandleAPIError(ctx, err, diagnostics)
		return nil, false
	}
	if existing != nil {
		if err := checkIDPConfigName(existing, name); err != nil {
			diagnostics.AddError("Unexpected API Response", fmt.Sprintf("The Directory API returned an invalid IdP configuration while Terraform checked for an existing configuration: %s. Terraform did not apply any changes.", err))
			return nil, false
		}
	}
	if !existing.GetActive() {
		return existing, true
	}
	// Replacing this resource deactivates the configuration just before this
	// read, which can still report it as active.
	if writes.deactivationPending(existing) {
		return r.awaitDeactivation(ctx, organizationID, name, diagnostics)
	}
	addIDPConfigExistsError(organizationID, name, diagnostics)
	return nil, false
}

func addIDPConfigExistsError(organizationID, name string, diagnostics *diag.Diagnostics) {
	diagnostics.AddError(
		"IdP Configuration Already Exists",
		fmt.Sprintf("Organization %q already has an active IdP configuration, and Terraform will not overwrite live single sign-on settings it does not manage. To manage the existing configuration, import it with `terraform import <resource-address> %s` (or an `import` block with that ID) and then apply. To replace it, deactivate it first. The Directory API can briefly still report a configuration deactivated moments ago as active, for example right after destroying this resource in a separate Terraform run; if so, retry the apply. This error also occurs when this resource is replaced with `create_before_destroy`, which it does not support because each organization has a single IdP configuration.", organizationID, name),
	)
}

func addIDPConfigAbsentError(name string, diagnostics *diag.Diagnostics) {
	diagnostics.AddError(
		"Unable to Create IdP Configuration",
		fmt.Sprintf("The Directory API reported that IdP configuration %q does not exist, although Terraform read or applied it earlier in this run and the API cannot delete it, so the read most likely trails a recent change. Applying the configuration without its current settings could take over live single sign-on settings or erase settings Terraform does not manage, so Terraform did not apply any changes. Wait until the API reports the configuration, for example in the CoreWeave console, then import it with `terraform import <resource-address> %s` (or an `import` block with that ID) and apply. Retrying the apply before the API reports the configuration can overwrite its settings.", name, name),
	)
}

var errIDPConfigReactivated = errors.New("the IdP configuration is active with other settings")

// awaitDeactivation rereads name, which Delete in this provider instance
// deactivated but a read still reports as active with the same settings,
// until a read reports it inactive. It never proceeds on a read that reports
// it active or absent. It returns the configuration to overwrite.
func (r *IDPConfigResource) awaitDeactivation(ctx context.Context, organizationID, name string, diagnostics *diag.Diagnostics) (*directoryv1alpha.IdpConfig, bool) {
	writes := r.writes()
	// absent and active report what the last read that completed reported.
	var absent, active bool
	check := func(config *directoryv1alpha.IdpConfig, err error) (*directoryv1alpha.IdpConfig, error) {
		absent, active = coreweave.IsNotFoundError(err), false
		if err != nil {
			return nil, err
		}
		if err := checkIDPConfigName(config, name); err != nil {
			return nil, err
		}
		switch {
		case !config.GetActive():
			return config, nil
		case writes.deactivationPending(config):
			active = true
			// readBackCreated retries only NotFound.
			return nil, connect.NewError(connect.CodeNotFound, "the IdP configuration is still active")
		default:
			return nil, errIDPConfigReactivated
		}
	}
	interrupted := false
	config, err := readBackCreated(ctx, r.readBackPolicy, "IdP configuration deactivation", func(readCtx context.Context) (*directoryv1alpha.IdpConfig, error) {
		config, err := r.get(readCtx, name)
		interrupted = err != nil && readCtx.Err() != nil
		if interrupted {
			return nil, err
		}
		return check(config, err)
	})
	if err != nil && interrupted && ctx.Err() == nil {
		// The policy ran out during a read, so one read without that bound
		// decides.
		config, err = check(r.get(ctx, name))
	}
	var apiErr *connect.Error
	switch {
	case err == nil:
		return config, true
	case errors.Is(err, errIDPConfigReactivated):
		addIDPConfigExistsError(organizationID, name, diagnostics)
	case ctx.Err() != nil:
		coreweave.HandleAPIError(ctx, fmt.Errorf("waiting for the deactivation of IdP configuration %q: %w", name, ctx.Err()), diagnostics)
	case absent:
		addIDPConfigAbsentError(name, diagnostics)
	case active:
		diagnostics.AddError(
			"IdP Configuration Already Exists",
			fmt.Sprintf("Organization %q has an active IdP configuration. Terraform deactivated it earlier in this run, for example to replace this resource, and waited %s for the deactivation to become visible, but the Directory API still reports the configuration as active, so it may have been reactivated outside Terraform. Terraform did not change it. To manage the active configuration, import it with `terraform import <resource-address> %s` (or an `import` block with that ID) and then apply. To replace it, deactivate it and retry the apply.", organizationID, r.readBackPolicy.timeout, name),
		)
	case errors.As(err, &apiErr):
		coreweave.HandleAPIError(ctx, err, diagnostics)
	default:
		diagnostics.AddError("Unexpected API Response", fmt.Sprintf("The Directory API returned an invalid IdP configuration while Terraform waited for its deactivation to become visible: %s. Terraform did not apply any changes.", err))
	}
	return nil, false
}

func (r *IDPConfigResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var data IDPConfigResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}
	name := idpConfigName(data.OrganizationID.ValueString())
	defer lockIDPConfig(name)()
	existing, creatable := r.ensureCreatable(ctx, data.OrganizationID.ValueString(), name, &resp.Diagnostics)
	if !creatable {
		return
	}
	// Group sync is intentionally not exposed by this provider while the
	// capability remains feature-gated. ApplyIdpConfig replaces the entire
	// singleton, so preserve an existing hidden value instead of resetting it.
	samlGroupSyncEnabled := existing != nil && existing.GetWorkforceSaml().GetSamlGroupSyncEnabled()
	applied, observed, err := r.apply(ctx, &data, name, samlGroupSyncEnabled, idpConfigCreated)
	if err != nil && !applied {
		coreweave.HandleAPIError(ctx, err, &resp.Diagnostics)
		return
	}
	if err != nil {
		// The configuration has already been applied remotely, so state must
		// let Terraform deactivate it even without a refresh.
		var recovery string
		switch {
		case observed == nil || data.setFromProto(observed, name) != nil:
			data.Name = types.StringValue(name)
			data.DisplayName = types.StringNull()
			data.SAMLServiceProvider = samlServiceProvider(types.StringNull(), types.StringNull())
			if data.Active.ValueBool() {
				recovery = "Terraform preserved the configuration name and planned inputs in state and marked the resource tainted, so the next apply will deactivate single sign-on for the organization before applying it again. To keep the applied configuration active, verify it remotely, run `terraform untaint <resource-address>`, then run `terraform apply -refresh-only` before the next normal apply."
			} else {
				recovery = "Terraform preserved the configuration name and planned inputs in state and marked the resource tainted, so the next apply will replace it by applying this resource's configuration again. To update it in place instead, verify it remotely, run `terraform untaint <resource-address>`, then run `terraform apply -refresh-only` before the next normal apply."
			}
		case !data.Active.ValueBool():
			recovery = "Terraform saved the configuration the API reported in state and marked the resource tainted. That configuration is inactive, so the next apply will replace it by applying this resource's configuration again. To update it in place instead, run `terraform untaint <resource-address>`, and the next apply will update it to match this resource."
		case !data.hasProvisioningSettings():
			recovery = "Terraform saved the configuration the API reported in state and marked the resource tainted. That configuration is active without complete provisioning settings, which Terraform will not replace to deactivate it, so replacing the resource would fail. Run `terraform untaint <resource-address>` and then `terraform apply` to restore the configured settings, or deactivate the configuration outside Terraform."
		default:
			recovery = "Terraform saved the configuration the API reported in state and marked the resource tainted, so the next apply will deactivate single sign-on for the organization before applying it again. To keep the applied configuration active instead, run `terraform untaint <resource-address>`, and the next apply will update it to match this resource."
		}
		resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
		resp.Diagnostics.AddError(
			"Unable to Recover IdP Configuration After Creation",
			fmt.Sprintf("The Directory API accepted the IdP configuration for %q but %s. %s", name, err, recovery),
		)
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (r *IDPConfigResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var data IDPConfigResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}
	name := data.Name.ValueString()
	// Only state from ImportState lacks active, and for an import Terraform
	// itself reports that the configuration does not exist.
	imported := data.Active.IsNull()
	var config *directoryv1alpha.IdpConfig
	var err error
	if imported {
		config, err = r.get(ctx, name)
	} else {
		config, err = r.getManaged(ctx, name)
	}
	if err != nil {
		if coreweave.IsNotFoundError(err) {
			resp.State.RemoveResource(ctx)
			if !imported {
				resp.Diagnostics.AddWarning(
					"IdP Configuration Not Found",
					fmt.Sprintf("The Directory API reported no IdP configuration %q for organization %q, so Terraform removed it from state. The API has no way to delete an IdP configuration, so the read may trail a recent change, and the configuration may still exist and be active. If it does, import it again with `terraform import <resource-address> %s` (or an `import` block with that ID).", name, data.OrganizationID.ValueString(), name),
				)
			}
			return
		}
		coreweave.HandleAPIError(ctx, err, &resp.Diagnostics)
		return
	}
	wasActive := data.Active.ValueBool()
	if err := data.setFromProto(config, name); err != nil {
		resp.Diagnostics.AddError("Unexpected API Response", err.Error())
		return
	}
	if wasActive && !config.GetActive() {
		resp.Diagnostics.AddWarning(
			"IdP Configuration Reported Inactive",
			fmt.Sprintf("The Directory API reported IdP configuration %q for organization %q as inactive, although Terraform state had it active, so Terraform recorded it as inactive. If it was deactivated outside Terraform, no action is needed. The read may also trail a recent change, and the configuration may still be active. Destroying this resource does not deactivate a configuration recorded as inactive, so if single sign-on should be disabled, check it, for example in the CoreWeave console.", name, data.OrganizationID.ValueString()),
		)
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (r *IDPConfigResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var data IDPConfigResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}
	name := idpConfigName(data.OrganizationID.ValueString())
	defer lockIDPConfig(name)()
	r.writes().observe(name)
	remote, err := r.get(ctx, name)
	if coreweave.IsNotFoundError(err) {
		// The Directory API cannot delete a configuration, so a configuration
		// in state that a read reports absent is a read trailing a write.
		resp.State.Raw = req.State.Raw
		resp.Diagnostics.AddError("Unable to Update IdP Configuration", fmt.Sprintf("The Directory API reported that IdP configuration %q does not exist, although Terraform state has it and the API cannot delete it, so the read most likely trails a recent change. Applying the update without the current settings could erase settings Terraform does not manage, so Terraform did not apply any changes and kept the prior state. Retry the apply.", name))
		return
	}
	if err != nil {
		coreweave.HandleAPIError(ctx, err, &resp.Diagnostics)
		return
	}
	if err := checkIDPConfigName(remote, name); err != nil {
		resp.Diagnostics.AddError("Unexpected API Response", fmt.Sprintf("The Directory API returned an invalid IdP configuration before update: %s. Terraform did not apply any changes.", err))
		return
	}
	if storesManualSettingsBesideMetadataURL(remote) && !data.samlSettings().MetadataURL.IsNull() {
		resp.State.Raw = req.State.Raw
		resp.Diagnostics.AddError("Unable to Update IdP Configuration", fmt.Sprintf("IdP configuration %q stores manual provisioning settings, such as an IdP entity ID, alongside its metadata URL. The Directory API accepts only one of the two in a request, so applying this update with `saml.metadata_url` would erase the manual settings, and single sign-on uses a stored IdP entity ID to choose the identity provider described by the metadata. Terraform did not apply any changes. To continue, do one of the following, then retry the apply: remove the manual settings outside Terraform, for example in the CoreWeave console; or configure `saml.idp_entity_id`, `saml.sso_url`, and `saml.idp_security_certificate` instead of `saml.metadata_url` to replace the metadata URL with manual provisioning.", name))
		return
	}
	applied, observed, err := r.apply(ctx, &data, name, remote.GetWorkforceSaml().GetSamlGroupSyncEnabled(), idpConfigUpdated)
	if err != nil && !applied {
		coreweave.HandleAPIError(ctx, err, &resp.Diagnostics)
		return
	}
	if err != nil {
		if observed != nil && data.setFromProto(observed, name) == nil {
			resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
			resp.Diagnostics.AddError("Unexpected API Response", fmt.Sprintf("The Directory API accepted the IdP configuration update for %q but %s. Terraform saved the configuration the API reported in state, and the next plan will compare the configuration with it.", name, err))
			return
		}
		resp.State.Raw = req.State.Raw
		resp.Diagnostics.AddError("Unexpected API Response", fmt.Sprintf("The Directory API accepted the IdP configuration update for %q but %s. Terraform kept the prior state, and the next plan will compare the configuration with the remote settings.", name, err))
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (r *IDPConfigResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var data IDPConfigResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}
	name := data.Name.ValueString()
	defer lockIDPConfig(name)()
	remote, err := r.getManaged(ctx, name)
	if err != nil {
		if coreweave.IsNotFoundError(err) {
			resp.Diagnostics.AddWarning(
				"IdP Configuration Not Found",
				fmt.Sprintf("The Directory API reported no IdP configuration %q for organization %q, so Terraform removed it from state without deactivating it. The API has no way to delete an IdP configuration, so the read may trail a recent change, and the configuration may still exist and be active. If it does and single sign-on should be disabled, deactivate it outside Terraform, for example in the CoreWeave console, or import it with `terraform import <resource-address> %s` and destroy it again.", name, data.OrganizationID.ValueString(), name),
			)
			return
		}
		coreweave.HandleAPIError(ctx, err, &resp.Diagnostics)
		return
	}
	if err := checkIDPConfigName(remote, name); err != nil {
		resp.Diagnostics.AddError("Unexpected API Response", fmt.Sprintf("The Directory API returned an invalid IdP configuration before deactivation: %s. Terraform retained the resource in state so the operation can be retried.", err))
		return
	}
	if !remote.GetActive() {
		if data.Active.ValueBool() {
			resp.Diagnostics.AddWarning(
				"IdP Configuration Not Active",
				fmt.Sprintf("The Directory API reported IdP configuration %q for organization %q as inactive, although Terraform state has it active, so Terraform removed it from state without deactivating it. If it was deactivated outside Terraform, no action is needed. The read may also trail a recent change, and the configuration may still be active. If it is and single sign-on should be disabled, deactivate it outside Terraform, for example in the CoreWeave console, or import it with `terraform import <resource-address> %s` and destroy it again.", name, data.OrganizationID.ValueString(), name),
			)
		}
		return
	}
	// The read can trail an apply earlier in this run, so whatever settings it
	// reports, the configuration that apply activated stays.
	if r.writes().appliedActive(name) {
		resp.Diagnostics.AddWarning(
			"IdP Configuration Left Active",
			fmt.Sprintf("Terraform removed %q from state without deactivating it because Terraform applied an active IdP configuration for the organization earlier in this run, for another resource instance, for example the replacement created with `create_before_destroy`, which deactivating it would disable. Deactivate it outside Terraform if single sign-on should be disabled.", name),
		)
		return
	}

	// ApplyIdpConfig replaces the whole configuration, so deactivate with the
	// remote settings to never rewrite them.
	deactivation := data
	if err := deactivation.setFromProto(remote, name); err != nil {
		resp.Diagnostics.AddError("Unexpected API Response", err.Error())
		return
	}
	if err := data.differenceFrom(&deactivation); err != nil {
		resp.Diagnostics.AddWarning(
			"IdP Configuration Left Active",
			fmt.Sprintf("Terraform removed %q from state without deactivating it because the active remote configuration no longer matches this resource: %s. Another configuration was applied since Terraform last read it, for example by a replacement created with `create_before_destroy` or by a change outside Terraform. Deactivate it outside Terraform if single sign-on should be disabled.", name, err),
		)
		return
	}
	if refusal := deactivationRefusal(remote, &deactivation); refusal != "" {
		resp.Diagnostics.AddError("Unable to Deactivate IdP Configuration", refusal)
		return
	}
	r.deactivate(ctx, deactivation.applyRequest(name, false, remote.GetWorkforceSaml().GetSamlGroupSyncEnabled()), &resp.Diagnostics)
}

// differenceFrom reports the first difference between the state m and
// remote, the remote configuration as setFromProto records it, using the
// same equality as the attribute types. Settings that state does not hold,
// such as incomplete provisioning settings, match when remote lacks them too.
func (m *IDPConfigResourceModel) differenceFrom(remote *IDPConfigResourceModel) error {
	if m.Active.ValueBool() != remote.Active.ValueBool() {
		return fmt.Errorf("IdP configuration active is %t, expected %t", remote.Active.ValueBool(), m.Active.ValueBool())
	}
	state, current := m.samlSettings(), remote.samlSettings()
	switch {
	case !sameSettingValue(current.MetadataURL, state.MetadataURL):
		return fmt.Errorf("saml.metadata_url does not match")
	case !sameSettingValue(current.IDPEntityID, state.IDPEntityID):
		return fmt.Errorf("saml.idp_entity_id does not match")
	case !sameSettingValue(current.SSOURL, state.SSOURL):
		return fmt.Errorf("saml.sso_url does not match")
	case !sameSettingValue(current.IDPSecurityCertificate, state.IDPSecurityCertificate):
		return fmt.Errorf("saml.idp_security_certificate does not match")
	case current.WantAssertionSigned.ValueBool() != state.WantAssertionSigned.ValueBool():
		return fmt.Errorf("saml.want_assertion_signed is %t, expected %t", current.WantAssertionSigned.ValueBool(), state.WantAssertionSigned.ValueBool())
	}
	return nil
}

func sameSettingValue[N stringNormalizer](got, want normalizedStringValue[N]) bool {
	if got.IsNull() || want.IsNull() {
		return got.IsNull() == want.IsNull()
	}
	var normalizer N
	return normalizer.normalize(got.ValueString()) == normalizer.normalize(want.ValueString())
}

// storesManualSettingsBesideMetadataURL reports whether remote stores manual
// provisioning fields alongside a metadata URL, as the CoreWeave console can.
// Its login uses the stored IdP entity ID to choose the identity provider in
// the metadata, and ApplyIdpConfig rejects a request with both, so applying
// remote's settings through the API would erase the manual fields.
func storesManualSettingsBesideMetadataURL(remote *directoryv1alpha.IdpConfig) bool {
	details := remote.GetWorkforceSaml()
	return details.GetMetadataUrl() != "" &&
		(details.GetIdpEntityId() != "" || details.GetSsoUrl() != "" || details.GetIdpSecurityCertificate() != "")
}

// deactivationRefusal explains why Delete cannot deactivate remote, whose
// settings deactivation holds, without rewriting its settings, or returns "".
func deactivationRefusal(remote *directoryv1alpha.IdpConfig, deactivation *IDPConfigResourceModel) string {
	name := remote.GetName()
	if !deactivation.hasProvisioningSettings() {
		return fmt.Sprintf("IdP configuration %q is active but has no complete provisioning settings, and Terraform will not replace them to deactivate it. Terraform retained the resource in state. To continue, do one of the following, then retry the operation: keep or restore the resource block in your configuration and run `terraform apply` to restore its settings, after running `terraform untaint <resource-address>` if the resource is tainted, for example by a failed create, because replacing it requires this deactivation; deactivate the configuration outside Terraform; or run `terraform state rm <resource-address>` to stop managing it and leave it active.", name)
	}
	if storesManualSettingsBesideMetadataURL(remote) {
		return fmt.Sprintf("IdP configuration %q is active and stores manual provisioning settings, such as an IdP entity ID, alongside its metadata URL. The Directory API accepts only one of the two in a request, so deactivating the configuration through it would erase the manual settings, and single sign-on uses a stored IdP entity ID to choose the identity provider described by the metadata. Terraform will not rewrite them to deactivate it and retained the resource in state. To continue, do one of the following, then retry the operation: deactivate the configuration outside Terraform, for example in the CoreWeave console; or run `terraform state rm <resource-address>` to stop managing it and leave it active.", name)
	}
	return ""
}

// deactivate applies request, which deactivates the remote configuration with
// its current settings, and confirms the result.
func (r *IDPConfigResource) deactivate(ctx context.Context, request *directoryv1alpha.ApplyIdpConfigRequest, diagnostics *diag.Diagnostics) {
	name := request.GetIdpConfig().GetName()
	writes := r.writes()
	config, err := r.client.Directory.ApplyIdpConfig(ctx, request)
	if err != nil {
		var apiErr *connect.Error
		if errors.As(err, &apiErr) && apiErr.Code() == connect.CodeInvalidArgument {
			diagnostics.AddError("Unable to Deactivate IdP Configuration", fmt.Sprintf("The Directory API rejected the request to deactivate IdP configuration %q: %s. Deactivating sends the configuration's current settings, which the API validates like any other apply, so it rejects the request while those settings are no longer valid, for example after the IdP security certificate expired. The configuration is still active, and Terraform retained the resource in state. To continue, do one of the following, then retry the operation: keep or restore the resource block in your configuration with settings the API accepts, such as a current certificate, and run `terraform apply`, after running `terraform untaint <resource-address>` if the resource is tainted; deactivate the configuration outside Terraform; or run `terraform state rm <resource-address>` to stop managing it and leave it active.", name, rejectionMessage(apiErr)))
			return
		}
		coreweave.HandleAPIError(ctx, err, diagnostics)
		return
	}
	writes.forget(name)
	// proto3 reports a missing active field as false, so only a configuration
	// echoing the full deactivated settings confirms it, and a read reporting
	// it absent may come from a replica that trails the write.
	if checkApplied(config, request.GetIdpConfig()) == nil {
		writes.record(request.GetIdpConfig(), idpConfigDeactivated)
		return
	}
	confirmed, err := readBackCreated(ctx, r.readBackPolicy, "IdP configuration", func(readCtx context.Context) (*directoryv1alpha.IdpConfig, error) {
		return r.get(readCtx, name)
	})
	if err != nil {
		// Expiry of the bounded confirmation window means the accepted write
		// remains unconfirmed, whether the final read reports NotFound or is
		// canceled by that window. Parent cancellation and unrelated API errors
		// retain their normal diagnostics.
		switch {
		case ctx.Err() != nil:
			coreweave.HandleAPIError(ctx, fmt.Errorf("confirming the deactivation of IdP configuration %q: %w", name, ctx.Err()), diagnostics)
		case coreweave.IsNotFoundError(err) || errors.Is(err, context.DeadlineExceeded):
			diagnostics.AddError("Unable to Deactivate IdP Configuration", "The Directory API accepted the deactivation request, but Terraform could not confirm that the IdP configuration became inactive. Terraform retained the resource in state so the operation can be retried.")
		default:
			coreweave.HandleAPIError(ctx, err, diagnostics)
		}
		return
	}
	if checkApplied(confirmed, request.GetIdpConfig()) != nil {
		diagnostics.AddError("Unable to Deactivate IdP Configuration", "The Directory API accepted the deactivation request, but Terraform could not confirm that the IdP configuration became inactive. Terraform retained the resource in state so the operation can be retried.")
		return
	}
	writes.record(request.GetIdpConfig(), idpConfigDeactivated)
}

// rejectionMessage returns the message of a request validation error with
// the field violations the API reported.
func rejectionMessage(err *connect.Error) string {
	parts := []string{err.Message()}
	for _, detail := range err.Details() {
		value, valueErr := connectproto.UnmarshalErrorDetail(detail)
		if badRequest, ok := value.(*errdetails.BadRequest); valueErr == nil && ok {
			for _, violation := range badRequest.GetFieldViolations() {
				parts = append(parts, violation.GetField()+": "+violation.GetDescription())
			}
		}
	}
	return strings.Join(parts, ": ")
}

func (r *IDPConfigResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	organizationID, err := parseIDPConfigName(req.ID)
	if err != nil {
		resp.Diagnostics.AddError("Invalid IdP Configuration Import ID", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("organization_id"), organizationID)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("name"), req.ID)...)
}
