package testfixture

import (
	"bytes"
	"fmt"

	"github.com/coreweave/terraform-provider-coreweave/coreweave/observability/internal/model"
	"github.com/hashicorp/hcl/v2/hclwrite"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/zclconf/go-cty/cty"
)

// setCommonEndpointAttributes sets common writable attributes from ForwardingEndpointModelCore
// that are present in all endpoint types (slug, display_name).
func setCommonEndpointAttributes(body *hclwrite.Body, core model.ForwardingEndpointCore) {
	body.SetAttributeValue("slug", cty.StringVal(core.Slug.ValueString()))
	body.SetAttributeValue("display_name", cty.StringVal(core.DisplayName.ValueString()))
}
func RenderHTTPSEndpointResource(resourceName string, m *model.ForwardingEndpointHTTPS) string {
	file := hclwrite.NewEmptyFile()
	body := file.Body()

	resource := body.AppendNewBlock("resource", []string{HTTPSEndpointResourceName, resourceName})
	resourceBody := resource.Body()

	setCommonEndpointAttributes(resourceBody, m.ForwardingEndpointCore)
	resourceBody.SetAttributeValue("endpoint", cty.StringVal(m.Endpoint.ValueString()))

	if !m.Compression.IsNull() {
		resourceBody.SetAttributeValue("compression", cty.StringVal(m.Compression.ValueString()))
	}

	if !m.CredentialsVersion.IsNull() {
		resourceBody.SetAttributeValue("credentials_version", cty.NumberIntVal(m.CredentialsVersion.ValueInt64()))
	}

	if m.TLS != nil {
		resourceBody.SetAttributeValue("tls", cty.ObjectVal(map[string]cty.Value{
			"certificate_authority_data": cty.StringVal(m.TLS.CertificateAuthorityData.ValueString()),
		}))
	}

	if m.Credentials != nil {
		credsObj := make(map[string]cty.Value)
		if m.Credentials.BasicAuth != nil {
			credsObj["basic_auth"] = cty.ObjectVal(map[string]cty.Value{
				"username": cty.StringVal(m.Credentials.BasicAuth.Username.ValueString()),
				"password": cty.StringVal(m.Credentials.BasicAuth.Password.ValueString()),
			})
		}
		if m.Credentials.AuthHeaders != nil {
			headersMap := make(map[string]cty.Value)
			for key, value := range m.Credentials.AuthHeaders.Headers.Elements() {
				headersMap[key] = cty.StringVal(value.(types.String).ValueString())
			}
			credsObj["auth_headers"] = cty.ObjectVal(map[string]cty.Value{
				"headers": cty.MapVal(headersMap),
			})
		}
		resourceBody.SetAttributeValue("credentials", cty.ObjectVal(credsObj))
	}

	var buf bytes.Buffer
	if _, err := file.WriteTo(&buf); err != nil {
		panic(fmt.Sprintf("failed to write HCL: %v", err))
	}
	return buf.String()
}

func RenderS3EndpointResource(resourceName string, m *model.ForwardingEndpointS3) string {
	file := hclwrite.NewEmptyFile()
	body := file.Body()

	resource := body.AppendNewBlock("resource", []string{S3EndpointResourceName, resourceName})
	resourceBody := resource.Body()

	setCommonEndpointAttributes(resourceBody, m.ForwardingEndpointCore)
	resourceBody.SetAttributeValue("uri", cty.StringVal(m.URI.ValueString()))
	resourceBody.SetAttributeValue("region", cty.StringVal(m.Region.ValueString()))

	if !m.CredentialsVersion.IsNull() {
		resourceBody.SetAttributeValue("credentials_version", cty.NumberIntVal(m.CredentialsVersion.ValueInt64()))
	}

	if m.Credentials != nil {
		credsObj := map[string]cty.Value{
			"access_key_id":     cty.StringVal(m.Credentials.AccessKeyID.ValueString()),
			"secret_access_key": cty.StringVal(m.Credentials.SecretAccessKey.ValueString()),
		}
		if !m.Credentials.SessionToken.IsNull() {
			credsObj["session_token"] = cty.StringVal(m.Credentials.SessionToken.ValueString())
		}
		resourceBody.SetAttributeValue("credentials", cty.ObjectVal(credsObj))
	}

	var buf bytes.Buffer
	if _, err := file.WriteTo(&buf); err != nil {
		panic(fmt.Sprintf("failed to write HCL: %v", err))
	}
	return buf.String()
}

func FixtureS3Credentials() *model.S3Credentials {
	return &model.S3Credentials{
		AccessKeyID:     types.StringValue("AKIAIOSFODNN7EXAMPLE"),
		SecretAccessKey: types.StringValue("wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY"),
	}
}
