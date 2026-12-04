package iam

import (
	"context"
	"fmt"
	"strings"
	"sync"

	directoryv1alpha "buf.build/gen/go/coreweave/directory/protocolbuffers/go/coreweave/directory/v1alpha"
	"github.com/coreweave/terraform-provider-coreweave/coreweave"
	"github.com/hashicorp/terraform-plugin-framework-validators/resourcevalidator"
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
)

// notBlankValidator rejects values that the attribute normalizers reduce to
// an empty string, including those made only of Unicode whitespace.
type notBlankValidator struct{}

func (notBlankValidator) Description(context.Context) string {
	return "must not be empty or contain only whitespace"
}

func (v notBlankValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (v notBlankValidator) ValidateString(ctx context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	if strings.TrimSpace(req.ConfigValue.ValueString()) == "" {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid Attribute Value", fmt.Sprintf("Attribute %s %s.", req.Path, v.Description(ctx)))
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
	SAMLGroupSyncEnabled   types.Bool           `tfsdk:"saml_group_sync_enabled"`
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
	notBlank := notBlankValidator{}
	urlValidators := []validator.String{stringvalidator.UTF8LengthBetween(1, 1024), notBlank}

	resp.Schema = schema.Schema{
		MarkdownDescription: iamPrivateBetaBanner + "\n\nApplies and manages the identity provider (IdP) configuration for a CoreWeave organization, which enables SAML single sign-on with the settings in `saml`. Each organization has one IdP configuration. Destroying this resource deactivates single sign-on before removing it from Terraform state because the Directory API does not provide a delete operation. Destroying never rewrites the remote settings: if the active remote configuration no longer matches this resource, because a replacement or a change outside Terraform applied other settings since Terraform last read it, Terraform leaves single sign-on active, warns, and removes the resource from state." +
			"\n\nCreating this resource fails if the organization already has an active IdP configuration, so Terraform never silently replaces live single sign-on settings. Import the existing configuration instead, or deactivate it first. An inactive configuration, such as one left behind by destroying this resource, is overwritten." +
			"\n\nDo not use `create_before_destroy` with this resource, because each organization has a single IdP configuration. If the existing configuration is active, the replacement fails to create. If it is inactive, the replacement is applied and destroying the previous object leaves it active with a warning." +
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
						Validators:          urlValidators,
						MarkdownDescription: "The identity provider entity ID for manual provisioning. Configure this together with `sso_url` and `idp_security_certificate`, or configure `metadata_url` instead.",
					},
					"sso_url": schema.StringAttribute{
						Optional:            true,
						CustomType:          samlURLType{},
						Validators:          urlValidators,
						MarkdownDescription: "The identity provider SSO URL for manual provisioning.",
					},
					"metadata_url": schema.StringAttribute{
						Optional:            true,
						CustomType:          samlURLType{},
						Validators:          urlValidators,
						MarkdownDescription: "The identity provider metadata URL. This is mutually exclusive with manual provisioning fields.",
					},
					"idp_security_certificate": schema.StringAttribute{
						Optional:            true,
						CustomType:          samlCertificateType{},
						Validators:          []validator.String{notBlank},
						MarkdownDescription: "The public identity provider certificate for manual provisioning.",
					},
					"want_assertion_signed": schema.BoolAttribute{
						Optional:            true,
						Computed:            true,
						Default:             booldefault.StaticBool(false),
						MarkdownDescription: "Whether SAML assertions must be signed. Defaults to `false`.",
					},
					"saml_group_sync_enabled": schema.BoolAttribute{
						Optional:            true,
						Computed:            true,
						Default:             booldefault.StaticBool(false),
						MarkdownDescription: "Whether group membership is synchronized from SAML assertions. Defaults to `false`.",
					},
				},
			},
			// An object rather than a nested attribute, because Terraform 1.5
			// and 1.6 crash generating configuration for a computed-only
			// nested attribute.
			"saml_service_provider": schema.ObjectAttribute{
				Computed:       true,
				AttributeTypes: samlServiceProviderAttributeTypes,
				MarkdownDescription: "The CoreWeave service provider settings to configure in the SAML application of your identity provider: `acs_url` is the assertion consumer service (ACS) URL, also called the single sign-on or reply URL, to which the identity provider sends SAML responses, and `sp_entity_id` is the service provider entity ID, also called the audience URI. The service generates these values, and Terraform reads them from the service after every apply and refresh, so they are unknown in plans that update this resource. An attribute is null while the service reports no value for it, for example when the configuration has no SAML settings.",
			},
		},
	}
}

func (r *IDPConfigResource) ConfigValidators(_ context.Context) []resource.ConfigValidator {
	saml := path.MatchRoot("saml")
	return []resource.ConfigValidator{
		resourcevalidator.ExactlyOneOf(saml.AtName("metadata_url"), saml.AtName("idp_entity_id")),
		resourcevalidator.RequiredTogether(
			saml.AtName("idp_entity_id"),
			saml.AtName("sso_url"),
			saml.AtName("idp_security_certificate"),
		),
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
		WantAssertionSigned:  types.BoolValue(details.GetWantAssertionSigned()),
		SAMLGroupSyncEnabled: types.BoolValue(details.GetSamlGroupSyncEnabled()),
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
	if details.GetSamlGroupSyncEnabled() != want.GetSamlGroupSyncEnabled() {
		return fmt.Errorf("saml.saml_group_sync_enabled is %t, expected %t", details.GetSamlGroupSyncEnabled(), want.GetSamlGroupSyncEnabled())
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

func (m *IDPConfigResourceModel) applyRequest(name string, active bool) *directoryv1alpha.ApplyIdpConfigRequest {
	saml := m.samlSettings()
	details := &directoryv1alpha.WorkforceSamlDetails{
		WantAssertionSigned:  saml.WantAssertionSigned.ValueBool(),
		SamlGroupSyncEnabled: saml.SAMLGroupSyncEnabled.ValueBool(),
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
	return r.client.Directory.GetIdpConfig(ctx, &directoryv1alpha.GetIdpConfigRequest{Name: name})
}

// apply returns an error describing an invalid result only after
// ApplyIdpConfig itself succeeded; callers can tell the two cases apart with
// the applied flag. With such an error it also returns the configuration read
// back for name, if the read succeeded, so callers can record what the API
// reported instead of what was requested. An apply response that did not
// reflect the request is never returned, because it may be stale or omit
// fields that proto3 then reports as zero values.
func (r *IDPConfigResource) apply(ctx context.Context, data *IDPConfigResourceModel, name string) (applied bool, observed *directoryv1alpha.IdpConfig, err error) {
	request := data.applyRequest(name, data.Active.ValueBool())
	config, err := r.client.Directory.ApplyIdpConfig(ctx, request)
	if err != nil {
		return false, nil, err
	}
	responseErr := data.setFromApplied(config, request.GetIdpConfig())
	if responseErr == nil {
		return true, nil, nil
	}
	readBack, readErr := readBackCreated(ctx, r.readBackPolicy, "IdP configuration", func(readCtx context.Context) (*directoryv1alpha.IdpConfig, error) {
		return r.get(readCtx, name)
	})
	if readErr != nil {
		return true, nil, fmt.Errorf("returned an invalid response (%s), and reading it back failed: %w", responseErr.Error(), readErr)
	}
	if readBackErr := data.setFromApplied(readBack, request.GetIdpConfig()); readBackErr != nil {
		if checkIDPConfigName(readBack, name) == nil {
			observed = readBack
		}
		return true, observed, fmt.Errorf("neither the apply response nor a subsequent read reflected the requested configuration (%s; read: %w)", responseErr.Error(), readBackErr)
	}
	return true, nil, nil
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
// including the one left by destroying this resource, may be overwritten.
func (r *IDPConfigResource) ensureCreatable(ctx context.Context, organizationID, name string, diagnostics *diag.Diagnostics) bool {
	existing, err := r.get(ctx, name)
	if err != nil {
		if coreweave.IsNotFoundError(err) {
			return true
		}
		coreweave.HandleAPIError(ctx, err, diagnostics)
		return false
	}
	if err := checkIDPConfigName(existing, name); err != nil {
		diagnostics.AddError("Unexpected API Response", fmt.Sprintf("The Directory API returned an invalid IdP configuration while Terraform checked for an existing configuration: %s. Terraform did not apply any changes.", err))
		return false
	}
	if existing.GetActive() {
		diagnostics.AddError(
			"IdP Configuration Already Exists",
			fmt.Sprintf("Organization %q already has an active IdP configuration, and Terraform will not overwrite live single sign-on settings it does not manage. To manage the existing configuration, import it with `terraform import <resource-address> %s` (or an `import` block with that ID) and then apply. To replace it, deactivate it first. This error also occurs when this resource is replaced with `create_before_destroy`, which it does not support because each organization has a single IdP configuration.", organizationID, name),
		)
		return false
	}
	return true
}

func (r *IDPConfigResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var data IDPConfigResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}
	name := idpConfigName(data.OrganizationID.ValueString())
	defer lockIDPConfig(name)()
	if !r.ensureCreatable(ctx, data.OrganizationID.ValueString(), name, &resp.Diagnostics) {
		return
	}
	applied, observed, err := r.apply(ctx, &data, name)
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
	config, err := r.get(ctx, name)
	if err != nil {
		if coreweave.IsNotFoundError(err) {
			resp.State.RemoveResource(ctx)
			return
		}
		coreweave.HandleAPIError(ctx, err, &resp.Diagnostics)
		return
	}
	if err := data.setFromProto(config, name); err != nil {
		resp.Diagnostics.AddError("Unexpected API Response", err.Error())
		return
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
	applied, observed, err := r.apply(ctx, &data, name)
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
	remote, err := r.get(ctx, name)
	if err != nil {
		if coreweave.IsNotFoundError(err) {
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
		return
	}

	// ApplyIdpConfig replaces the whole configuration, so deactivate with the
	// remote settings to never rewrite them.
	deactivation := data
	if err := deactivation.setFromProto(remote, name); err != nil {
		resp.Diagnostics.AddError("Unexpected API Response", err.Error())
		return
	}
	if !deactivation.hasProvisioningSettings() {
		resp.Diagnostics.AddError("Unable to Deactivate IdP Configuration", fmt.Sprintf("IdP configuration %q is active but has no complete provisioning settings, and Terraform will not replace them to deactivate it. Terraform retained the resource in state. To continue, do one of the following, then retry the operation: keep or restore the resource block in your configuration and run `terraform apply` to restore its settings, after running `terraform untaint <resource-address>` if the resource is tainted, for example by a failed create, because replacing it requires this deactivation; deactivate the configuration outside Terraform; or run `terraform state rm <resource-address>` to stop managing it and leave it active.", name))
		return
	}
	deactivationRequest := deactivation.applyRequest(name, false)
	if err := checkApplied(remote, data.applyRequest(name, data.Active.ValueBool()).GetIdpConfig()); err != nil {
		resp.Diagnostics.AddWarning(
			"IdP Configuration Left Active",
			fmt.Sprintf("Terraform removed %q from state without deactivating it because the active remote configuration no longer matches this resource: %s. Another configuration was applied since Terraform last read it, for example by a replacement created with `create_before_destroy` or by a change outside Terraform. Deactivate it outside Terraform if single sign-on should be disabled.", name, err),
		)
		return
	}

	config, err := r.client.Directory.ApplyIdpConfig(ctx, deactivationRequest)
	if err != nil {
		coreweave.HandleAPIError(ctx, err, &resp.Diagnostics)
		return
	}
	// proto3 reports a missing active field as false, so only a response
	// echoing the full deactivated configuration confirms it.
	if checkApplied(config, deactivationRequest.GetIdpConfig()) == nil {
		return
	}
	confirmed, err := r.get(ctx, name)
	if err != nil {
		if coreweave.IsNotFoundError(err) {
			return
		}
		coreweave.HandleAPIError(ctx, err, &resp.Diagnostics)
		return
	}
	if checkIDPConfigName(confirmed, name) != nil || confirmed.GetActive() {
		resp.Diagnostics.AddError("Unable to Deactivate IdP Configuration", "The Directory API accepted the deactivation request, but Terraform could not confirm that the IdP configuration became inactive. Terraform retained the resource in state so the operation can be retried.")
	}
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
