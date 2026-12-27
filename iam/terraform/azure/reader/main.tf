terraform {
  required_providers {
    azurerm = { source = "hashicorp/azurerm", version = ">= 3.100" }
    azuread = { source = "hashicorp/azuread", version = ">= 2.47" }
  }
}

resource "azurerm_role_definition" "reader" {
  name        = "FinOps Reader"
  scope       = var.scope
  description = "Read costs, budgets and subscriptions for finops-dashboard."
  permissions {
    actions = [
      "Microsoft.CostManagement/query/action",
      "Microsoft.CostManagement/query/read",
      "Microsoft.CostManagement/forecast/read",
      "Microsoft.CostManagement/dimensions/read",
      "Microsoft.CostManagement/alerts/read",
      "Microsoft.Consumption/budgets/read",
      "Microsoft.Resources/subscriptions/read",
      "Microsoft.Resources/subscriptions/resourceGroups/read",
      "Microsoft.Management/managementGroups/read",
      "Microsoft.Management/managementGroups/descendants/read",
      "Microsoft.Compute/virtualMachines/read",
      "Microsoft.Compute/virtualMachines/instanceView/read",
      "Microsoft.Compute/disks/read",
      "Microsoft.Network/publicIPAddresses/read",
    ]
    not_actions = []
  }
  assignable_scopes = [var.scope]
}

resource "azurerm_role_assignment" "reader" {
  count              = local.assignee == "" ? 0 : 1
  scope              = var.scope
  role_definition_id = azurerm_role_definition.reader.role_definition_resource_id
  principal_id       = local.assignee
}

resource "azuread_application" "app" {
  count        = var.principal_id == "" && var.create_application ? 1 : 0
  display_name = "finops-reader"
}

resource "azuread_service_principal" "sp" {
  count     = var.principal_id == "" && var.create_application ? 1 : 0
  client_id = azuread_application.app[0].client_id
}

resource "azuread_application_federated_identity_credential" "fic" {
  count          = var.principal_id == "" && var.create_application && var.federated_issuer != "" ? 1 : 0
  application_id = azuread_application.app[0].id
  display_name   = "finops-reader"
  issuer         = var.federated_issuer
  subject        = var.federated_subject
  audiences      = [var.federated_audience]
}

locals {
  assignee = var.principal_id != "" ? var.principal_id : (length(azuread_service_principal.sp) > 0 ? azuread_service_principal.sp[0].object_id : "")
}

output "role_definition_id" {
  value = azurerm_role_definition.reader.role_definition_resource_id
}
output "client_id" {
  value = length(azuread_application.app) > 0 ? azuread_application.app[0].client_id : null
}
