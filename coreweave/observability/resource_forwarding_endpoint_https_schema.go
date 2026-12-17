package observability

import (
	"github.com/coreweave/terraform-provider-coreweave/coreweave/observability/internal/validation"
	"github.com/hashicorp/terraform-plugin-framework-validators/mapvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// basicAuthAttribute returns a reusable HTTP Basic authentication schema.
func basicAuthAttribute() schema.SingleNestedAttribute {
	return schema.SingleNestedAttribute{
		MarkdownDescription: "HTTP Basic authentication credentials.",
		Optional:            true,
		Attributes: map[string]schema.Attribute{
			"username": schema.StringAttribute{
				MarkdownDescription: "Username for HTTP Basic authentication.",
				Required:            true,
				Sensitive:           true,
				WriteOnly:           true,
				Validators: []validator.String{
					stringvalidator.LengthBetween(1, validation.BasicAuthUsernameMaxLength),
				},
			},
			"password": schema.StringAttribute{
				MarkdownDescription: "Password for HTTP Basic authentication.",
				Required:            true,
				Sensitive:           true,
				WriteOnly:           true,
				Validators: []validator.String{
					stringvalidator.LengthBetween(1, validation.BasicAuthPasswordMaxLength),
				},
			},
		},
	}
}

// authHeadersAttribute returns a reusable custom HTTP headers authentication schema.
func authHeadersAttribute() schema.SingleNestedAttribute {
	return schema.SingleNestedAttribute{
		MarkdownDescription: "Custom HTTP headers for authentication.",
		Optional:            true,
		Attributes: map[string]schema.Attribute{
			"headers": schema.MapAttribute{
				MarkdownDescription: "Map of HTTP header names to values for authentication. " +
					"1 to 20 entries. Names must be unique ignoring case, since HTTP field names " +
					"are case-insensitive and the endpoint would receive the header twice. " +
					"`Host`, `Content-Length`, `Content-Type`, `Content-Encoding`, `Connection` and " +
					"`Transfer-Encoding` are set by the forwarder and cannot be overridden. " +
					"Neither names nor values may " +
					"contain a comma or `${`, and values cannot begin or end with whitespace.",
				Required:    true,
				Sensitive:   true,
				WriteOnly:   true,
				ElementType: types.StringType,
				Validators: []validator.Map{
					mapvalidator.SizeBetween(validation.AuthHeadersMinPairs, validation.AuthHeadersMaxPairs),
					mapvalidator.KeysAre(
						stringvalidator.LengthBetween(1, validation.AuthHeaderNameMaxLength),
						stringvalidator.RegexMatches(validation.AuthHeaderNamePat, "must be a valid HTTP header name"),
					),
				},
			},
		},
	}
}

func tlsConfigAttribute() schema.SingleNestedAttribute {
	return schema.SingleNestedAttribute{
		MarkdownDescription: "Configuration for TLS connections.",
		Attributes: map[string]schema.Attribute{
			"certificate_authority_data": schema.StringAttribute{
				MarkdownDescription: "Base64 encoded CA certificate data.",
				Required:            true,
				Validators: []validator.String{
					stringvalidator.LengthBetween(1, validation.TLSCADataMaxLength),
				},
			},
		},
		Optional: true,
	}
}
