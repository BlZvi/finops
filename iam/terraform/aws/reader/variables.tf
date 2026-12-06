variable "trusted_principal_arns" {
  type        = list(string)
  description = "ARNs of the platform principals allowed to assume the role."
}
variable "external_id" {
  type        = string
  description = "sts:ExternalId required on AssumeRole."
}
variable "role_name" {
  type    = string
  default = "FinOpsReader"
}
variable "include_organizations" {
  type        = bool
  default     = false
  description = "Add organizations:ListAccounts/DescribeOrganization (management account only)."
}
variable "principal_org_id" {
  type        = string
  default     = ""
  description = "Optional aws:PrincipalOrgID condition."
}
variable "oidc_provider_arn" {
  type        = string
  default     = ""
  description = "Optional IRSA/OIDC provider ARN; adds an AssumeRoleWithWebIdentity trust."
}
variable "oidc_subject" {
  type        = string
  default     = ""
  description = "Value of <oidc>:sub allowed (e.g. system:serviceaccount:finops:finops)."
}
