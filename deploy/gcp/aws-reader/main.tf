variable "account_id" {
  type = string
  validation {
    condition     = can(regex("^[0-9]{12}$", var.account_id))
    error_message = "Enter the 12 digit target AWS account."
  }
}

variable "google_subject" {
  type = string
  validation {
    condition     = can(regex("^[0-9]{18,24}$", var.google_subject))
    error_message = "Use the numeric unique ID of the runtime service account."
  }
}

locals {
  role_name = "FinOpsBillingReader"
  audience  = "arn:aws:iam::${var.account_id}:role/${local.role_name}"
}

# Google is a built-in OIDC provider in AWS. For a service-account ID
# token, AWS maps azp to :aud and the requested audience to :oaud.
resource "aws_iam_role" "billing" {
  name = local.role_name
  assume_role_policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect    = "Allow"
      Principal = { Federated = "accounts.google.com" }
      Action    = "sts:AssumeRoleWithWebIdentity"
      Condition = {
        StringEquals = {
          "accounts.google.com:sub"  = var.google_subject
          "accounts.google.com:aud"  = var.google_subject
          "accounts.google.com:oaud" = local.audience
        }
      }
    }]
  })
}

resource "aws_iam_role_policy" "billing" {
  name = "billing-read"
  role = aws_iam_role.billing.id
  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect   = "Allow"
      Action   = ["ce:GetCostAndUsage"]
      Resource = "*"
    }]
  })
}

output "role_arn" {
  value = aws_iam_role.billing.arn
}
