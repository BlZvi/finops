variable "scope" {
  type        = string
  description = "Assignment/definition scope: /subscriptions/<id> or /providers/Microsoft.Management/managementGroups/<id>."
}
variable "principal_id" {
  type        = string
  default     = ""
  description = "Existing service principal/managed identity object ID to assign the role to. Leave empty to create an app registration."
}
variable "create_application" {
  type        = bool
  default     = false
  description = "Create an azuread_application + service principal (used when principal_id is empty)."
}
variable "federated_issuer" {
  type        = string
  default     = ""
  description = "OIDC issuer for a federated identity credential (secretless workload identity)."
}
variable "federated_subject" {
  type        = string
  default     = ""
}
variable "federated_audience" {
  type    = string
  default = "api://AzureADTokenExchange"
}
variable "report_container_id" {
  type        = string
  default     = ""
  description = "Resource ID of the blob container for report_export; gets Storage Blob Data Contributor (container scope only)."
}
