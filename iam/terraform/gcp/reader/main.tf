terraform {
  required_providers {
    google = { source = "hashicorp/google", version = ">= 5.0" }
  }
}

locals {
  permissions = [
    "billing.accounts.get",
    "billing.accounts.getSpendingInformation",
    "billing.budgets.get",
    "billing.budgets.list",
    "billing.resourcebudgets.read",
    "resourcemanager.projects.get",
    "resourcemanager.projects.list",
    "compute.instances.list",
    "compute.disks.list",
    "compute.addresses.list",
    "compute.zones.list",
  ]
  job_project = var.job_project != "" ? var.job_project : var.project_id
}

resource "google_organization_iam_custom_role" "reader" {
  count       = var.org_id != "" ? 1 : 0
  org_id      = var.org_id
  role_id     = "finopsReader"
  title       = "FinOps Reader"
  permissions = local.permissions
}

resource "google_project_iam_custom_role" "reader" {
  count       = var.org_id == "" ? 1 : 0
  project     = var.project_id
  role_id     = "finopsReader"
  title       = "FinOps Reader"
  permissions = local.permissions
}

resource "google_service_account" "sa" {
  project      = var.project_id
  account_id   = var.service_account_id
  display_name = "FinOps reader"
}

locals {
  role_id = var.org_id != "" ? google_organization_iam_custom_role.reader[0].id : google_project_iam_custom_role.reader[0].id
}

resource "google_organization_iam_member" "reader" {
  count  = var.org_id != "" ? 1 : 0
  org_id = var.org_id
  role   = local.role_id
  member = "serviceAccount:${google_service_account.sa.email}"
}

resource "google_project_iam_member" "reader" {
  count   = var.org_id == "" ? 1 : 0
  project = var.project_id
  role    = local.role_id
  member  = "serviceAccount:${google_service_account.sa.email}"
}

# Billing export: dataset-level read, job-project-level job execution.
resource "google_bigquery_dataset_iam_member" "viewer" {
  project    = var.billing_dataset_project
  dataset_id = var.billing_dataset_id
  role       = "roles/bigquery.dataViewer"
  member     = "serviceAccount:${google_service_account.sa.email}"
}

resource "google_project_iam_member" "job_user" {
  project = local.job_project
  role    = "roles/bigquery.jobUser"
  member  = "serviceAccount:${google_service_account.sa.email}"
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
    "google.subject"     = "assertion.arn"
    "attribute.aws_role" = "assertion.arn.contains('assumed-role') ? assertion.arn.extract('{account_arn}assumed-role/') + 'assumed-role/' + assertion.arn.extract('assumed-role/{role_name}/') : assertion.arn"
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
