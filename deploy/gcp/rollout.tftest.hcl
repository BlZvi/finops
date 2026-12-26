mock_provider "google" {}

variables {
  project_id        = "finops-sandbox"
  database_password = "unit-test-only-0000000000000000000000000000"
  viewers           = ["group:finance@example.com"]
}

run "identity_bootstrap" {
  command = plan
  assert {
    condition     = length(google_cloud_run_v2_service.dashboard) == 0 && length(google_sql_database_instance.db) == 0
    error_message = "A blank image must only bootstrap the identity, registry and secret containers."
  }
}

run "all_clouds" {
  command = plan
  variables {
    image               = "europe-west1-docker.pkg.dev/finops-sandbox/finops-ttl/finops:test"
    gcp_exports         = { "project-a" = "export-project.costs.charges", "project-b" = "export-project.costs.charges" }
    aws_roles           = ["arn:aws:iam::123456789012:role/FinOpsBillingReader"]
    cloud_tag_keys      = { aws = { owner = "Owner", project = "Project", ttl = "TTL" } }
    azure_subscriptions = { "test-sub" = { tenant_id = "test-tenant", client_id = "test-client" } }
  }
  assert {
    condition     = length(google_bigquery_table_iam_member.exports) == 1 && length(local.connections) == 4 && alltrue([for c in local.connections : c.params.billing_mode == "allocation" && c.worker == "billing"])
    error_message = "Expected one shared export grant and four readers."
  }
  assert {
    condition     = local.connections[2].params.ttl_key == "TTL" && local.connections[0].params.ttl_key == "ttl"
    error_message = "Provider-specific tag names must not affect other providers."
  }
  assert {
    condition     = local.connections[2].params.audience == local.connections[2].params.role_arn && local.connections[0].params.job_project == var.project_id
    error_message = "Check job project and AWS token audience."
  }
  assert {
    condition     = !google_cloud_run_v2_service.dashboard[0].invoker_iam_disabled && !google_cloud_run_v2_service.dashboard[0].template[0].containers[0].resources[0].cpu_idle && google_cloud_run_v2_service.dashboard[0].scaling[0].min_instance_count == 1
    error_message = "Keep IAM and background processing enabled."
  }
}

run "encrypted_channels" {
  command = plan
  variables {
    image             = "europe-west1-docker.pkg.dev/finops-sandbox/finops-ttl/finops:test"
    gcp_exports       = { "project-a" = "export-project.costs.charges" }
    master_key_secret = { id = "finops-test-key", version = 3 }
  }
  assert {
    condition     = length(google_secret_manager_secret_iam_member.master_key) == 1 && contains([for e in google_cloud_run_v2_service.dashboard[0].template[0].containers[0].env : e.name], "FINOPS_MASTER_KEY")
    error_message = "The configured key must be available for encrypted Slack channels."
  }
}

run "slack_bot" {
  command = plan
  variables {
    image       = "europe-west1-docker.pkg.dev/finops-sandbox/finops-ttl/finops:test"
    gcp_exports = { "project-a" = "export-project.costs.charges" }
    slack = {
      channel          = "C0123456789"
      bot_token_secret = { id = "slack-bot", version = 1 }
      app_token_secret = { id = "slack-app", version = 2 }
    }
  }
  assert {
    condition     = length(google_secret_manager_secret_iam_member.slack) == 2 && length(setintersection(["SLACK_BOT_TOKEN", "SLACK_APP_TOKEN"], [for e in google_cloud_run_v2_service.dashboard[0].template[0].containers[0].env : e.name])) == 2
    error_message = "The service must read both Slack tokens."
  }
  assert {
    condition     = jsondecode(google_secret_manager_secret_version.connections[0].secret_data).slack_bot.report_schedule == "0 8 * * *"
    error_message = "The report needs its default schedule."
  }
}

run "public_invoker_rejected" {
  command = plan
  variables { viewers = ["allUsers"] }
  expect_failures = [var.viewers]
}
