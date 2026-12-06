terraform {
  required_providers {
    aws = { source = "hashicorp/aws", version = ">= 5.0" }
  }
}

locals {
  oidc_host = var.oidc_provider_arn == "" ? "" : replace(var.oidc_provider_arn, "/^arn:aws:iam::[0-9]+:oidc-provider\\//", "")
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

data "aws_iam_policy_document" "reader" {
  statement {
    sid = "CostAndBudgetsRead"
    actions = [
      "ce:GetCostAndUsage", "ce:GetCostForecast", "ce:GetDimensionValues", "ce:GetTags",
      "ce:GetAnomalies", "ce:GetAnomalyMonitors", "ce:GetAnomalySubscriptions",
      "budgets:ViewBudget", "sts:GetCallerIdentity",
    ]
    resources = ["*"]
  }
  statement {
    sid = "AuditRead"
    actions = [
      "ec2:DescribeInstances", "ec2:DescribeRegions", "ec2:DescribeVolumes", "ec2:DescribeAddresses",
      "ec2:DescribeNatGateways", "ec2:DescribeSnapshots", "ec2:DescribeAvailabilityZones",
      "rds:DescribeDBInstances", "rds:ListTagsForResource",
      "lambda:ListFunctions", "lambda:ListTags",
      "elasticloadbalancing:DescribeLoadBalancers", "elasticloadbalancing:DescribeTags",
      "ecs:ListClusters", "ecs:ListServices", "ecs:DescribeServices",
    ]
    resources = ["*"]
  }
  dynamic "statement" {
    for_each = var.include_organizations ? [1] : []
    content {
      sid       = "OrganizationsRead"
      actions   = ["organizations:ListAccounts", "organizations:DescribeOrganization"]
      resources = ["*"]
    }
  }
}

resource "aws_iam_role" "reader" {
  name                 = var.role_name
  assume_role_policy   = data.aws_iam_policy_document.trust.json
  max_session_duration = 3600
  tags                 = { "managed-by" = "finops-dashboard" }
}

resource "aws_iam_role_policy" "reader" {
  name   = "finops-reader"
  role   = aws_iam_role.reader.id
  policy = data.aws_iam_policy_document.reader.json
}

output "role_arn" {
  value = aws_iam_role.reader.arn
}
