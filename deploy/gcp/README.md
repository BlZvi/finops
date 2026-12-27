# Cost to expiry on Cloud Run

The deployment kit includes the image. Load it using [the deployment guide](../../docs/deployment.md) and start at [Before provisioning](#before-provisioning). The local source examples below are optional.

This setup runs one Go service with an embedded UI. A dedicated Google service account reads billing data across clouds. PostgreSQL stores daily costs and optional inventory history. Start with the [pilot checklist](../../docs/pilot.md) for the inputs, access boundaries and acceptance checks.

## Try it locally

From the repository root with Go 1.27, run `go run ./cmd/finops dashboard --demo --addr 127.0.0.1:8097`. Open [the demo](http://127.0.0.1:8097). Sample data stays in memory. `go run ./cmd/finops digest --demo` previews the Slack text offline.

To view an existing allocation database, set `FINOPS_DATABASE_URL` in your environment and run `go run ./cmd/finops dashboard --addr 127.0.0.1:8097`. Use `--worker billing` to limit the view. The local HTTP server has no login, so keep it on loopback. Over loopback it only answers to `localhost` or a loopback IP as the Host; a reverse proxy on the same machine must send one of these.

## Billing history

The [trends view](http://127.0.0.1:8097/#trends) reads stored daily allocation charges for enabled read connections in the selected worker. It includes older projects even if they have no current charges. The date picker includes the selected UTC day. The 12-month chart ends at the last completed calendar month on or before that date. For example, choosing December 24, 2026 shows December 2025 through November 2026 alongside December 2024 through November 2025.

Use **View data** to see exact totals. A zero means the recorded net charge was zero. Missing days appear as gaps. Daily averages use days with records. Changes require daily records throughout both periods for that group. Percentage changes also require a positive previous total. A day with any recorded charges can still be incomplete if another source is late. Check **Sources** for sync health. Separate currencies stay separate.

The dashboard reads PostgreSQL without making provider calls. For live GCP history, configure the existing allocation reader with the billing export table and project IDs. An approved `finops sync --worker billing --days 60 -C config.toml` can populate two 30-day windows when the export covers those dates. Collection can incur cloud charges. A longer history needs corresponding source coverage. Inventory estimates cannot reconstruct historical bills.

### Local CSV

For an offline review, prepare a UTF-8 CSV of daily net charges with one row per charge or aggregate. Include credits as negative amounts or net them into the cost once. Use plain decimal amounts, dates in UTC and cloud names `aws`, `azure` or `gcp`. The first five columns below are required by name. The others are optional. The account is the cloud account, subscription or GCP project ID. The project column is the workload tag.

```csv
day,cloud,account,currency,cost,service,owner,project,ttl
2026-12-22,gcp,example-sandbox,USD,14.25,Compute Engine,operations,preview,7d
2026-12-23,gcp,example-sandbox,USD,-1.50,Compute Engine,operations,preview,7d
```

Run `finops dashboard --billing-csv daily.csv --addr 127.0.0.1:8097` and set **Through** to the end of the file's billing period. Restart after changing the CSV. This mode serves the file in memory without importing it into the database. Keep private billing files out of source control.

## Choose tags before collecting

| Key | Example | Meaning |
| --- | --- | --- |
| `owner` | `payments-team` | Person or team accountable for the charges. Missing owners appear as Unassigned. |
| `project` | `checkout-loadtest` | Workload or cost centre within the cloud account. Missing projects remain visible. |
| `ttl` | `2027-01-15` | Exclusive expiry at 00:00 UTC on that date. Prefer a date for long-lived or shared workloads. |
| `ttl` | `1799971200`, `1799971200000` | Unix timestamp in seconds (10 digits) or milliseconds (13 digits). Both examples expire at 00:00 UTC on January 15, 2027. |
| `ttl` | `2027-01-15T12:00:00Z`, `72h`, `14d`, `2w`, `1mo`, `1y` | An absolute timestamp where supported, or a relative lifetime in hours, days, weeks, calendar months or years. |
| `ttl` | `infinite` | The workload has no planned expiry. It contributes to each fixed range. The open-ended remaining cost stays blank. |

Use the three lowercase keys for allocation. Prefer a stable owner or team ID, a workload name in `project` independent of the cloud account, and an absolute expiry in UTC for shared resources. Label persistent disks independently because they may outlive VMs. Keep `managed-by`, `team_name`, `owner_group` and similar metadata for context. They do not override the three allocation fields unless you explicitly map a key. A license date only makes sense as a TTL if it marks the end of billable usage.

A group shares cloud, account, currency and all three values. Reusing that combination for another resource shares the same clock. A duration can overestimate lifetime when the first sync misses older usage. Supply an absolute date or backfill enough history. Changing a tag starts a different group. Use lowercase keys across clouds or set `tag_keys` in Terraform. Use `cloud_tag_keys` for exceptions such as capitalized AWS tags. The manual example supports per-connection overrides.

**Billed spend** sums the previous seven complete UTC days, including credits. AWS and Azure default to amortized costs. GCP is net of credits. The UI never adds currencies together.

**Remaining to TTL** multiplies the nonnegative daily average by time from the current UTC midnight to expiry, including fractional days. The denominator covers calendar days from the later of the first billed day and the start of the seven-day window. For example, USD 70 across seven days and three days left gives USD 30 remaining. Missing or invalid TTLs and groups unseen for the last two complete days have no forward estimate. Expired groups have zero remaining. Billing delays, one-off charges, changing usage and stale tags affect accuracy.

**Billed after expiry** sums charges in the window for full days beginning at or after expiry. These charges are already included in billed spend. The chart assumes usage stops at TTL. No resource is changed or stopped.

### Fixed ranges

`finops estimate --ranges "6h,3d,2w,1mo,1y"` reads stored allocations across clouds. Add `--worker billing` to limit the source. For each range, multiply the daily rate divided by 24 by the hours from now to the earlier of expiry and the end of the range. Groups with no charges in the last two complete days contribute zero. Historical data is daily. The hourly figure is an estimate.

A week spans seven days. Calendar months (`mo`) and years (`y`) preserve the UTC time and use the last day of the target month if necessary. From January 31, `1mo` ends on February 28 or 29 and `2mo` ends on March 31. Use `30d` for a fixed 30-day range. In a TTL, `m` means minutes.

Expired workloads contribute zero to the TTL plan even if they are still running. Review their actual charges separately. Missing and invalid TTLs are separate groups in the report. The fixed-range calculation assumes they continue for the entire interval, so gaps in labeling never create assumed savings. In JSON, costs are in the same order as `ranges`. A null costs array indicates an unpriced item.

### GCP inventory without a billing export

`finops estimate --gcp-project PROJECT_ID --gcloud` reads project labels, instances and disks with the active gcloud login. This local option uses a short-lived credential in memory. The default uses Application Default Credentials. No gcloud settings, cloud resources or database records change. The caller needs `resourcemanager.projects.get`, `compute.instances.list` and `compute.disks.list`.

The inventory uses resource labels first and marks any fallback to project labels. It reads neither inherited Resource Manager tags nor billing rows. Use `--owner-key`, `--project-key` or `--ttl-key` to map alternative label names. Relative lifetimes start at creation of the resource or project bearing the label. The billing export path also checks the exported cloud tags between resource and project labels and anchors relative TTLs to the first billed day.

The [rate card](https://github.com/BlZvi/finops-dashboard/blob/main/internal/providers/gcp/estimate.go) uses public USD on-demand rates for selected Iowa [E2 and N2 VMs](https://cloud.google.com/products/compute/pricing/general-purpose) and [zonal disks](https://cloud.google.com/compute/disks-image-pricing). It prices running VMs and disk capacity, including unattached disks and provisioned Hyperdisk Balanced performance above baseline. Stopped VMs have zero compute cost. Unsupported machines, running Spot VMs, regional disks and other regions are flagged as unpriced. The estimate excludes commitments, discounts, free tiers, licenses, snapshots, network traffic, GKE management fees, taxes and other services. Use the billing export for actual spend.

## Before provisioning

Use a dedicated GCP host project with billing, an approved region, an administrator for each target and a group of authorized viewers. The commands below are PowerShell from the repo root. Install Terraform 1.11+, Docker, the Google Cloud CLI and any required target-cloud login tools. Authenticate the Google CLI and Application Default Credentials for Terraform. Keep Terraform state in a protected backend or secured working directory. Use a separate state or workspace per environment and target account. The sample defaults to local state.

**Review costs and approvals first.** Applying creates infrastructure and trust. Publishing an image, running collection and sending Slack messages are separate external actions. An always-on Cloud Run instance, Cloud SQL, backups, secrets, storage, BigQuery scans and AWS API requests can all incur charges. The example uses one regional, single-zone PostgreSQL 16 instance and one continuously allocated Cloud Run instance. The latter keeps the scheduler working between requests. See [Cloud Run billing settings](https://docs.cloud.google.com/run/docs/configuring/billing-settings).

The deployer needs permission to enable APIs, create the resources in `main.tf`, bind the service identity, write to Artifact Registry, and grant access to the export tables or views. The runtime has no cloud writer role. The database login is a [built-in Cloud SQL user](https://docs.cloud.google.com/sql/docs/postgres/create-manage-users) with role creation privileges for the platform migrations. Use a dedicated instance. The [Cloud SQL connection](https://docs.cloud.google.com/sql/docs/postgres/connect-run) uses the mounted Unix socket, encrypted proxy transport and no authorized IP networks. Organizations that prohibit public IP assignment must adapt networking for private VPC egress first.

### 1. Check locally and bootstrap the Google identity

Load and verify the image with [the deployment guide](../../docs/deployment.md#load-and-check-the-kit) first. Run the following commands from the extracted directory. These tests use mock providers. The initialization downloads pinned provider binaries.

```powershell
$sourceImage = (Get-Content deploy/production.env).Split('=')[1]
docker run --rm --pull never --network none -v "$($PWD.Path)/examples:/examples:ro" $sourceImage pilot check -C /examples/pilot.toml
foreach ($dir in "deploy/gcp","deploy/gcp/aws-reader","deploy/gcp/azure-reader") {
    terraform "-chdir=$dir" init
    terraform "-chdir=$dir" validate
    terraform "-chdir=$dir" test
}
Copy-Item deploy/gcp/terraform.tfvars.example deploy/gcp/terraform.tfvars
```

Set `project_id`, `region`, `name` and `viewers` in the copy. Keep `image` blank for the first apply. Supply a securely generated 32–128 character password from a password manager using letters, digits, hyphens or underscores. Reuse the same value for subsequent runs. Terraform uses ephemeral input and write-only attributes for the SQL password and database URL. Keep the password out of tfvars and shell history.

```powershell
$pw = Read-Host "Cloud SQL password" -AsSecureString
$env:TF_VAR_database_password = (New-Object System.Net.NetworkCredential("",$pw)).Password
terraform -chdir=deploy/gcp plan
# After approval, review again at the interactive prompt
terraform -chdir=deploy/gcp apply
$env:TF_VAR_google_subject = terraform -chdir=deploy/gcp output -raw google_subject
$repo = terraform -chdir=deploy/gcp output -raw image_repository
```

This creates the identity, repository, secret containers and associated API access. No service or database runs until an image is configured. Use the numeric `google_subject` output for both target clouds. Recreating the Google identity changes that ID.

### 2. Connect the authorized billing sources

Use any combination of the following. Edit the corresponding input in `deploy/gcp/terraform.tfvars`. Repeat the AWS and Azure steps in separate Terraform states for additional targets. Confirm the active account, subscription and tenant before each apply.

**GCP projects** — Enable [Cloud Billing export to BigQuery](https://docs.cloud.google.com/billing/docs/how-to/export-data-bigquery-tables/standard-usage) and wait for rows to arrive. Map each source project ID to its fully qualified export table in `gcp_exports`. Terraform gives the collector BigQuery Job User on the host and Data Viewer on each distinct table. The SQL filters by `project.id`. Access to a shared table permits reading its other projects too. For isolation, supply an authorized view restricted by the data owner with the same required columns. The query uses resource labels, then Cloud tags, then project labels. Charges without a project ID are outside this scope.

**AWS accounts** — Enable [Cost Explorer and member access](https://docs.aws.amazon.com/cost-management/latest/userguide/ce-access.html) and activate all three cost allocation tags in billing. Authenticate Terraform to the intended account. The reader trusts Google tokens bound to the service account's numeric subject, authorized party and role-specific audience, as described in [AWS federation guidance](https://aws.amazon.com/blogs/security/access-aws-using-a-google-cloud-platform-native-workload-identity/). The default policy grants `ce:GetCostAndUsage`. The collector scopes to the assumed account. Use a separate member role for each account.

```powershell
$env:TF_VAR_account_id = "123456789012"
terraform -chdir=deploy/gcp/aws-reader plan
terraform -chdir=deploy/gcp/aws-reader apply
terraform -chdir=deploy/gcp/aws-reader output -raw role_arn
```

Add the output to `aws_roles`. [Cost Explorer supports two grouping keys](https://docs.aws.amazon.com/aws-cost-management/latest/APIReference/API_GetCostAndUsage.html). Each refresh lists project groups, then requests owner and TTL together inside each project, including missing tags. Allow for one request plus one per project group, plus pagination. Above 100 project groups the refresh stops before fan-out. A mismatch between project and owner totals fails that refresh and retains previous data.

**Azure subscriptions** — Authenticate the AzureRM and AzureAD providers to the tenant with app registration, federation and role assignment rights. Check [cost visibility at the subscription scope](https://learn.microsoft.com/en-us/azure/cost-management-billing/costs/understand-work-scopes). Terraform creates an Entra app and service principal with [Google federation](https://learn.microsoft.com/en-us/entra/workload-id/workload-identity-federation-google-cloud), audience `api://AzureADTokenExchange`, and Cost Management Reader on one subscription.

```powershell
$env:TF_VAR_tenant_id = "<tenant-id>"
$env:TF_VAR_subscription_id = "<subscription-id>"
terraform -chdir=deploy/gcp/azure-reader plan
terraform -chdir=deploy/gcp/azure-reader apply
terraform -chdir=deploy/gcp/azure-reader output -raw client_id
```

Add the subscription ID, tenant and client ID to `azure_subscriptions`. The [Cost Management query](https://learn.microsoft.com/en-us/rest/api/cost-management/query/usage) groups each key with resource ID. Only the owner pass contributes charges. A project or TTL attaches when the resource ID, date, currency and amount agree and the value is unambiguous. Unmatched dimensions stay blank.

### Optional inventory and initial billing history

Leave `inventory` unset for billing alone. For selected accounts, enable the [target permissions](../../docs/pilot.md#plan-the-pilot) when applying each reader module. In the AWS reader set `inventory_regions = ["us-east-1", "us-west-2"]`. In the Azure reader set `inventory = true` and optionally `unused_ips = true`. Use separate target states. On the host, uncomment the matching `inventory` block in [terraform.tfvars.example](terraform.tfvars.example) in your own copy. Each inventory target must have billing configured.

Set `initial_billing_days` before adding a reader for a longer first import. The default is 7. Use `max_scan_gb` for an approved per-query BigQuery limit. Check [pricing and history options](../../docs/pilot.md#control-cost-and-scope) with the project owners.

### 3. Publish the reviewed image and start the service

```powershell
gcloud.cmd auth configure-docker ($repo.Split('/')[0])
$image = "${repo}:$($sourceImage.Split(':')[-1])"
docker tag $sourceImage $image
docker run --rm --pull never --network none $image digest --demo
docker push $image
gcloud.cmd artifacts docker images describe $image
```

Set `image` to the published image URL with its digest, for example `REGION-docker.pkg.dev/PROJECT/REPO/finops@sha256:...`. Set at least one source. Use a new digest on each rollout. Leave the image configured on later applies. Removing it requests deletion of the runtime.

```powershell
terraform -chdir=deploy/gcp plan
terraform -chdir=deploy/gcp apply
Remove-Item Env:TF_VAR_database_password
gcloud.cmd run services proxy finops-ttl --project finops-host --region europe-west1 --port 8098
```

Substitute your service, project and region in the last command. Open [the authenticated proxy](http://127.0.0.1:8098). Cloud Run allows HTTPS ingress and requires IAM authentication. The module adds named viewers. Check inherited project permissions and any pre-existing bindings. See [Google's proxy guide](https://docs.cloud.google.com/sdk/gcloud/reference/run/services/proxy).

### 4. Verify and operate

* Inspect [data readiness](http://127.0.0.1:8098/readyz) and [allocations](http://127.0.0.1:8098/api/allocations). [Service health](http://127.0.0.1:8098/healthz) can return 200 before the first successful import. Follow the [acceptance checks](../../docs/pilot.md#accept-the-rollout) for every source.
* The service migrates the database and reconciles keyless readers for the `billing` worker at startup. Removed managed readers are disabled. Use a dedicated worker and one reader per account. Startup and six-hourly cycles check for due work. A 23-hour minimum since the last successful refresh normally gives one billed pass a day. On failure, prior data remains visible and the next cycle retries. Check Sources and the restricted `sync_runs` table for details. Refreshing the page does not call a provider.
* To change sources, update the Terraform inputs and apply the reviewed plan. Secrets are mounted by version. The deployer can roll back by restoring the prior image digest and inputs. Retain database backups. Migration 5 rebuilds the daily primary key to separate currencies, so allow a maintenance window for existing large databases. The service and database have deletion protection.
* For manual operation outside Terraform, use [the sample configuration](../../examples/allocation.toml) on a host with the same attached identity and a dedicated `FINOPS_DATABASE_URL`. Run `finops serve --dashboard --worker billing --load-allocations -C config.toml` after editing the sample. The read worker skips monthly budgets and write rules. `finops connections test NAME` and `finops sync --worker billing --days 30 -C config.toml` make billable calls. A manual sync forces the tag passes. Check each recorded status even if the command exits successfully.

## Optional Slack bot

Set `slack` in the Terraform inputs to post a daily report and answer mentions in one channel. The bot uses Socket Mode, so the service needs no public endpoint for Slack. Follow steps 1 to 3 of [Slack bot](../../docs/slack.md#connect-one-workspace), store both tokens in Secret Manager, and reference them:

```hcl
slack = {
  channel          = "C0123456789"
  bot_token_secret = { id = "finops-slack-bot-token", version = 1 }
  app_token_secret = { id = "finops-slack-app-token", version = 1 }
}
```

Preview it with `finops slack report` against the database. The older owner digest still works for a separate channel, and is only sent on request.

For optional private reminders, add `team_id = "T0123456789"` and `owners = { platform = "U0123456789" }` with your actual workspace and member IDs inside `slack`. Update the app permissions and review the [owner message workflow](../../docs/slack.md). Delivery stays disabled until you set `owner_reminders = true`. The defaults are `reminder_lead = "72h"` and `reminder_schedule = "15 * * * *"`. These reminders use stored billing data. Add `inventory_reminders = true` to include the last complete managed inventory. The Terraform module does not configure AI or send cost data to a model.

To collect billing by service add the top-level input `allocation_services = ["aws", "azure"]`. This may increase billed AWS requests. See [service breakdowns and coverage](../../docs/billing-coverage.md).

Run `finops digest --worker billing` against the database to preview each owner and currency.

For approved delivery, install a bot with [chat:write](https://docs.slack.dev/reference/methods/chat.postMessage/) and invite it to the destination. On a trusted administrative runner, supply `FINOPS_DATABASE_URL`, a stable `FINOPS_MASTER_KEY` from `finops key generate` and `SLACK_BOT_TOKEN` through a secret store. Keep that master key available to every process that loads encrypted channels. For Cloud Run, reference the same existing secret with `master_key_secret = { id = "finops-master-key", version = 1 }` before adding channels. The keyless billing readers work without a master key.

```sh
finops notify add --name owner-digest --kind slack_bot --channel C0123456789 --secret env:SLACK_BOT_TOKEN --events allocation.digest
finops digest --worker billing
# Only after reviewing the output and authorizing delivery
finops digest --worker billing --send-to owner-digest
```

The named destination is explicit. The command rejects demo sends. A scheduled runner can invoke the same delivery command after a successful sync.
