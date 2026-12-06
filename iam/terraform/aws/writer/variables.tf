variable "trusted_principal_arns" {
  type        = list(string)
  description = "ARNs of the platform principals allowed to assume the role."
}
variable "external_id" {
  type = string
}
variable "role_name" {
  type    = string
  default = "FinOpsWriter"
}
variable "report_bucket" {
  type        = string
  default     = ""
  description = "Bucket for report_export uploads; s3:PutObject is limited to finops/* in it."
}
variable "principal_org_id" {
  type    = string
  default = ""
}
variable "oidc_provider_arn" {
  type    = string
  default = ""
}
variable "oidc_subject" {
  type    = string
  default = ""
}
