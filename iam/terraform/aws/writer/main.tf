terraform {
  required_providers {
    aws = { source = "hashicorp/aws", version = ">= 5.0" }
  }
}

data "aws_caller_identity" "current" {}

locals {
  oidc_host = var.oidc_provider_arn == "" ? "" : replace(var.oidc_provider_arn, "/^arn:aws:iam::[0-9]+:oidc-provider\\//", "")
  tag_key   = "managed-by"
  tag_value = "finops-dashboard"
}

data "aws_iam_policy_document" "trust" {
  statement {
    actions = ["sts:AssumeRole"]
    principals {
      type        = "AWS"
      identifiers = var.trusted_principal_arns
    }
    condition {
      test     = "StringEquals"
      variable = "sts:ExternalId"
      values   = [var.external_id]
    }
    dynamic "condition" {
      for_each = var.principal_org_id == "" ? [] : [1]
      content {
        test     = "StringEquals"
        variable = "aws:PrincipalOrgID"
        values   = [var.principal_org_id]
      }
    }
  }
  dynamic "statement" {
    for_each = var.oidc_provider_arn == "" ? [] : [1]
    content {
      actions = ["sts:AssumeRoleWithWebIdentity"]
      principals {
        type        = "Federated"
        identifiers = [var.oidc_provider_arn]
      }
      condition {
        test     = "StringEquals"
        variable = "${local.oidc_host}:sub"
        values   = [var.oidc_subject]
      }
    }
  }
}

data "aws_iam_policy_document" "writer" {
  statement {
    sid       = "BudgetsFinopsOnly"
    actions   = ["budgets:ViewBudget", "budgets:ModifyBudget"]
    resources = ["arn:aws:budgets::${data.aws_caller_identity.current.account_id}:budget/finops-*"]
  }
  statement {
    sid       = "AnomalyCreateTagged"
    actions   = ["ce:CreateAnomalyMonitor", "ce:CreateAnomalySubscription", "ce:TagResource"]
    resources = ["*"]
    condition {
      test     = "StringEquals"
      variable = "aws:RequestTag/${local.tag_key}"
      values   = [local.tag_value]
    }
  }
  statement {
    sid = "AnomalyManageTagged"
    actions = [
      "ce:UpdateAnomalyMonitor", "ce:UpdateAnomalySubscription",
      "ce:DeleteAnomalyMonitor", "ce:DeleteAnomalySubscription",
    ]
    resources = ["*"]
    condition {
      test     = "StringEquals"
      variable = "aws:ResourceTag/${local.tag_key}"
      values   = [local.tag_value]
    }
  }
  statement {
    sid       = "AnomalyList"
    actions   = ["ce:GetAnomalyMonitors", "ce:GetAnomalySubscriptions", "sts:GetCallerIdentity"]
    resources = ["*"]
  }
  dynamic "statement" {
    for_each = var.report_bucket == "" ? [] : [1]
    content {
      sid       = "ReportUpload"
      actions   = ["s3:PutObject"]
      resources = ["arn:aws:s3:::${var.report_bucket}/finops/*"]
    }
  }
}

resource "aws_iam_role" "writer" {
  name                 = var.role_name
  assume_role_policy   = data.aws_iam_policy_document.trust.json
  max_session_duration = 3600
  tags                 = { "managed-by" = "finops-dashboard" }
}

resource "aws_iam_role_policy" "writer" {
  name   = "finops-writer"
  role   = aws_iam_role.writer.id
  policy = data.aws_iam_policy_document.writer.json
}

output "role_arn" {
  value = aws_iam_role.writer.arn
}
