terraform {
  required_providers {
    google = { source = "hashicorp/google", version = ">= 5.0" }
  }
}

locals {
  billing_permissions = [
    "billing.budgets.create",
    "billing.budgets.update",
    "billing.budgets.delete",
    "billing.budgets.get",
    "billing.budgets.list",
    "billing.accounts.get",
  ]
  project_permissions = [
    "billing.resourcebudgets.read",
    "billing.resourcebudgets.write",
    "resourcemanager.projects.get",
  ]
  permissions = concat(local.billing_permissions, local.project_permissions)
}

resource "google_organization_iam_custom_role" "writer" {
  count       = var.org_id != "" ? 1 : 0
  org_id      = var.org_id
  role_id     = "finopsWriter"
  title       = "FinOps Writer"
  permissions = local.permissions
}

resource "google_project_iam_custom_role" "writer" {
  count       = var.org_id == "" ? 1 : 0
  project     = var.project_id
  role_id     = "finopsWriter"
  title       = "FinOps Writer"
  permissions = local.permissions
}

resource "google_service_account" "sa" {
  project      = var.project_id
  account_id   = var.service_account_id
  display_name = "FinOps writer"
}

locals {
  role_id = var.org_id != "" ? google_organization_iam_custom_role.writer[0].id : google_project_iam_custom_role.writer[0].id
}

# Single-project budgets (billing.resourcebudgets.*) are granted on the project.
resource "google_project_iam_member" "writer" {
  project = var.project_id
  role    = local.role_id
  member  = "serviceAccount:${google_service_account.sa.email}"
}

# Account-wide budgets: billing.budgets.* bound on the billing account.
resource "google_billing_account_iam_member" "writer" {
  count              = var.billing_account_id != "" ? 1 : 0
  billing_account_id = var.billing_account_id
  role               = local.role_id
  member             = "serviceAccount:${google_service_account.sa.email}"
}

resource "google_storage_bucket_iam_member" "report" {
  count  = var.report_bucket != "" ? 1 : 0
  bucket = var.report_bucket
  role   = "roles/storage.objectCreator"
  member = "serviceAccount:${google_service_account.sa.email}"
}

resource "google_iam_workload_identity_pool" "pool" {
  count                     = var.wif_enabled ? 1 : 0
  project                   = var.project_id
  workload_identity_pool_id = var.wif_pool_id
}

resource "google_iam_workload_identity_pool_provider" "provider" {
  count                              = var.wif_enabled ? 1 : 0
  project                            = var.project_id
  workload_identity_pool_id          = google_iam_workload_identity_pool.pool[0].workload_identity_pool_id
  workload_identity_pool_provider_id = "${var.wif_pool_id}-provider"
  attribute_mapping = var.wif_aws_account_id != "" ? {
    "google.subject"        = "assertion.arn"
    "attribute.aws_role"    = "assertion.arn.contains('assumed-role') ? assertion.arn.extract('{account_arn}assumed-role/') + 'assumed-role/' + assertion.arn.extract('assumed-role/{role_name}/') : assertion.arn"
  } : {
    "google.subject" = "assertion.sub"
  }
  dynamic "aws" {
    for_each = var.wif_aws_account_id != "" ? [1] : []
    content {
      account_id = var.wif_aws_account_id
    }
  }
  dynamic "oidc" {
    for_each = var.wif_aws_account_id == "" ? [1] : []
    content {
      issuer_uri = var.wif_oidc_issuer
    }
  }
}

resource "google_service_account_iam_member" "wif" {
  count              = var.wif_enabled && var.wif_member_attribute != "" ? 1 : 0
  service_account_id = google_service_account.sa.name
  role               = "roles/iam.workloadIdentityUser"
  member = var.wif_aws_account_id != "" ? (
    "principalSet://iam.googleapis.com/${google_iam_workload_identity_pool.pool[0].name}/attribute.aws_role/${var.wif_member_attribute}"
  ) : (
    "principal://iam.googleapis.com/${google_iam_workload_identity_pool.pool[0].name}/subject/${var.wif_member_attribute}"
  )
}

output "service_account_email" {
  value = google_service_account.sa.email
}
