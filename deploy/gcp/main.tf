locals {
  live   = var.image != "" ? 1 : 0
  member = "serviceAccount:${google_service_account.collector.email}"
}

resource "google_project_service" "api" {
  for_each           = toset(["run.googleapis.com", "iam.googleapis.com", "artifactregistry.googleapis.com", "secretmanager.googleapis.com", "sqladmin.googleapis.com", "bigquery.googleapis.com"])
  project            = var.project_id
  service            = each.key
  disable_on_destroy = false
}

resource "google_service_account" "collector" {
  account_id   = var.name
  display_name = "FinOps billing collector"
  depends_on   = [google_project_service.api]
}

resource "google_artifact_registry_repository" "images" {
  location      = var.region
  repository_id = var.name
  format        = "DOCKER"
  depends_on    = [google_project_service.api]
}

resource "google_project_iam_member" "job" {
  count   = length(var.gcp_exports) > 0 ? 1 : 0
  project = var.project_id
  role    = "roles/bigquery.jobUser"
  member  = local.member
}

# Grant only the specified export or view. Shared tables grant visibility
# across their projects, so pass a restricted authorized view when required.
resource "google_bigquery_table_iam_member" "exports" {
  for_each   = toset(values(var.gcp_exports))
  project    = split(".", each.key)[0]
  dataset_id = split(".", each.key)[1]
  table_id   = split(".", each.key)[2]
  role       = "roles/bigquery.dataViewer"
  member     = local.member
}

resource "google_sql_database_instance" "db" {
  count               = local.live
  name                = "${var.name}-db"
  region              = var.region
  database_version    = "POSTGRES_16"
  deletion_protection = true
  settings {
    edition = "ENTERPRISE"
    tier    = "db-custom-1-3840"
    ip_configuration {
      ipv4_enabled = true
      ssl_mode     = "ENCRYPTED_ONLY"
      # No authorized networks. Cloud Run connects via the Cloud SQL proxy.
    }
    backup_configuration {
      enabled                        = true
      point_in_time_recovery_enabled = true
    }
  }
  depends_on = [google_project_service.api]
}

resource "google_sql_database" "db" {
  count    = local.live
  name     = "finops"
  instance = google_sql_database_instance.db[0].name
}

resource "google_sql_user" "db" {
  count               = local.live
  instance            = google_sql_database_instance.db[0].name
  name                = "finops"
  password_wo         = var.database_password
  password_wo_version = 1
}

resource "google_project_iam_member" "sql" {
  count   = local.live
  project = var.project_id
  role    = "roles/cloudsql.client"
  member  = local.member
  condition {
    title      = "finops-instance"
    expression = "resource.name == 'projects/${var.project_id}/instances/${google_sql_database_instance.db[0].name}'"
  }
}

resource "google_secret_manager_secret" "settings" {
  for_each  = toset(["database", "connections"])
  secret_id = "${var.name}-${each.key}"
  replication {
    auto {}
  }
  depends_on = [google_project_service.api]
}

resource "google_secret_manager_secret_iam_member" "access" {
  for_each  = google_secret_manager_secret.settings
  secret_id = each.value.id
  role      = "roles/secretmanager.secretAccessor"
  member    = local.member
}

resource "google_secret_manager_secret_version" "database" {
  count                  = local.live
  secret                 = google_secret_manager_secret.settings["database"].id
  secret_data_wo         = "postgres://finops:${var.database_password}@/finops?host=/cloudsql/${google_sql_database_instance.db[0].connection_name}&sslmode=disable&pool_max_conns=8"
  secret_data_wo_version = 1
  depends_on             = [google_sql_database.db, google_sql_user.db]
}

resource "google_secret_manager_secret_iam_member" "master_key" {
  count     = var.master_key_secret == null ? 0 : local.live
  secret_id = var.master_key_secret.id
  role      = "roles/secretmanager.secretAccessor"
  member    = local.member
}

resource "google_secret_manager_secret_iam_member" "slack" {
  for_each  = local.live == 1 ? local.slack_secrets : {}
  secret_id = each.value.id
  role      = "roles/secretmanager.secretAccessor"
  member    = local.member
}

locals {
  slack_secrets = var.slack == null ? {} : {
    SLACK_BOT_TOKEN = var.slack.bot_token_secret
    SLACK_APP_TOKEN = var.slack.app_token_secret
  }
  params = { for cloud in ["gcp", "aws", "azure"] : cloud => merge(
    { billing_mode = "allocation" },
    contains(var.allocation_services, cloud) ? { allocation_services = "true" } : {},
    { for k, v in lookup(var.cloud_tag_keys, cloud, var.tag_keys) : "${k}_key" => v }
  ) }
  connections = concat(
    [for project, table in var.gcp_exports : {
      cloud = "gcp", name = "gcp-${project}", method = "adc", worker = "billing",
      params = merge(local.params.gcp, try(local.inventory_params.gcp[project], {}),
        var.max_scan_gb > 0 ? { max_scan_gb = tostring(var.max_scan_gb) } : {},
      { project_id = project, job_project = var.project_id, billing_export_table = table })
    }],
    [for arn in var.aws_roles : {
      cloud   = "aws", name = "aws-${split(":", arn)[4]}", method = "gcp_federation", worker = "billing",
      regions = sort(tolist(lookup(var.inventory.aws_regions, split(":", arn)[4], toset([]))))
      params  = merge(local.params.aws, try(local.inventory_params.aws[split(":", arn)[4]], {}), { role_arn = arn, audience = arn })
    }],
    [for subscription, app in var.azure_subscriptions : {
      cloud  = "azure", name = "azure-${subscription}", method = "federated_gcp", worker = "billing",
      params = merge(local.params.azure, try(local.inventory_params.azure[subscription], {}), app, { subscription_id = subscription })
    }]
  )
}

resource "google_secret_manager_secret_version" "connections" {
  count  = local.live
  secret = google_secret_manager_secret.settings["connections"].id
  secret_data = jsonencode(merge({
    connections          = local.connections
    initial_billing_days = var.initial_billing_days
    inventory_rates      = var.inventory_rates
    sync_schedule        = "0 */6 * * *"
    slow_sync_interval   = "23h"
    stale_after          = "36h"
    }, var.slack == null ? {} : {
    slack_bot = {
      channel           = var.slack.channel
      report_schedule   = var.slack.report_schedule
      team_id           = var.slack.team_id
      owners            = var.slack.owners
      owner_reminders   = var.slack.owner_reminders
      inventory         = var.slack.inventory_reminders ? "managed" : ""
      reminder_lead     = var.slack.reminder_lead
      reminder_schedule = var.slack.reminder_schedule
      bot_token         = "env:SLACK_BOT_TOKEN"
      app_token         = "env:SLACK_APP_TOKEN"
    }
  }))
  lifecycle {
    create_before_destroy = true
    precondition {
      condition     = length(local.connections) > 0 && length(distinct([for c in local.connections : c.name])) == length(local.connections)
      error_message = "Provide at least one source and only one reader per account."
    }
  }
}

resource "google_cloud_run_v2_service" "dashboard" {
  count                = local.live
  name                 = var.name
  location             = var.region
  deletion_protection  = true
  invoker_iam_disabled = false
  ingress              = "INGRESS_TRAFFIC_ALL"
  scaling {
    min_instance_count = 1
    max_instance_count = 1
  }
  template {
    service_account       = google_service_account.collector.email
    execution_environment = "EXECUTION_ENVIRONMENT_GEN2"
    volumes {
      name = "cloudsql"
      cloud_sql_instance {
        instances = [google_sql_database_instance.db[0].connection_name]
      }
    }
    volumes {
      name = "config"
      secret {
        secret = google_secret_manager_secret.settings["connections"].secret_id
        items {
          version = google_secret_manager_secret_version.connections[0].version
          path    = "config.json"
        }
      }
    }
    containers {
      image = var.image
      args  = ["serve", "--dashboard", "--addr=:8080", "--worker", "billing", "--load-allocations", "--config-file", "/etc/finops/config.json"]
      ports { container_port = 8080 }
      resources {
        limits   = { cpu = "1", memory = "1Gi" }
        cpu_idle = false
      }
      volume_mounts {
        name       = "cloudsql"
        mount_path = "/cloudsql"
      }
      volume_mounts {
        name       = "config"
        mount_path = "/etc/finops"
      }
      env {
        name = "FINOPS_DATABASE_URL"
        value_source {
          secret_key_ref {
            secret  = google_secret_manager_secret.settings["database"].secret_id
            version = google_secret_manager_secret_version.database[0].version
          }
        }
      }
      dynamic "env" {
        for_each = var.master_key_secret[*]
        content {
          name = "FINOPS_MASTER_KEY"
          value_source {
            secret_key_ref {
              secret  = env.value.id
              version = tostring(env.value.version)
            }
          }
        }
      }
      dynamic "env" {
        for_each = local.slack_secrets
        content {
          name = env.key
          value_source {
            secret_key_ref {
              secret  = env.value.id
              version = tostring(env.value.version)
            }
          }
        }
      }
    }
  }
  depends_on = [google_secret_manager_secret_iam_member.access, google_secret_manager_secret_iam_member.master_key, google_secret_manager_secret_iam_member.slack, google_project_iam_member.sql, google_project_iam_member.job, google_bigquery_table_iam_member.exports, google_project_iam_member.inventory]
}

resource "google_cloud_run_v2_service_iam_member" "viewer" {
  for_each = local.live == 1 ? var.viewers : toset([])
  location = var.region
  name     = google_cloud_run_v2_service.dashboard[0].name
  role     = "roles/run.invoker"
  member   = each.key
}

output "google_subject" { value = google_service_account.collector.unique_id }
output "service_account" { value = google_service_account.collector.email }
output "image_repository" { value = "${var.region}-docker.pkg.dev/${var.project_id}/${google_artifact_registry_repository.images.repository_id}/finops" }
output "url" { value = try(google_cloud_run_v2_service.dashboard[0].uri, null) }
