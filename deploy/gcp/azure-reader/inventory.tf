variable "inventory" {
  type        = bool
  default     = false
  description = "Grant the optional VM and disk inventory reads on this subscription."
}
variable "unused_ips" {
  type        = bool
  default     = false
  description = "Include public IP reads in the optional inventory role."
}

resource "azurerm_role_definition" "inventory" {
  count = var.inventory ? 1 : 0
  name  = "FinOps inventory ${var.subscription_id}"
  scope = "/subscriptions/${var.subscription_id}"
  permissions {
    actions = concat([
      "Microsoft.Compute/virtualMachines/read",
      "Microsoft.Compute/disks/read",
    ], var.unused_ips ? ["Microsoft.Network/publicIPAddresses/read"] : [])
  }
  assignable_scopes = ["/subscriptions/${var.subscription_id}"]
}

resource "azurerm_role_assignment" "inventory" {
  count              = var.inventory ? 1 : 0
  scope              = "/subscriptions/${var.subscription_id}"
  role_definition_id = azurerm_role_definition.inventory[0].role_definition_resource_id
  principal_id       = azuread_service_principal.billing.object_id
  principal_type     = "ServicePrincipal"
}
