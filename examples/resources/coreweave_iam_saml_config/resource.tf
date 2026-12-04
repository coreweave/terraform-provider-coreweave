data "coreweave_caller_identity" "current" {}

resource "coreweave_iam_saml_config" "main" {
  organization_id = data.coreweave_caller_identity.current.organization_id
  active          = true
  metadata_url    = "https://idp.example.com/saml/metadata"

  want_assertion_signed   = true
  saml_group_sync_enabled = true
}
