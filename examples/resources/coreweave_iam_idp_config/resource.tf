data "coreweave_caller_identity" "current" {}

resource "coreweave_iam_idp_config" "main" {
  organization_id = data.coreweave_caller_identity.current.organization_id
  active          = true

  saml = {
    metadata_url            = "https://idp.example.com/saml/metadata"
    want_assertion_signed   = true
    saml_group_sync_enabled = true
  }
}

# Configure these values in the SAML application of your identity provider.
output "saml_acs_url" {
  value = coreweave_iam_idp_config.main.saml_service_provider.acs_url
}

output "saml_sp_entity_id" {
  value = coreweave_iam_idp_config.main.saml_service_provider.sp_entity_id
}
