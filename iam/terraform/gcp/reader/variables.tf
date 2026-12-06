variable "project_id" {
  type        = string
  description = "Project that hosts the service account (and the project-level custom role when org_id is empty)."
}
variable "org_id" {
  type        = string
  default     = ""
  description = "Organization ID; when set the custom role is organization-level."
}
variable "service_account_id" {
  type    = string
  default = "finops-reader"
}
variable "wif_enabled" {
  type        = bool
  default     = false
  description = "Create a workload identity pool + provider so an external workload can impersonate the service account."
}
variable "wif_pool_id" {
  type    = string
  default = "finops"
}
variable "wif_aws_account_id" {
  type        = string
  default     = ""
  description = "AWS account of the platform (AWS provider)."
}
variable "wif_oidc_issuer" {
  type        = string
  default     = ""
  description = "OIDC issuer URI (used when wif_aws_account_id is empty)."
}
variable "wif_member_attribute" {
  type        = string
  default     = ""
  description = "Principal attribute value allowed to impersonate, e.g. the platform AWS role name or OIDC subject."
}
variable "billing_dataset_project" {
  type        = string
  description = "Project holding the Cloud Billing BigQuery export dataset."
}
variable "billing_dataset_id" {
  type        = string
  description = "Dataset ID of the billing export."
}
variable "job_project" {
  type        = string
  default     = ""
  description = "Project where BigQuery jobs run (defaults to project_id)."
}
