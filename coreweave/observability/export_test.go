package observability

// Unexported identifiers the external test package needs.
var (
	DeletePipelineAndWait      = deletePipelineAndWait
	DeleteEndpointAndWait      = deleteEndpointAndWait
	CredentialAction           = credentialAction
	CarriesCredentialPayload   = carriesCredentialPayload
	ValidateCredentialsVersion = validateCredentialsVersion
)

type CredentialStatus = credentialStatus
