package iam

import (
	"encoding/pem"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	directoryv1alpha "buf.build/gen/go/coreweave/directory/protocolbuffers/go/coreweave/directory/v1alpha"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/path"
	frameworkresource "github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
)

func TestIDPConfigSchema(t *testing.T) {
	t.Parallel()
	response := &frameworkresource.SchemaResponse{}
	NewIDPConfigResource().Schema(t.Context(), frameworkresource.SchemaRequest{}, response)
	require.False(t, response.Diagnostics.HasError(), response.Diagnostics.Errors())
	diagnostics := response.Schema.ValidateImplementation(t.Context())
	require.False(t, diagnostics.HasError(), diagnostics.Errors())

	assert.ElementsMatch(t, []string{"organization_id", "name", "display_name", "active", "saml", "saml_service_provider"}, slices.Collect(maps.Keys(response.Schema.Attributes)))
	for _, attribute := range []string{"organization_id", "active", "saml"} {
		assert.True(t, response.Schema.Attributes[attribute].IsRequired(), attribute)
	}
	for _, attribute := range []string{"name", "display_name", "saml_service_provider"} {
		assert.True(t, response.Schema.Attributes[attribute].IsComputed(), attribute)
		assert.False(t, response.Schema.Attributes[attribute].IsOptional(), attribute)
	}
	// Terraform 1.5 through 1.8 cannot generate configuration for a
	// configurable nested attribute with computed-only attributes, and 1.5
	// and 1.6 crash on a computed-only nested attribute.
	saml, ok := response.Schema.Attributes["saml"].(schema.SingleNestedAttribute)
	require.True(t, ok, "saml must be a single nested attribute")
	assert.ElementsMatch(t, []string{"idp_entity_id", "sso_url", "metadata_url", "idp_security_certificate", "want_assertion_signed"}, slices.Collect(maps.Keys(saml.Attributes)))
	for name, attribute := range saml.Attributes {
		assert.True(t, attribute.IsOptional(), name)
	}
	serviceProvider, ok := response.Schema.Attributes["saml_service_provider"].(schema.ObjectAttribute)
	require.True(t, ok, "saml_service_provider must be an object attribute")
	assert.Equal(t, map[string]attr.Type{"acs_url": types.StringType, "sp_entity_id": types.StringType}, serviceProvider.AttributeTypes)
	// Sensitive attributes are omitted from `terraform plan -generate-config-out`.
	for name, attribute := range response.Schema.Attributes {
		assert.False(t, attribute.IsSensitive(), name)
	}
	for name, attribute := range saml.Attributes {
		assert.False(t, attribute.IsSensitive(), "saml."+name)
	}
}

func serviceProviderValues(t *testing.T, model IDPConfigResourceModel) (acsURL, spEntityID types.String) {
	t.Helper()
	require.False(t, model.SAMLServiceProvider.IsNull() || model.SAMLServiceProvider.IsUnknown(), "saml_service_provider must be known and not null")
	attributes := model.SAMLServiceProvider.Attributes()
	acsURL, ok := attributes["acs_url"].(types.String)
	require.True(t, ok)
	spEntityID, ok = attributes["sp_entity_id"].(types.String)
	require.True(t, ok)
	return acsURL, spEntityID
}

type samlAttributeState int

const (
	samlAttributeNull samlAttributeState = iota
	samlAttributeKnown
	samlAttributeUnknown
)

func (s samlAttributeState) String() string {
	return [...]string{"null", "known", "unknown"}[s]
}

func (s samlAttributeState) value(known string) tftypes.Value {
	switch s {
	case samlAttributeKnown:
		return tftypes.NewValue(tftypes.String, known)
	case samlAttributeUnknown:
		return tftypes.NewValue(tftypes.String, tftypes.UnknownValue)
	case samlAttributeNull:
	}
	return tftypes.NewValue(tftypes.String, nil)
}

// validateIDPConfigSAML runs the resource's config validators on a
// configuration whose saml attribute is saml(samlType).
func validateIDPConfigSAML(t *testing.T, saml func(samlType tftypes.Object) tftypes.Value) []string {
	t.Helper()
	ctx := t.Context()
	resource := NewIDPConfigResource()
	schemaResponse := &frameworkresource.SchemaResponse{}
	resource.Schema(ctx, frameworkresource.SchemaRequest{}, schemaResponse)
	objectType, ok := schemaResponse.Schema.Type().TerraformType(ctx).(tftypes.Object)
	require.True(t, ok)
	samlType, ok := objectType.AttributeTypes["saml"].(tftypes.Object)
	require.True(t, ok)
	raw := tftypes.NewValue(objectType, map[string]tftypes.Value{
		"organization_id":       tftypes.NewValue(tftypes.String, "a1b2c3"),
		"name":                  tftypes.NewValue(tftypes.String, nil),
		"display_name":          tftypes.NewValue(tftypes.String, nil),
		"active":                tftypes.NewValue(tftypes.Bool, true),
		"saml":                  saml(samlType),
		"saml_service_provider": tftypes.NewValue(objectType.AttributeTypes["saml_service_provider"], nil),
	})
	var errs []string
	for _, configValidator := range resource.(frameworkresource.ResourceWithConfigValidators).ConfigValidators(ctx) {
		response := &frameworkresource.ValidateConfigResponse{}
		configValidator.ValidateResource(ctx, frameworkresource.ValidateConfigRequest{Config: tfsdk.Config{Schema: schemaResponse.Schema, Raw: raw}}, response)
		for _, diagnostic := range response.Diagnostics.Errors() {
			errs = append(errs, diagnostic.Summary()+": "+diagnostic.Detail())
		}
	}
	return errs
}

func TestIDPConfigConfigValidatorsRejectExactlyImpossibleSAML(t *testing.T) {
	t.Parallel()
	states := []samlAttributeState{samlAttributeNull, samlAttributeKnown, samlAttributeUnknown}
	for _, metadataURL := range states {
		for _, entityID := range states {
			for _, ssoURL := range states {
				for _, certificate := range states {
					manual := []samlAttributeState{entityID, ssoURL, certificate}
					metadataPossible := metadataURL != samlAttributeNull && !slices.Contains(manual, samlAttributeKnown)
					manualPossible := metadataURL != samlAttributeKnown && !slices.Contains(manual, samlAttributeNull)
					name := fmt.Sprintf("metadata_url=%s idp_entity_id=%s sso_url=%s idp_security_certificate=%s", metadataURL, entityID, ssoURL, certificate)
					t.Run(name, func(t *testing.T) {
						t.Parallel()
						errs := validateIDPConfigSAML(t, func(samlType tftypes.Object) tftypes.Value {
							return tftypes.NewValue(samlType, map[string]tftypes.Value{
								"metadata_url":             metadataURL.value("https://idp.example.com/metadata"),
								"idp_entity_id":            entityID.value("https://idp.example.com/entity"),
								"sso_url":                  ssoURL.value("https://idp.example.com/sso"),
								"idp_security_certificate": certificate.value("certificate"),
								"want_assertion_signed":    tftypes.NewValue(tftypes.Bool, nil),
							})
						})
						if metadataPossible || manualPossible {
							assert.Empty(t, errs)
							return
						}
						require.Len(t, errs, 1)
						assert.Contains(t, errs[0], "Invalid Attribute Combination")
					})
				}
			}
		}
	}

	t.Run("unknown saml", func(t *testing.T) {
		t.Parallel()
		assert.Empty(t, validateIDPConfigSAML(t, func(samlType tftypes.Object) tftypes.Value {
			return tftypes.NewValue(samlType, tftypes.UnknownValue)
		}))
	})
}

func TestIDPConfigWritesRecognizeDeactivationsAndActiveApplies(t *testing.T) {
	t.Parallel()
	const name = "organizations/a1b2c3/idpConfigs/saml"
	const url = "https://idp.example.com/metadata"
	config := func(active bool, details *directoryv1alpha.WorkforceSamlDetails) *directoryv1alpha.IdpConfig {
		return &directoryv1alpha.IdpConfig{Name: name, Active: active, WorkforceSaml: details}
	}
	metadata := func() *directoryv1alpha.WorkforceSamlDetails {
		return &directoryv1alpha.WorkforceSamlDetails{MetadataUrl: url, SamlGroupSyncEnabled: true}
	}
	writes := &idpConfigWrites{last: map[string]idpConfigWrite{}, existing: map[string]bool{}}
	assert.False(t, writes.deactivationPending(config(true, metadata())), "nothing was written")

	for kind, label := range map[idpConfigWriteKind]string{idpConfigCreated: "create", idpConfigUpdated: "update"} {
		writes.record(config(false, metadata()), kind)
		assert.False(t, writes.deactivationPending(config(true, metadata())), "an inactive %s is not a deactivation", label)
	}

	writes.record(config(false, metadata()), idpConfigDeactivated)
	assert.True(t, writes.deactivationPending(config(true, metadata())))
	assert.False(t, writes.appliedActive(name), "a deactivation is not an active apply")
	assert.False(t, writes.deactivationPending(&directoryv1alpha.IdpConfig{Name: "organizations/z9y8x7/idpConfigs/saml", Active: true, WorkforceSaml: metadata()}), "another organization")
	for label, change := range map[string]func(*directoryv1alpha.WorkforceSamlDetails){
		"another metadata URL":          func(d *directoryv1alpha.WorkforceSamlDetails) { d.MetadataUrl = "https://other.example.com/metadata" },
		"surrounding whitespace":        func(d *directoryv1alpha.WorkforceSamlDetails) { d.MetadataUrl = " " + url + "\n" },
		"an IdP entity ID added":        func(d *directoryv1alpha.WorkforceSamlDetails) { d.IdpEntityId = "https://idp.example.com/entity" },
		"an SSO URL added":              func(d *directoryv1alpha.WorkforceSamlDetails) { d.SsoUrl = "https://idp.example.com/sso" },
		"a certificate added":           func(d *directoryv1alpha.WorkforceSamlDetails) { d.IdpSecurityCertificate = "certificate" },
		"another want_assertion_signed": func(d *directoryv1alpha.WorkforceSamlDetails) { d.WantAssertionSigned = true },
		"another group sync value":      func(d *directoryv1alpha.WorkforceSamlDetails) { d.SamlGroupSyncEnabled = false },
	} {
		details := metadata()
		change(details)
		assert.False(t, writes.deactivationPending(config(true, details)), label)
	}

	writes.record(config(true, metadata()), idpConfigCreated)
	assert.False(t, writes.deactivationPending(config(true, metadata())), "the last write was a create")
	assert.True(t, writes.appliedActive(name))

	writes.forget(name)
	assert.False(t, writes.appliedActive(name), "forgotten once another apply is accepted")
}

func TestIDPConfigNotBlankValidator(t *testing.T) {
	t.Parallel()
	tests := map[string]struct {
		value types.String
		blank bool
	}{
		"null":              {value: types.StringNull()},
		"unknown":           {value: types.StringUnknown()},
		"value":             {value: types.StringValue("https://idp.example.com/metadata")},
		"padded value":      {value: types.StringValue("\u00a0certificate\n")},
		"zero-width space":  {value: types.StringValue("\u200b")},
		"empty":             {value: types.StringValue(""), blank: true},
		"ASCII whitespace":  {value: types.StringValue(" \t\r\n"), blank: true},
		"vertical tab":      {value: types.StringValue("\v"), blank: true},
		"next line":         {value: types.StringValue("\u0085"), blank: true},
		"no-break space":    {value: types.StringValue("\u00a0"), blank: true},
		"em space":          {value: types.StringValue("\u2003"), blank: true},
		"line separator":    {value: types.StringValue("\u2028"), blank: true},
		"ideographic space": {value: types.StringValue("\u3000"), blank: true},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			response := &validator.StringResponse{}
			idpConfigNotBlankValidator{}.ValidateString(t.Context(), validator.StringRequest{Path: path.Root("saml").AtName("metadata_url"), ConfigValue: test.value}, response)
			if !test.blank {
				assert.False(t, response.Diagnostics.HasError(), response.Diagnostics.Errors())
				return
			}
			require.Len(t, response.Diagnostics.Errors(), 1)
			assert.Equal(t, "Attribute saml.metadata_url must not be empty or contain only whitespace.", response.Diagnostics.Errors()[0].Detail())
		})
	}
}

func TestIDPConfigHTTPURLValidator(t *testing.T) {
	t.Parallel()
	tests := map[string]struct {
		value   types.String
		invalid bool
	}{
		"null":                {value: types.StringNull()},
		"unknown":             {value: types.StringUnknown()},
		"blank":               {value: types.StringValue(" ")},
		"HTTPS":               {value: types.StringValue("https://idp.example.com/metadata")},
		"HTTP":                {value: types.StringValue("http://idp.example.com/metadata")},
		"uppercase scheme":    {value: types.StringValue("HTTPS://idp.example.com/metadata")},
		"port and query":      {value: types.StringValue("https://idp.example.com:8443/saml?app=1")},
		"leading space":       {value: types.StringValue(" https://idp.example.com/metadata"), invalid: true},
		"trailing newline":    {value: types.StringValue("https://idp.example.com/metadata\n"), invalid: true},
		"no scheme":           {value: types.StringValue("idp.example.com/metadata"), invalid: true},
		"relative path":       {value: types.StringValue("/metadata"), invalid: true},
		"another scheme":      {value: types.StringValue("ftp://idp.example.com/metadata"), invalid: true},
		"no host":             {value: types.StringValue("https:///metadata"), invalid: true},
		"port without host":   {value: types.StringValue("https://:443/metadata"), invalid: true},
		"URN":                 {value: types.StringValue("urn:example:idp"), invalid: true},
		"unparsable":          {value: types.StringValue("https://idp.example.com/%zz"), invalid: true},
		"scheme without host": {value: types.StringValue("https:idp.example.com"), invalid: true},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			response := &validator.StringResponse{}
			idpConfigHTTPURLValidator{}.ValidateString(t.Context(), validator.StringRequest{Path: path.Root("saml").AtName("metadata_url"), ConfigValue: test.value}, response)
			if !test.invalid {
				assert.False(t, response.Diagnostics.HasError(), response.Diagnostics.Errors())
				return
			}
			require.Len(t, response.Diagnostics.Errors(), 1)
			assert.Contains(t, response.Diagnostics.Errors()[0].Detail(), "Attribute saml.metadata_url must be an absolute HTTP or HTTPS URL with a host")
		})
	}
}

func TestIDPConfigMetadataUsesIAMNamespace(t *testing.T) {
	t.Parallel()
	response := &frameworkresource.MetadataResponse{}
	NewIDPConfigResource().Metadata(t.Context(), frameworkresource.MetadataRequest{ProviderTypeName: "coreweave"}, response)
	assert.Equal(t, "coreweave_iam_idp_config", response.TypeName)
}

func TestIDPConfigApplyRequest(t *testing.T) {
	t.Parallel()

	t.Run("metadata URL", func(t *testing.T) {
		model := IDPConfigResourceModel{
			OrganizationID: types.StringValue("a1b2c3"), Active: types.BoolValue(true),
			SAML: &IDPConfigSAMLResourceModel{
				MetadataURL:         normalizedString[urlNormalizer]("https://idp.example.com/metadata"),
				WantAssertionSigned: types.BoolValue(true),
			},
		}
		config := model.applyRequest("organizations/a1b2c3/idpConfigs/saml", true, true).GetIdpConfig()
		require.NotNil(t, config)
		assert.Equal(t, "organizations/a1b2c3/idpConfigs/saml", config.GetName())
		assert.True(t, config.GetActive())
		assert.Equal(t, "https://idp.example.com/metadata", config.GetWorkforceSaml().GetMetadataUrl())
		assert.Empty(t, config.GetWorkforceSaml().GetIdpEntityId())
		assert.True(t, config.GetWorkforceSaml().GetWantAssertionSigned())
		assert.True(t, config.GetWorkforceSaml().GetSamlGroupSyncEnabled())
	})

	t.Run("manual", func(t *testing.T) {
		model := IDPConfigResourceModel{
			OrganizationID: types.StringValue("a1b2c3"), Active: types.BoolValue(false),
			SAML: &IDPConfigSAMLResourceModel{
				MetadataURL: normalizedStringNull[urlNormalizer](),
				IDPEntityID: normalizedString[urlNormalizer]("https://idp.example.com/entity"),
				SSOURL:      normalizedString[urlNormalizer]("https://idp.example.com/sso"), IDPSecurityCertificate: normalizedString[certificateNormalizer]("certificate"),
				WantAssertionSigned: types.BoolValue(false),
			},
		}
		config := model.applyRequest("organizations/a1b2c3/idpConfigs/saml", false, false).GetIdpConfig()
		require.NotNil(t, config)
		assert.False(t, config.GetActive())
		assert.Equal(t, "https://idp.example.com/entity", config.GetWorkforceSaml().GetIdpEntityId())
		assert.Equal(t, "https://idp.example.com/sso", config.GetWorkforceSaml().GetSsoUrl())
		assert.Equal(t, "certificate", config.GetWorkforceSaml().GetIdpSecurityCertificate())
		assert.Empty(t, config.GetWorkforceSaml().GetMetadataUrl())
	})

	t.Run("state without SAML settings", func(t *testing.T) {
		model := IDPConfigResourceModel{OrganizationID: types.StringValue("a1b2c3"), Active: types.BoolValue(true)}
		assert.False(t, model.hasProvisioningSettings())
		config := model.applyRequest("organizations/a1b2c3/idpConfigs/saml", true, false).GetIdpConfig()
		require.NotNil(t, config.GetWorkforceSaml())
		assert.Empty(t, config.GetWorkforceSaml().GetMetadataUrl())
		assert.Empty(t, config.GetWorkforceSaml().GetIdpEntityId())
		assert.False(t, config.GetWorkforceSaml().GetWantAssertionSigned())
	})
}

func TestIDPConfigSetFromProto(t *testing.T) {
	t.Parallel()
	config := &directoryv1alpha.IdpConfig{
		Name: "organizations/a1b2c3/idpConfigs/saml", OrgId: "a1b2c3", DisplayName: "SAML SSO", Active: true,
		WorkforceSaml: &directoryv1alpha.WorkforceSamlDetails{
			Provider: "metadata", MetadataUrl: "https://idp.example.com/metadata",
			AcsUrl: "https://api.coreweave.com/saml/acs", SpEntityId: "https://api.coreweave.com/saml/metadata",
			WantAssertionSigned: true, SamlGroupSyncEnabled: true,
		},
	}
	var model IDPConfigResourceModel
	require.NoError(t, model.setFromProto(config, "organizations/a1b2c3/idpConfigs/saml"))
	assert.Equal(t, config.GetName(), model.Name.ValueString())
	assert.Equal(t, "SAML SSO", model.DisplayName.ValueString())
	require.NotNil(t, model.SAML)
	assert.Equal(t, "https://idp.example.com/metadata", model.SAML.MetadataURL.ValueString())
	acsURL, spEntityID := serviceProviderValues(t, model)
	assert.Equal(t, "https://api.coreweave.com/saml/acs", acsURL.ValueString())
	assert.Equal(t, "https://api.coreweave.com/saml/metadata", spEntityID.ValueString())
	assert.True(t, model.SAML.IDPEntityID.IsNull())
	assert.True(t, model.SAML.SSOURL.IsNull())
	assert.True(t, model.SAML.IDPSecurityCertificate.IsNull())
}

// Delete copies the state model and overwrites the copy with the remote
// settings, then compares the remote settings with the original.
func TestIDPConfigSetFromProtoDoesNotModifyCopies(t *testing.T) {
	t.Parallel()
	original := IDPConfigResourceModel{
		SAML: &IDPConfigSAMLResourceModel{
			MetadataURL: normalizedString[urlNormalizer]("https://idp.example.com/metadata"),
		},
		SAMLServiceProvider: samlServiceProvider(types.StringValue("https://api.coreweave.com/saml/acs"), types.StringNull()),
	}
	remote := original
	require.NoError(t, remote.setFromProto(&directoryv1alpha.IdpConfig{
		Name: "organizations/a1b2c3/idpConfigs/saml", Active: true,
		WorkforceSaml: &directoryv1alpha.WorkforceSamlDetails{MetadataUrl: "https://rotated.example.com/metadata", AcsUrl: "https://api.coreweave.com/saml/acs/rotated"},
	}, "organizations/a1b2c3/idpConfigs/saml"))
	assert.Equal(t, "https://rotated.example.com/metadata", remote.SAML.MetadataURL.ValueString())
	assert.Equal(t, "https://idp.example.com/metadata", original.SAML.MetadataURL.ValueString())
	remoteACSURL, _ := serviceProviderValues(t, remote)
	originalACSURL, _ := serviceProviderValues(t, original)
	assert.Equal(t, "https://api.coreweave.com/saml/acs/rotated", remoteACSURL.ValueString())
	assert.Equal(t, "https://api.coreweave.com/saml/acs", originalACSURL.ValueString())
}

func TestIDPConfigSetFromProtoRejectsMismatchedName(t *testing.T) {
	t.Parallel()
	var model IDPConfigResourceModel
	require.ErrorContains(t, model.setFromProto(&directoryv1alpha.IdpConfig{Name: "organizations/z9y8x7/idpConfigs/saml"}, "organizations/a1b2c3/idpConfigs/saml"), "does not match")
	require.ErrorContains(t, model.setFromProto(&directoryv1alpha.IdpConfig{}, "organizations/a1b2c3/idpConfigs/saml"), "does not match")
	require.ErrorContains(t, model.setFromProto(nil, "organizations/a1b2c3/idpConfigs/saml"), "missing")
}

func TestIDPConfigSetFromProtoWithoutSettingsIsUnprovisioned(t *testing.T) {
	t.Parallel()
	model := IDPConfigResourceModel{
		Active: types.BoolValue(true),
		SAML: &IDPConfigSAMLResourceModel{
			MetadataURL:         normalizedString[urlNormalizer]("https://idp.example.com/metadata"),
			WantAssertionSigned: types.BoolValue(true),
		},
		SAMLServiceProvider: samlServiceProvider(types.StringValue("https://api.coreweave.com/saml/acs"), types.StringValue("https://api.coreweave.com/saml/metadata")),
	}
	require.NoError(t, model.setFromProto(&directoryv1alpha.IdpConfig{Name: "organizations/a1b2c3/idpConfigs/saml"}, "organizations/a1b2c3/idpConfigs/saml"))
	assert.False(t, model.Active.ValueBool())
	require.NotNil(t, model.SAML)
	assert.True(t, model.SAML.MetadataURL.IsNull())
	assert.True(t, model.SAML.IDPEntityID.IsNull())
	assert.True(t, model.SAML.SSOURL.IsNull())
	assert.True(t, model.SAML.IDPSecurityCertificate.IsNull())
	acsURL, spEntityID := serviceProviderValues(t, model)
	assert.True(t, acsURL.IsNull())
	assert.True(t, spEntityID.IsNull())
	assert.False(t, model.SAML.WantAssertionSigned.ValueBool())
	assert.False(t, model.hasProvisioningSettings())
}

func TestIDPConfigSetFromApplied(t *testing.T) {
	t.Parallel()
	const name = "organizations/a1b2c3/idpConfigs/saml"
	metadata := &directoryv1alpha.IdpConfig{Name: name, Active: true, WorkforceSaml: &directoryv1alpha.WorkforceSamlDetails{MetadataUrl: "https://idp.example.com/metadata"}}
	manual := &directoryv1alpha.IdpConfig{Name: name, Active: true, WorkforceSaml: &directoryv1alpha.WorkforceSamlDetails{
		IdpEntityId: "https://idp.example.com/entity", SsoUrl: "https://idp.example.com/sso", IdpSecurityCertificate: "certificate",
	}}
	with := func(base *directoryv1alpha.IdpConfig, change func(*directoryv1alpha.WorkforceSamlDetails)) *directoryv1alpha.IdpConfig {
		config := proto.Clone(base).(*directoryv1alpha.IdpConfig)
		change(config.GetWorkforceSaml())
		return config
	}
	tests := map[string]struct {
		requested *directoryv1alpha.IdpConfig
		response  *directoryv1alpha.IdpConfig
		err       string
	}{
		"valid metadata": {requested: metadata, response: metadata},
		"valid manual":   {requested: manual, response: manual},
		"equivalent formatting": {
			requested: with(manual, func(d *directoryv1alpha.WorkforceSamlDetails) { d.IdpSecurityCertificate = " certificate\n" }),
			response:  with(manual, func(d *directoryv1alpha.WorkforceSamlDetails) { d.SsoUrl = " https://idp.example.com/sso\n" }),
		},
		"metadata mode ignores derived manual fields": {
			requested: metadata,
			response:  with(metadata, func(d *directoryv1alpha.WorkforceSamlDetails) { d.IdpEntityId = "https://derived.example.com/entity" }),
		},
		"empty response":  {requested: metadata, response: &directoryv1alpha.IdpConfig{}, err: "does not match"},
		"other org":       {requested: metadata, response: &directoryv1alpha.IdpConfig{Name: "organizations/z9y8x7/idpConfigs/saml", Active: true}, err: "does not match"},
		"active mismatch": {requested: metadata, response: &directoryv1alpha.IdpConfig{Name: name, WorkforceSaml: metadata.GetWorkforceSaml()}, err: "active"},
		"no settings":     {requested: metadata, response: &directoryv1alpha.IdpConfig{Name: name, Active: true}, err: "settings are missing"},
		"empty settings":  {requested: metadata, response: &directoryv1alpha.IdpConfig{Name: name, Active: true, WorkforceSaml: &directoryv1alpha.WorkforceSamlDetails{}}, err: "metadata URL is missing"},
		"mode mismatch":   {requested: manual, response: metadata, err: "instead of manual provisioning"},
		"metadata URL mismatch": {
			requested: metadata, response: with(metadata, func(d *directoryv1alpha.WorkforceSamlDetails) { d.MetadataUrl += "/" }), err: "metadata URL does not match",
		},
		"entity ID mismatch": {
			requested: manual, response: with(manual, func(d *directoryv1alpha.WorkforceSamlDetails) { d.IdpEntityId = "urn:other" }), err: "entity ID does not match",
		},
		"SSO URL mismatch": {
			requested: manual, response: with(manual, func(d *directoryv1alpha.WorkforceSamlDetails) { d.SsoUrl = "https://IDP.example.com/sso" }), err: "SSO URL does not match",
		},
		"certificate missing": {
			requested: manual, response: with(manual, func(d *directoryv1alpha.WorkforceSamlDetails) { d.IdpSecurityCertificate = "" }), err: "certificate is missing",
		},
		"certificate mismatch": {
			requested: manual, response: with(manual, func(d *directoryv1alpha.WorkforceSamlDetails) { d.IdpSecurityCertificate = "rotated" }), err: "certificate does not match",
		},
		"want_assertion_signed mismatch": {
			requested: metadata, response: with(metadata, func(d *directoryv1alpha.WorkforceSamlDetails) { d.WantAssertionSigned = true }), err: "saml.want_assertion_signed",
		},
	}
	for testName, test := range tests {
		t.Run(testName, func(t *testing.T) {
			t.Parallel()
			var model IDPConfigResourceModel
			err := model.setFromApplied(test.response, test.requested)
			if test.err == "" {
				require.NoError(t, err)
				assert.True(t, model.hasProvisioningSettings())
				return
			}
			require.ErrorContains(t, err, test.err)
			assert.True(t, model.Name.IsNull(), "an invalid response must not modify the model")
			assert.Nil(t, model.SAML, "an invalid response must not modify the model")
			assert.True(t, model.SAMLServiceProvider.IsNull(), "an invalid response must not modify the model")
		})
	}
}

func TestIDPConfigServerDerivedURLsAreNotCarriedForward(t *testing.T) {
	t.Parallel()
	response := &frameworkresource.SchemaResponse{}
	NewIDPConfigResource().Schema(t.Context(), frameworkresource.SchemaRequest{}, response)
	serviceProvider, ok := response.Schema.Attributes["saml_service_provider"].(schema.ObjectAttribute)
	require.True(t, ok)
	assert.Empty(t, serviceProvider.PlanModifiers)
	assert.Nil(t, serviceProvider.Default)
}

func TestIDPConfigStringSemanticEquality(t *testing.T) {
	t.Parallel()
	certificate := "-----BEGIN CERTIFICATE-----\nMIIB\n-----END CERTIFICATE-----"
	body := make([]byte, 120)
	for i := range body {
		body[i] = byte(i*7 + 3)
	}
	wrapped := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: body}))
	lines := strings.Split(strings.TrimSpace(wrapped), "\n")
	singleLine := lines[0] + "\n" + strings.Join(lines[1:len(lines)-1], "") + "\n" + lines[len(lines)-1]
	for i := range body {
		body[i] = byte(i*11 + 5)
	}
	other := strings.TrimSpace(string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: body})))
	otherLines := strings.Split(other, "\n")
	cert := func(value string) basetypes.StringValuableWithSemanticEquals {
		return normalizedString[certificateNormalizer](value)
	}
	url := func(value string) basetypes.StringValuableWithSemanticEquals {
		return normalizedString[urlNormalizer](value)
	}
	tests := map[string]struct {
		prior, next basetypes.StringValuableWithSemanticEquals
		equal       bool
	}{
		"certificate trailing newline":        {cert(certificate + "\n"), cert(certificate), true},
		"certificate CRLF and indent":         {cert("  -----BEGIN CERTIFICATE-----\r\n  MIIB\r\n\r\n  -----END CERTIFICATE-----\r\n"), cert(certificate), true},
		"certificate content change":          {cert(certificate), cert(strings.Replace(certificate, "MIIB", "MIIC", 1)), false},
		"certificate rewrapped":               {cert(singleLine), cert(wrapped), true},
		"certificate rewrapped content":       {cert(singleLine), cert(strings.Replace(wrapped, lines[1][:4], "AAAA", 1)), false},
		"certificate chain":                   {cert(certificate + "\n\n" + singleLine), cert(certificate + "\n" + wrapped), true},
		"certificate block type":              {cert(certificate), cert(strings.ReplaceAll(certificate, "CERTIFICATE", "PUBLIC KEY")), false},
		"certificate surrounding text":        {cert("subject=example\n" + certificate), cert(certificate), false},
		"certificate after damaged footer":    {cert(strings.Replace(other, "-----END CERTIFICATE-----", "-----END CERTIFICAT-----", 1) + "\n" + wrapped), cert(wrapped), false},
		"certificate after missing footer":    {cert(strings.Join(otherLines[:len(otherLines)-1], "\n") + "\n" + wrapped), cert(wrapped), false},
		"certificate after bad base64":        {cert(strings.Replace(other, otherLines[1][:1], "!", 1) + "\n" + wrapped), cert(wrapped), false},
		"certificate after unterminated text": {cert("-----BEGIN NOTE-----\nrotate to the certificate below\n" + wrapped), cert(wrapped), false},
		"certificate after well-formed block": {cert(other + "\n" + wrapped), cert(wrapped), false},
		"damaged PEM reformatted":             {cert("-----BEGIN NOTE-----\r\n  note\r\n" + singleLine), cert("-----BEGIN NOTE-----\nnote\n" + wrapped), true},
		"certificate without PEM armor":       {cert("MIIB\n  MIIC\n"), cert("MIIBMIIC"), true},
		"URL surrounding whitespace":          {url(" https://idp.example.com/metadata\n"), url("https://idp.example.com/metadata"), true},
		"URL trailing slash":                  {url("https://idp.example.com/metadata/"), url("https://idp.example.com/metadata"), false},
		"URL path change":                     {url("https://idp.example.com/metadata"), url("https://idp.example.com/other"), false},
		"entity ID Entra issuer slash":        {url("https://sts.windows.net/tenant/"), url("https://sts.windows.net/tenant"), false},
		"entity ID URN slash":                 {url("urn:example:idp"), url("urn:example:idp/"), false},
		"SSO URL query value trailing slash":  {url("https://idp.example.com/sso?app=/"), url("https://idp.example.com/sso?app="), false},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			equal, diagnostics := test.prior.StringSemanticEquals(t.Context(), test.next)
			require.False(t, diagnostics.HasError(), diagnostics.Errors())
			assert.Equal(t, test.equal, equal)
		})
	}
}

func TestIDPConfigLockSerializesOrganization(t *testing.T) {
	t.Parallel()
	unlock := lockIDPConfig("organizations/lock01/idpConfigs/saml")
	lockIDPConfig("organizations/lock02/idpConfigs/saml")()
	acquired := make(chan struct{})
	go func() {
		lockIDPConfig("organizations/lock01/idpConfigs/saml")()
		close(acquired)
	}()
	select {
	case <-acquired:
		t.Fatal("a second lock for the same organization was acquired while the first was held")
	case <-time.After(50 * time.Millisecond):
	}
	unlock()
	<-acquired
}

func TestIDPConfigCanonicalName(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "organizations/a1b2c3/idpConfigs/saml", idpConfigName("a1b2c3"))
	organizationID, err := parseIDPConfigName("organizations/a1b2c3/idpConfigs/saml")
	require.NoError(t, err)
	assert.Equal(t, "a1b2c3", organizationID)
	_, err = parseIDPConfigName("organizations/a1b2c3/idpConfigs/other")
	require.Error(t, err)
	_, err = parseIDPConfigName("a1b2c3")
	require.Error(t, err)
}
