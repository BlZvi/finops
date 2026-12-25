variable "subscription_id" { type = string }
variable "tenant_id" { type = string }
variable "google_subject" {
  type = string
  validation {
    condition     = can(regex("^[0-9]{18,24}$", var.google_subject))
    error_message = "Use the numeric unique ID of the runtime service account."
  }
}

resource "azuread_application" "billing" {
  display_name = "finops-billing-${var.subscription_id}"
}

resource "azuread_service_principal" "billing" {
  client_id = azuread_application.billing.client_id
}

resource "azuread_application_federated_identity_credential" "google" {
  application_id = azuread_application.billing.id
  display_name   = "finops-cloud-run"
  issuer         = "https://accounts.google.com"
  subject        = var.google_subject
  audiences      = ["api://AzureADTokenExchange"]
}

resource "azurerm_role_assignment" "billing" {
  scope                = "/subscriptions/${var.subscription_id}"
  role_definition_name = "Cost Management Reader"
  principal_id         = azuread_service_principal.billing.object_id
  principal_type       = "ServicePrincipal"
}

output "client_id" {
  value = azuread_application.billing.client_id
}
