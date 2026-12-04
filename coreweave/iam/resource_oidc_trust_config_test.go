package iam

import (
	"testing"

	directoryv1alpha "buf.build/gen/go/coreweave/directory/protocolbuffers/go/coreweave/directory/v1alpha"
	"github.com/hashicorp/terraform-plugin-framework/path"
	frameworkresource "github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
)

func TestOIDCTrustConfigSchema(t *testing.T) {
	t.Parallel()
	response := &frameworkresource.SchemaResponse{}
	NewOIDCTrustConfigResource().Schema(t.Context(), frameworkresource.SchemaRequest{}, response)
	require.False(t, response.Diagnostics.HasError(), response.Diagnostics.Errors())
	diagnostics := response.Schema.ValidateImplementation(t.Context())
	require.False(t, diagnostics.HasError(), diagnostics.Errors())

	for _, attribute := range []string{"id", "organization_id", "service_account_id", "cel", "workload_federation_oidc_config_id"} {
		assert.True(t, response.Schema.Attributes[attribute].IsRequired(), attribute)
	}
	for _, attribute := range []string{"name", "uid", "created_at", "updated_at"} {
		assert.True(t, response.Schema.Attributes[attribute].IsComputed(), attribute)
	}
	assert.True(t, response.Schema.Attributes["description"].IsOptional())
}

func TestOIDCTrustConfigMetadataUsesIAMNamespace(t *testing.T) {
	t.Parallel()
	response := &frameworkresource.MetadataResponse{}
	NewOIDCTrustConfigResource().Metadata(t.Context(), frameworkresource.MetadataRequest{ProviderTypeName: "coreweave"}, response)
	assert.Equal(t, "coreweave_iam_service_account_oidc_trust_config", response.TypeName)
}

func TestOIDCTrustConfigCreateRequest(t *testing.T) {
	t.Parallel()
	model := OIDCTrustConfigResourceModel{
		ID: types.StringValue("main-repo"), OrganizationID: types.StringValue("a1b2c3"), ServiceAccountID: types.StringValue("ci-agent"),
		Description: types.StringValue("main branch"), CEL: types.StringValue(`token.ref == "refs/heads/main"`),
		WorkloadFederationOIDCConfigID: types.StringValue("8d39f431-715c-4c6c-916a-849292f97920"),
	}
	request := model.createRequest()
	assert.Equal(t, "organizations/a1b2c3/serviceAccounts/ci-agent", request.GetParent())
	assert.Equal(t, "main-repo", request.GetServiceAccountOidcTrustConfigId())
	config := request.GetServiceAccountOidcTrustConfig()
	require.NotNil(t, config)
	assert.Equal(t, model.CEL.ValueString(), config.GetCel())
	assert.Equal(t, model.WorkloadFederationOIDCConfigID.ValueString(), config.GetWorkloadFederationOidcConfigUid())
	assert.True(t, config.HasDescription())
}

func TestOIDCTrustConfigSetFromProto(t *testing.T) {
	t.Parallel()
	config := &directoryv1alpha.ServiceAccountOidcTrustConfig{
		Name: "organizations/a1b2c3/serviceAccounts/ci-agent/oidcTrustConfigs/main-repo",
		Uid:  proto.String("e3bb1892-f89e-4258-9495-427ed5ace8c7"), Cel: proto.String("true"),
		WorkloadFederationOidcConfigUid: proto.String("8d39f431-715c-4c6c-916a-849292f97920"),
	}
	var model OIDCTrustConfigResourceModel
	require.NoError(t, model.setFromProto(config))
	assert.Equal(t, "a1b2c3", model.OrganizationID.ValueString())
	assert.Equal(t, "ci-agent", model.ServiceAccountID.ValueString())
	assert.Equal(t, "main-repo", model.ID.ValueString())
	assert.Equal(t, "", model.Description.ValueString())
	assert.Equal(t, "true", model.CEL.ValueString())
}

func TestOIDCTrustConfigSetFromProtoPreservesEquivalentCELFormatting(t *testing.T) {
	t.Parallel()
	configuredCEL := "\n  token.sub == \"user@example.com\"\n"
	model := OIDCTrustConfigResourceModel{CEL: types.StringValue(configuredCEL)}
	config := &directoryv1alpha.ServiceAccountOidcTrustConfig{
		Name:                            "organizations/a1b2c3/serviceAccounts/ci-agent/oidcTrustConfigs/main-repo",
		Uid:                             proto.String("e3bb1892-f89e-4258-9495-427ed5ace8c7"),
		Cel:                             proto.String(`token.sub == "user@example.com"`),
		WorkloadFederationOidcConfigUid: proto.String("8d39f431-715c-4c6c-916a-849292f97920"),
	}

	require.NoError(t, model.setFromProto(config))
	assert.Equal(t, configuredCEL, model.CEL.ValueString())

	config.SetCel(`token.sub == "different@example.com"`)
	require.NoError(t, model.setFromProto(config))
	assert.Equal(t, `token.sub == "different@example.com"`, model.CEL.ValueString())
}

func TestOIDCTrustConfigSetFromProtoPreservesUnicodeWhitespacePadding(t *testing.T) {
	t.Parallel()
	for name, configured := range map[string]string{
		"NBSP":             "true\u00a0",
		"vertical tab":     "\vtrue",
		"next line":        "true\u0085",
		"ideographic":      "\u3000true\u3000",
		"mixed whitespace": " \n\u00a0true\t\u2003",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			model := OIDCTrustConfigResourceModel{CEL: types.StringValue(configured)}
			config := &directoryv1alpha.ServiceAccountOidcTrustConfig{
				Name:                            "organizations/a1b2c3/serviceAccounts/ci-agent/oidcTrustConfigs/main-repo",
				Uid:                             proto.String("e3bb1892-f89e-4258-9495-427ed5ace8c7"),
				Cel:                             proto.String("true"),
				WorkloadFederationOidcConfigUid: proto.String("8d39f431-715c-4c6c-916a-849292f97920"),
			}

			require.NoError(t, model.setFromProto(config))
			assert.Equal(t, configured, model.CEL.ValueString())
		})
	}
}

func TestOIDCTrustConfigSetFromProtoAdoptsEmptyRemoteCEL(t *testing.T) {
	t.Parallel()
	for name, cel := range map[string]*string{"empty": proto.String(""), "omitted": nil} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			model := OIDCTrustConfigResourceModel{CEL: types.StringValue("\n ")}
			config := &directoryv1alpha.ServiceAccountOidcTrustConfig{
				Name:                            "organizations/a1b2c3/serviceAccounts/ci-agent/oidcTrustConfigs/main-repo",
				Uid:                             proto.String("e3bb1892-f89e-4258-9495-427ed5ace8c7"),
				Cel:                             cel,
				WorkloadFederationOidcConfigUid: proto.String("8d39f431-715c-4c6c-916a-849292f97920"),
			}

			require.NoError(t, model.setFromProto(config))
			assert.Equal(t, "", model.CEL.ValueString())
		})
	}
}

func TestOIDCTrustConfigNotBlankValidator(t *testing.T) {
	t.Parallel()
	tests := map[string]struct {
		value     types.String
		wantError bool
	}{
		"newline":              {value: types.StringValue("\n"), wantError: true},
		"spaces":               {value: types.StringValue("   "), wantError: true},
		"NBSP":                 {value: types.StringValue("\u00a0"), wantError: true},
		"vertical tab":         {value: types.StringValue("\v"), wantError: true},
		"em space":             {value: types.StringValue("\u2003"), wantError: true},
		"mixed whitespace":     {value: types.StringValue(" \n\u00a0\t "), wantError: true},
		"padded expression":    {value: types.StringValue("\n\u00a0true\n"), wantError: false},
		"empty left to length": {value: types.StringValue(""), wantError: false},
		"null":                 {value: types.StringNull(), wantError: false},
		"unknown":              {value: types.StringUnknown(), wantError: false},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			response := &validator.StringResponse{}
			notBlankValidator{}.ValidateString(t.Context(), validator.StringRequest{Path: path.Root("cel"), ConfigValue: test.value}, response)
			assert.Equal(t, test.wantError, response.Diagnostics.HasError())
		})
	}
}

func TestOIDCTrustConfigFillUnknownFromProtoPreservesPlannedValues(t *testing.T) {
	t.Parallel()
	model := OIDCTrustConfigResourceModel{
		ID:                             types.StringValue("main-repo"),
		OrganizationID:                 types.StringValue("a1b2c3"),
		ServiceAccountID:               types.StringValue("ci-agent"),
		Name:                           types.StringValue("organizations/a1b2c3/serviceAccounts/ci-agent/oidcTrustConfigs/main-repo"),
		UID:                            types.StringValue("e3bb1892-f89e-4258-9495-427ed5ace8c7"),
		Description:                    types.StringValue("planned description"),
		CEL:                            types.StringValue("token.repository == 'planned/repo'"),
		WorkloadFederationOIDCConfigID: types.StringValue("8d39f431-715c-4c6c-916a-849292f97920"),
		CreatedAt:                      types.StringUnknown(),
		UpdatedAt:                      types.StringUnknown(),
	}
	remote := &directoryv1alpha.ServiceAccountOidcTrustConfig{
		Name:                            "organizations/a1b2c3/serviceAccounts/ci-agent/oidcTrustConfigs/main-repo",
		Uid:                             proto.String("e3bb1892-f89e-4258-9495-427ed5ace8c7"),
		Description:                     proto.String("remote drift"),
		Cel:                             proto.String("token.repository == 'remote/repo'"),
		WorkloadFederationOidcConfigUid: proto.String("74931f1b-b5cc-48d4-9a97-24073d43fd82"),
	}

	require.NoError(t, model.fillUnknownFromProto(remote))
	assert.Equal(t, "planned description", model.Description.ValueString())
	assert.Equal(t, "token.repository == 'planned/repo'", model.CEL.ValueString())
	assert.Equal(t, "8d39f431-715c-4c6c-916a-849292f97920", model.WorkloadFederationOIDCConfigID.ValueString())
	assert.True(t, model.CreatedAt.IsNull())
	assert.True(t, model.UpdatedAt.IsNull())
}

func TestOIDCTrustConfigCanonicalNameParsing(t *testing.T) {
	t.Parallel()
	organizationID, serviceAccountID, configID, err := parseOIDCTrustConfigName("organizations/a1b2c3/serviceAccounts/ci-agent/oidcTrustConfigs/main-repo")
	require.NoError(t, err)
	assert.Equal(t, "a1b2c3", organizationID)
	assert.Equal(t, "ci-agent", serviceAccountID)
	assert.Equal(t, "main-repo", configID)
	invalidOrganizationID, invalidServiceAccountID, invalidConfigID, err := parseOIDCTrustConfigName("main-repo")
	require.Error(t, err)
	assert.Empty(t, invalidOrganizationID)
	assert.Empty(t, invalidServiceAccountID)
	assert.Empty(t, invalidConfigID)
}
