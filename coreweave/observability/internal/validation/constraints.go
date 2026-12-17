package validation

import "regexp"

// Plan-time mirrors of the buf.validate constraints in
// coreweave/telemetryrelay/types/v1beta1. Keeping them here means a bad slug or
// a plain-http URL fails at plan with the offending attribute named, rather
// than at apply with an opaque server rejection. protovalidate still runs in
// each resource's ValidateConfig as the backstop.
const (
	// ForwardingEndpointRef.slug, TelemetryStreamRef.slug and
	// ForwardingPipelineRef.slug.
	SlugMinLength         = 3
	EndpointSlugMaxLength = 32
	StreamSlugMaxLength   = 32
	PipelineSlugMaxLength = 65

	// ForwardingEndpointSpec.display_name.
	DisplayNameMaxLength = 128

	// HTTPSConfig.endpoint.
	EndpointURLMaxLength = 2048

	// S3Config.uri and S3Config.region.
	S3URIMaxLength    = 2048
	S3RegionMaxLength = 64

	// ForwardingPipelineSpec.zone_slugs items.
	ZoneSlugMaxLength = 32

	// BasicAuthCredentials.username and .password.
	BasicAuthUsernameMaxLength = 255
	BasicAuthPasswordMaxLength = 1024

	// AuthHeadersCredentials.headers.
	AuthHeadersMinPairs     = 1
	AuthHeadersMaxPairs     = 20
	AuthHeaderNameMaxLength = 255

	// S3Credentials.
	S3AccessKeyIDMinLength     = 16
	S3AccessKeyIDMaxLength     = 128
	S3SecretAccessKeyMaxLength = 1024
	S3SessionTokenMaxLength    = 2048

	// TLSConfig.certificate_authority_data.
	TLSCADataMaxLength = 65536
)

var (
	SlugPattern       = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9-]+$`)
	S3AccessKeyIDPat  = regexp.MustCompile(`^[A-Z0-9]+$`)
	AuthHeaderNamePat = regexp.MustCompile("^[A-Za-z0-9!#$%&'*+.^_`|~-]+$")
	HTTPSURLPattern   = regexp.MustCompile(`^https://`)
	S3URIPattern      = regexp.MustCompile(`^s3://[a-z0-9][a-z0-9.-]*[a-z0-9](/.*)?$`)
	LowercaseZonePat  = regexp.MustCompile(`^[^A-Z]*$`)
	SlugPatternDetail = "must start with an alphanumeric character and contain only alphanumeric characters and hyphens"
)
