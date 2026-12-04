package iam

import (
	"bytes"
	"context"
	"encoding/pem"
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

var (
	_ basetypes.StringTypable                    = samlCertificateType{}
	_ basetypes.StringValuableWithSemanticEquals = samlCertificateValue{}
	_ basetypes.StringTypable                    = samlURLType{}
	_ basetypes.StringValuableWithSemanticEquals = samlURLValue{}
)

// stringNormalizer defines which differences in a user-supplied string the
// Directory API may normalize away without changing its meaning.
type stringNormalizer interface {
	normalize(string) string
}

type certificateNormalizer struct{}

// normalize compares PEM by its decoded blocks, so line endings, indentation,
// blank lines, and base64 line wrapping are ignored. Values that are not
// entirely PEM are compared ignoring all whitespace.
func (certificateNormalizer) normalize(value string) string {
	lines := strings.Split(strings.ReplaceAll(value, "\r\n", "\n"), "\n")
	kept := lines[:0]
	for _, line := range lines {
		if line = strings.TrimSpace(line); line != "" {
			kept = append(kept, line)
		}
	}
	if canonical, ok := canonicalPEM(strings.Join(kept, "\n")); ok {
		return canonical
	}
	return strings.Join(strings.Fields(value), "")
}

// canonicalPEM re-encodes value only if it consists solely of valid PEM
// blocks. pem.Decode silently skips surrounding text and blocks it cannot
// parse, so every BEGIN marker must yield a decoded block.
func canonicalPEM(value string) (string, bool) {
	const begin = "-----BEGIN "
	rest := []byte(value)
	var canonical bytes.Buffer
	blocks := 0
	for len(rest) > 0 {
		if !bytes.HasPrefix(rest, []byte(begin)) {
			return "", false
		}
		var block *pem.Block
		block, rest = pem.Decode(rest)
		if block == nil {
			return "", false
		}
		blocks++
		canonical.Write(pem.EncodeToMemory(block))
		rest = bytes.TrimSpace(rest)
	}
	return canonical.String(), blocks > 0 && blocks == strings.Count(value, begin)
}

// urlNormalizer ignores only surrounding whitespace because a trailing slash
// or letter case can be significant in SAML entity IDs and URLs.
type urlNormalizer struct{}

func (urlNormalizer) normalize(value string) string {
	return strings.TrimSpace(value)
}

type (
	samlCertificateType  = normalizedStringType[certificateNormalizer]
	samlCertificateValue = normalizedStringValue[certificateNormalizer]
	samlURLType          = normalizedStringType[urlNormalizer]
	samlURLValue         = normalizedStringValue[urlNormalizer]
)

type normalizedStringType[N stringNormalizer] struct {
	basetypes.StringType
}

func (t normalizedStringType[N]) Equal(o attr.Type) bool {
	other, ok := o.(normalizedStringType[N])
	return ok && t.StringType.Equal(other.StringType)
}

func (t normalizedStringType[N]) String() string {
	var normalizer N
	return fmt.Sprintf("normalizedStringType[%T]", normalizer)
}

func (t normalizedStringType[N]) ValueFromString(_ context.Context, in basetypes.StringValue) (basetypes.StringValuable, diag.Diagnostics) {
	return normalizedStringValue[N]{StringValue: in}, nil
}

func (t normalizedStringType[N]) ValueFromTerraform(ctx context.Context, in tftypes.Value) (attr.Value, error) {
	value, err := t.StringType.ValueFromTerraform(ctx, in)
	if err != nil {
		return nil, err
	}
	stringValue, ok := value.(basetypes.StringValue)
	if !ok {
		return nil, fmt.Errorf("unexpected value type %T", value)
	}
	return normalizedStringValue[N]{StringValue: stringValue}, nil
}

func (t normalizedStringType[N]) ValueType(context.Context) attr.Value {
	return normalizedStringValue[N]{}
}

type normalizedStringValue[N stringNormalizer] struct {
	basetypes.StringValue
}

func normalizedString[N stringNormalizer](value string) normalizedStringValue[N] {
	return normalizedStringValue[N]{StringValue: basetypes.NewStringValue(value)}
}

func normalizedStringNull[N stringNormalizer]() normalizedStringValue[N] {
	return normalizedStringValue[N]{StringValue: basetypes.NewStringNull()}
}

func optionalNormalizedString[N stringNormalizer](value string) normalizedStringValue[N] {
	if value == "" {
		return normalizedStringNull[N]()
	}
	return normalizedString[N](value)
}

func (v normalizedStringValue[N]) Equal(o attr.Value) bool {
	other, ok := o.(normalizedStringValue[N])
	return ok && v.StringValue.Equal(other.StringValue)
}

func (v normalizedStringValue[N]) Type(context.Context) attr.Type {
	return normalizedStringType[N]{}
}

func (v normalizedStringValue[N]) StringSemanticEquals(_ context.Context, newValuable basetypes.StringValuable) (bool, diag.Diagnostics) {
	var diags diag.Diagnostics
	newValue, ok := newValuable.(normalizedStringValue[N])
	if !ok {
		diags.AddError("Semantic Equality Check Error", fmt.Sprintf("Expected value type %T, got %T.", v, newValuable))
		return false, diags
	}
	var normalizer N
	return normalizer.normalize(v.ValueString()) == normalizer.normalize(newValue.ValueString()), diags
}
