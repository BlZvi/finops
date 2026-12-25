mock_provider "azuread" {}
mock_provider "azurerm" {}
variables {
  tenant_id       = "10000000-0000-0000-0000-000000000001"
  subscription_id = "10000000-0000-0000-0000-000000000002"
  google_subject  = "100000000000000000001"
}
run "trust" {
  command = plan
  assert {
    condition     = azuread_application_federated_identity_credential.google.subject == var.google_subject && azuread_application_federated_identity_credential.google.issuer == "https://accounts.google.com" && one(azuread_application_federated_identity_credential.google.audiences) == "api://AzureADTokenExchange"
    error_message = "Invalid Google to Entra trust."
  }
  assert {
    condition     = azurerm_role_assignment.billing.role_definition_name == "Cost Management Reader" && azurerm_role_assignment.billing.scope == "/subscriptions/${var.subscription_id}"
    error_message = "Expected a single subscription cost reader."
  }
}
