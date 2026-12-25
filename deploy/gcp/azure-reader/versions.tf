terraform {
  required_providers {
    azuread = { source = "hashicorp/azuread", version = "= 3.6.0" }
    azurerm = { source = "hashicorp/azurerm", version = "= 4.38.0" }
  }
}

provider "azuread" {
  tenant_id = var.tenant_id
}

provider "azurerm" {
  features {}
  tenant_id                       = var.tenant_id
  subscription_id                 = var.subscription_id
  resource_provider_registrations = "none"
}
