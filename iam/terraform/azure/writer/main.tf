terraform {
  required_providers {
    azurerm = { source = "hashicorp/azurerm", version = ">= 3.100" }
    azuread = { source = "hashicorp/azuread", version = ">= 2.47" }
  }
}

resource "azurerm_role_definition" "writer" {
  name        = "FinOps Writer"
  scope       = var.scope
  description = "Create/update/delete budgets and anomaly alerts for finops-dashboard."
  permissions {
    actions = [
      "Microsoft.Consumption/budgets/read",
      "Microsoft.Consumption/budgets/write",
      "Microsoft.Consumption/budgets/delete",
      "Microsoft.CostManagement/scheduledActions/read",
      "Microsoft.CostManagement/scheduledActions/write",
      "Microsoft.CostManagement/scheduledActions/delete",
      "Microsoft.CostManagement/views/read",
      "Microsoft.Resources/subscriptions/read",
    ]
    not_actions = []
  }
  assignable_scopes = [var.scope]
}

resource "azurerm_role_assignment" "writer" {
  count              = local.assignee == "" ? 0 : 1
  scope              = var.scope
  role_definition_id = azurerm_role_definition.writer.role_definition_resource_id
  principal_id       = local.assignee
}

# Report upload: data-plane role on the single container only.
resource "azurerm_role_assignment" "report_upload" {
  count                = local.assignee != "" && var.report_container_id != "" ? 1 : 0
  scope                = var.report_container_id
  role_definition_name = "Storage Blob Data Contributor"
  principal_id         = local.assignee
}

resource "azuread_application" "app" {
  count        = var.principal_id == "" && var.create_application ? 1 : 0
  display_name = "finops-writer"
}

resource "azuread_service_principal" "sp" {
  count     = var.principal_id == "" && var.create_application ? 1 : 0
  client_id = azuread_application.app[0].client_id
}

resource "azuread_application_federated_identity_credential" "fic" {
  count          = var.principal_id == "" && var.create_application && var.federated_issuer != "" ? 1 : 0
  application_id = azuread_application.app[0].id
  display_name   = "finops-writer"
  issuer         = var.federated_issuer
  subject        = var.federated_subject
  audiences      = [var.federated_audience]
}

locals {
  assignee = var.principal_id != "" ? var.principal_id : (length(azuread_service_principal.sp) > 0 ? azuread_service_principal.sp[0].object_id : "")
}

output "role_definition_id" {
  value = azurerm_role_definition.writer.role_definition_resource_id
}
output "client_id" {
  value = length(azuread_application.app) > 0 ? azuread_application.app[0].client_id : null
}
