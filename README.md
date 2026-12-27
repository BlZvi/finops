# FinOps Dashboard

Track AWS, Azure and GCP spending by owner and project. Use a time-to-live (TTL) tag to estimate costs until a workload expires.

**Deploy without compiling.** Use the [deployment kit](docs/deployment.md) for Cloud Run or a Linux amd64 VM with Docker Compose. It contains the tested image, configuration examples and Terraform modules. Review the [multi-account pilot checklist](docs/pilot.md) before enabling collection.

| Delivery | What to use |
| --- | --- |
| A tested build of `main` | Download the `finops-deploy-<commit>` artifact from the [successful CI run](https://github.com/BlZvi/finops-dashboard/actions/workflows/ci.yml). Retention is 14 days. |
| Versioned release | Use the [GitHub release](https://github.com/BlZvi/finops-dashboard/releases) kit or the GHCR reference in `image-digest.txt`. Six standalone CLI archives and checksums are included as release assets. |
| Local development | Use Go or build from the Dockerfile. The existing Grafana Compose files are separate from [the production dashboard](deploy/docker-compose.production.yml). |

Maintainers can review [how releases work](docs/releases.md). The first published version requires an approved tag on a commit containing the release workflow.

## Try it locally

From the repository root, use [Go 1.27.5 or newer](go.mod) to start with sample data. No cloud login or database is needed.

```sh
go run ./cmd/finops dashboard --demo --addr 127.0.0.1:8097
```

Open [the dashboard](http://127.0.0.1:8097). Press Ctrl+C before starting another example on the same port. The local server has no login by default. Keep it on `127.0.0.1` or configure [personal logins](docs/insights.md#personal-logins).

| Open | What to try |
| --- | --- |
| [Resources](http://127.0.0.1:8097/#resources) | Choose an account and owner. Switch between hour, day, week, month and year. Compare current rates with the TTL plan. Select a VM or disk to see its tags and pricing source. |
| [Billing trends](http://127.0.0.1:8097/#trends) | Compare 7, 30 or 90 complete UTC days or 12 complete months. Filter by currency and group by service or owner. Missing days appear as gaps. |
| [Cost to expiry](http://127.0.0.1:8097/#expiry) | Open a project to see the last seven complete days of charges, estimated remaining spend and charges after expiry. |
| [Insights](http://127.0.0.1:8097/#insights) | Compare snapshots and bills. Find missing tags, review sizing and savings, group test runs, and check commitment coverage. |

Tag a workload with `owner=platform`, `project=checkout` and `ttl=72h`. If a VM costs $0.20/hour and has 10 hours left, the next day's estimate is **$2.00 with TTL** or **$4.80 if left running**. The dashboard only previews actions. Reaching the TTL does not stop the VM.

Inventory counts a relative TTL from creation. Billing counts it from the group's first recorded day. Use a date like `ttl=2027-03-01` when the start is unknown. A missing TTL keeps the full cost in fixed-range estimates.

### What to enable next

- [Cost insights](docs/insights.md) explains snapshot history, per-team tag scores, owner budgets, usage metrics and savings verification.
- [Savings and prices](docs/savings-prices.md) covers unattached disks, public IPs, gp2 migration and `finops prices`.
- [Service and commitment coverage](docs/billing-coverage.md) covers AWS and Azure. Additional AWS requests can cost money.
- [Slack](docs/slack.md) covers private TTL reminders, owner approvals and opt-in AI questions. Preview messages locally with `go run ./cmd/finops slack reminders --demo`.
- [CI](docs/ci.md) shows how to check a Terraform plan and estimate a Jenkins or SQA run from tags.

## Use your own data locally

Run `go install ./cmd/finops` with your Go bin directory on `PATH`, or replace `finops` below with `go run ./cmd/finops`. Run the CLI on the machine where you're signed in. Use only the clouds you need.

| Cloud | Sign in | Default configuration |
| --- | --- | --- |
| AWS | For an existing SSO profile, run `aws sso login --profile reader`. Check the account with `aws sts get-caller-identity --profile reader`. | [`~/.aws/config` and `~/.aws/credentials`](https://docs.aws.amazon.com/sdkref/latest/guide/file-location.html) |
| GCP | Run `gcloud auth login` for `--gcloud`. For the SDK, billing sync and Terraform, run `gcloud auth application-default login`. | [`~/.config/gcloud`](https://docs.cloud.google.com/sdk/docs/configurations) or `%APPDATA%\gcloud` on Windows. [Application Default Credentials](https://docs.cloud.google.com/docs/authentication/application-default-credentials) are separate from the CLI login. |
| Azure | Run `az login` and use `az account list --output table` to find your subscription ID. | [`~/.azure`](https://learn.microsoft.com/en-us/cli/azure/azure-cli-configuration) |

### Estimate VMs and disks

Create a `tmp` directory if needed. Replace the example IDs and run **one** inventory command. To combine clouds, put their flags in one command with a single `--out`.

```sh
finops inventory --aws-profile reader --aws-account 123456789012 --aws-region us-east-1 --out tmp/inventory.json
finops inventory --gcloud --gcp-project "project-a,project-b" --out tmp/inventory.json
finops inventory --azure-subscription SUBSCRIPTION_ID --out tmp/inventory.json
```

Open the saved snapshot with the following command.

```sh
finops dashboard --inventory tmp/inventory.json --addr 127.0.0.1:8097
```

You need read access to EC2 instances and EBS volumes on AWS, project metadata and Compute Engine instances and disks on GCP, or VMs and managed disks on Azure. The snapshot contains resource names and tags. Keep it private. To refresh it, export to a **new filename** and restart the dashboard with that file.

AWS and Azure need `--rates rates.json` on the inventory command for pricing. [Generate public list rates](docs/savings-prices.md) or replace the illustrative prices in the [example rate file](examples/inventory-rates.json) with your own. GCP includes selected `us-central1` rates. Unpriced resources stay visible and are excluded from totals.

For a rolling history, replace `--out tmp/inventory.json` with `--history-dir tmp/history --interval 6h`. Add `--catalog-prices` to opt into automatic public price lookups. Run `finops dashboard --history-dir tmp/history --addr 127.0.0.1:8097` in a second terminal. Refresh the dashboard after a collection. Keep the same accounts and regions in each directory.

### View billing history

Inventory alone leaves billing charts empty. If you already have a [daily billing CSV](deploy/gcp/README.md#local-csv) or [FOCUS export](docs/inventory.md#costs-and-time), open it locally. Add `--inventory tmp/inventory.json` to see both views together.

```sh
finops dashboard --billing-csv charges.csv --addr 127.0.0.1:8097
```

For direct billing queries, set `FINOPS_DATABASE_URL` to the connection string for a dedicated PostgreSQL database. The database user must be able to create roles. Give your local identities the [billing access](#2-grant-billing-access) for their sources. Run the migration once, add only the connections you need, then sync. **Provider queries can incur charges.**

```sh
finops db migrate
finops connections add --worker billing --cloud aws --name aws-local --method profile --param profile=reader --param billing_mode=allocation
finops connections add --worker billing --cloud gcp --name gcp-local --method adc --param project_id=PROJECT_ID --param job_project=HOST_PROJECT --param billing_export_table=PROJECT.DATASET.TABLE --param billing_mode=allocation
finops connections add --worker billing --cloud azure --name azure-local --method azure_cli --param subscription_id=SUBSCRIPTION_ID --param billing_mode=allocation

finops sync --worker billing --days 60
finops dashboard --worker billing --addr 127.0.0.1:8097
```

Check **Sources** for each connection's last successful sync. Refreshing the page reads stored data. Repeat `finops sync --worker billing --days 60` to collect newer bills.

To collect service names on AWS and Azure, add `--param allocation_services=true` to the corresponding connection command. For Cloud Run, set `allocation_services = ["aws", "azure"]` in the Terraform inputs. This option is off by default. Check the [request costs and limits](docs/billing-coverage.md) before enabling it.

## Deploy on Google Cloud Run

One Cloud Run service hosts the dashboard, API and billing worker. Cloud SQL stores daily bills and optional VM and disk snapshots. The default collects bills. Enable [scheduled inventory](docs/pilot.md#plan-the-pilot) for selected sources to populate Resources and Insights.

Use a GCP host project with billing enabled, Terraform 1.11+, Docker and the Google Cloud CLI. The deployer needs permission to create the infrastructure and grant access. Cloud Run, Cloud SQL and collection can incur charges. See the [deployment guide](deploy/gcp/README.md#before-provisioning) for the full PowerShell commands.

### 1. Create the service account and registry

Run `gcloud auth login` and `gcloud auth application-default login`. Copy [terraform.tfvars.example](deploy/gcp/terraform.tfvars.example) to `deploy/gcp/terraform.tfvars`. Set `project_id`, `region`, `name` and `viewers`. Leave `image` and the billing sources unset for the first apply.

Set `TF_VAR_database_password` from a password manager. Use 32–128 random letters, digits, underscores or hyphens. Keep the same value for future applies. Run these commands from the repository root and review each plan before applying.

```sh
terraform -chdir=deploy/gcp init
terraform -chdir=deploy/gcp plan
terraform -chdir=deploy/gcp apply
terraform -chdir=deploy/gcp output
```

### 2. Grant billing access

Configure at least one source. For GCP, enable [Cloud Billing export to BigQuery](https://docs.cloud.google.com/billing/docs/how-to/export-data-bigquery-tables/standard-usage) and wait for rows to arrive.

AWS and Azure trust the Google service account through federation. Set `TF_VAR_google_subject` to the numeric `google_subject` output and follow the [reader setup commands](deploy/gcp/README.md#2-connect-the-authorized-billing-sources) in each target account or subscription. Use separate Terraform state per target.

| Source | Access granted | What to set in `terraform.tfvars` |
| --- | --- | --- |
| GCP | [BigQuery Job User](https://docs.cloud.google.com/bigquery/docs/access-control) on the host project and BigQuery Data Viewer on each billing export table or authorized view | Map project IDs to `project.dataset.table` in `gcp_exports`. Use a restricted view if the table covers other projects. |
| AWS | The [AWS module](deploy/gcp/aws-reader) creates `FinOpsBillingReader` with `ce:GetCostAndUsage`. Enable [Cost Explorer](https://docs.aws.amazon.com/cost-management/latest/userguide/ce-access.html) and [activate the allocation tags](https://docs.aws.amazon.com/awsaccountbilling/latest/aboutv2/activating-tags.html). | Add the returned `role_arn` to `aws_roles`. |
| Azure | The [Azure module](deploy/gcp/azure-reader) creates a federated Entra app with [Cost Management Reader](https://learn.microsoft.com/en-us/azure/cost-management-billing/costs/assign-access-acm-data) on the subscription. | Map the subscription ID to `tenant_id` and the returned `client_id` in `azure_subscriptions`. |

Terraform grants the service account `roles/cloudsql.client` and `roles/secretmanager.secretAccessor` on the required secrets. Named viewers get [Cloud Run Invoker](https://docs.cloud.google.com/run/docs/securing/managing-access) (`roles/run.invoker`). Keep local credential files off the server.

### 3. Publish and start the dashboard

Load the [deployment kit](docs/deployment.md#load-and-check-the-kit) first. Use the `image_repository` Terraform output for `REPOSITORY` and its hostname for `REGION-docker.pkg.dev`. Once approved, mirror that image to Artifact Registry.

```sh
gcloud auth configure-docker REGION-docker.pkg.dev
IMAGE=$(cut -d= -f2 deploy/production.env)
docker tag "$IMAGE" "REPOSITORY:${IMAGE##*:}"
docker push "REPOSITORY:${IMAGE##*:}"
```

Set `image` in `terraform.tfvars` to `REPOSITORY@sha256:...` using the digest printed by Docker. Keep it set on later deployments. Replace `SERVICE_NAME`, `HOST_PROJECT` and `REGION` with the values from step 1.

```sh
terraform -chdir=deploy/gcp plan
terraform -chdir=deploy/gcp apply
gcloud run services proxy SERVICE_NAME --project HOST_PROJECT --region REGION --port 8098
```

Open [the authenticated dashboard](http://127.0.0.1:8098) and [check every source](http://127.0.0.1:8098/readyz). Wait for HTTP 200 and compare the same days and currencies in the provider consoles. The worker checks at startup and every six hours. Billing data normally refreshes about once a day.

## Reference

See the [inventory and API guide](docs/inventory.md), [billing configuration](examples/allocation.toml) and [Slack digest setup](deploy/gcp/README.md#optional-slack-bot). Preview the digest offline with `finops digest --demo`.

<details>
<summary>CLI commands, Docker Compose, Grafana, Slack and development</summary>

### Estimate by hour, day, week, month or year

Run one command per data source. Quote the range list in PowerShell.

```sh
go run ./cmd/finops estimate --demo --ranges "6h,3d,2w,1mo,1y"
go run ./cmd/finops estimate --gcp-project PROJECT_ID --gcloud
go run ./cmd/finops estimate --worker billing
```

The default ranges are `1h,1d,1w,1mo,1y`. Output is Markdown with separate totals per currency, owner, workload and expiry status. Add `--json` for per-item estimates. All ranges start at the same UTC instant. The monthly range ends on the same day next month, or its last day if shorter. A finite TTL stops the estimate at expiry. Use `ttl=infinite` to explicitly allow a workload to run for the entire range.

The GCP command reads VM and disk metadata with the active local gcloud login. Omit `--gcloud` to use Application Default Credentials. The built-in price list covers selected `us-central1` machines and disks. The command lists unpriced items separately and never runs a BigQuery job. The worker command reads stored multi-cloud billing rates using `FINOPS_DATABASE_URL`. See [tag conventions and estimation limits](deploy/gcp/README.md#choose-tags-before-collecting).

## ✨ Features

| Feature | AWS | Azure | GCP |
|---------|-----|-------|-----|
| **Cost Analysis** | ✅ Cost Explorer | ✅ Cost Management | ✅ Cloud Billing |
| **MoM Trends** | ✅ | ✅ | ✅ |
| **Budgets** | ✅ AWS Budgets | ✅ | ✅ |
| **Compute Summary** | ✅ EC2 | ✅ VMs | ✅ Compute Engine |
| **Audit** | ✅ Full | ✅ Stopped/Untagged | ✅ Stopped |
| **Exports** | CSV, JSON, PDF, S3, Slack | CSV, JSON, PDF | CSV, JSON, PDF |

### Key Capabilities

- **Multi-Cloud**: Run each cloud separately or aggregate all together
- **MoM Analysis**: Month-over-Month cost change tracking
- **FinOps Audit**: Untagged resources, stopped instances, unused volumes/EIPs
- **Multiple Auth**: CLI profiles, AssumeRole, WebIdentity (K8s), Service Principal, ADC
- **Temporal Integration**: Ready-to-use workflow activities for automation
- **Config File**: TOML, YAML, or JSON configuration support

## 🚀 Installation

### From Source

```bash
git clone https://github.com/BlZvi/finops-dashboard.git
cd finops-dashboard
make build
./bin/finops --help
```

### Using Go Install

From a checkout of the dashboard version you want, run

```bash
go install ./cmd/finops
```

The original `v1.0.0` tag predates the dashboard. For a published version, use the CLI archive that matches your platform on the [releases page](https://github.com/BlZvi/finops-dashboard/releases).

## 📖 Usage

### Single Cloud

```bash
# AWS (default)
finops

# Azure
finops --cloud azure --azure-subscription YOUR_SUBSCRIPTION_ID

# GCP
finops --cloud gcp --gcp-project YOUR_PROJECT_ID
```

### Multi-Cloud

```bash
# Aggregate all configured clouds
finops --cloud all \
  --profiles prod staging \
  --azure-subscription xxx \
  --gcp-project my-project
```

### Using Config File

```bash
# Use a config file
finops --config-file config.toml

# Example: config.toml
cat <<EOF > config.toml
cloud = "all"
profiles = ["prod", "staging"]
azure_subscription_id = "xxx"
gcp_project_id = "my-project"
report_type = ["pdf", "csv"]
EOF
```

### Advanced Examples

```bash
# View 6-month cost trend with MoM
finops --all --trend

# Run FinOps audit
finops -p prod -r us-east-1 --audit

# Export to PDF and send to Slack
finops --all --report-name monthly --report-type pdf --slack "#finops"

# Use AssumeRole for cross-account
finops --role-arns arn:aws:iam::123456789012:role/FinOpsReadOnly

# Use Web Identity (K8s/EKS)
finops --web-identity-token-file /var/run/secrets/token
```

## ⚙️ CLI Options

| Flag | Description |
|------|-------------|
| `--profiles, -p` | AWS profiles to use |
| `--regions, -r` | Regions to check for resources |
| `--all, -a` | Use all available AWS profiles |
| `--combine, -c` | Combine profiles from same account |
| `--time-range, -t` | Time range in days (0 = current month) |
| `--tag, -g` | Filter by tags (Key=Value) |
| `--trend` | Show 6-month cost trend |
| `--audit` | Run FinOps audit |
| `--cloud` | Cloud provider: `aws`, `azure`, `gcp`, or `all` |
| `--azure-subscription` | Azure subscription ID |
| `--azure-tenant` | Azure tenant ID |
| `--gcp-project` | GCP project ID |
| `--report-name, -n` | Report filename |
| `--report-type, -y` | Report types: csv, json, pdf |
| `--dir, -d` | Output directory |
| `--s3-bucket` | S3 bucket for upload |
| `--slack` | Slack channel |
| `--config-file, -C` | Config file path (TOML/YAML/JSON) |

## 📦 Using as a Library

```go
package main

import (
    "context"
    "fmt"
    "github.com/BlZvi/finops-dashboard/pkg/finops"
)

func main() {
    ctx := context.Background()

    // Single cloud client
    client, _ := finops.NewAWSClient(ctx, finops.AWSConfig{
        Profile: "production",
    })

    accounts, _ := client.GetAccounts(ctx)
    costData, _ := client.GetCostData(ctx, accounts[0].ID, finops.CostOptions{})

    fmt.Printf("Current cost: $%.2f\n", costData.CurrentPeriodCost)

    // Multi-cloud aggregation
    result, _ := finops.FetchMultiCloudData(ctx, finops.MultiCloudConfig{
        AWSProfiles:         []string{"prod", "staging"},
        AzureSubscriptionID: "xxx",
        GCPProjectID:        "my-project",
    })

    fmt.Printf("Total across clouds: $%.2f (%.1f%% MoM)\n",
        result.TotalCurrentCost, result.OverallMoM)

    // Get MoM summaries
    for _, s := range finops.GetMoMSummaries(result.All) {
        fmt.Printf("%s (%s): %.1f%% %s\n",
            s.Account, s.Cloud, s.MoMChange, s.TrendDirection)
    }
}
```

## 🔄 Temporal Integration

Use the FinOps dashboard as Temporal workflow activities:

```go
package main

import (
    "go.temporal.io/sdk/worker"
    "github.com/BlZvi/finops-dashboard/internal/temporal"
)

func main() {
    // Create Temporal worker
    w := worker.New(client, "finops-task-queue", worker.Options{})

    // Register activities
    activities := temporal.NewActivities()
    w.RegisterActivity(activities.GetCostData)
    w.RegisterActivity(activities.RunAudit)
    w.RegisterActivity(activities.GetAccounts)
    w.RegisterActivity(activities.GetComputeSummary)

    // Register workflows
    w.RegisterWorkflow(temporal.FinOpsReportWorkflow)
    w.RegisterWorkflow(temporal.ScheduledAuditWorkflow)

    w.Run(worker.InterruptCh())
}
```

### Available Activities

| Activity | Description |
|----------|-------------|
| `GetCostData` | Fetch cost data with service breakdown and trends |
| `RunAudit` | Run FinOps audit (stopped, untagged, unused) |
| `GetAccounts` | List cloud accounts/subscriptions/projects |
| `GetComputeSummary` | Get compute instance summary |

### Example Workflow Execution

```go
// Start the FinOps report workflow
run, _ := client.ExecuteWorkflow(ctx, options, temporal.FinOpsReportWorkflow,
    temporal.FinOpsReportInput{
        Clouds:              []string{"all"},
        AWSProfiles:         []string{"prod"},
        AzureSubscriptionID: "xxx",
        GCPProjectID:        "my-project",
        TimeRangeDays:       30,
        IncludeAudit:        true,
    })

var result temporal.FinOpsReportOutput
run.Get(ctx, &result)

fmt.Printf("Total: $%.2f, MoM: %.1f%%\n",
    result.TotalCurrentCost, result.OverallMoM)
```

## 🏢 Platform mode: store, dashboards, rules, AI

Besides the one-shot CLI above, `finops` can run as a small platform: it collects daily cost,
budgets and anomalies from many AWS/Azure/GCP accounts into PostgreSQL, shows them in Grafana,
applies budgets/anomaly monitors/report exports to target accounts, and answers questions with an LLM.

```
 clouds (read connections) --sync--> PostgreSQL --> Grafana (4 dashboards)
 clouds (write connections) <--rules--'     '----> `finops ai ask` (read-only role)
                       Slack / webhooks <--- sync.failed, sync.stale, budget.threshold, ...
```

### Quick start (Docker)

```bash
cd deploy
export POSTGRES_PASSWORD=...  FINOPS_GRAFANA_DB_PASSWORD=...  FINOPS_AI_DB_PASSWORD=...
export FINOPS_MASTER_KEY=$(docker run --rm finops:latest key generate)   # or: finops key generate
# local/testing, no SSO (viewer access on localhost only):
docker compose -f docker-compose.yml -f docker-compose.noauth.yml up -d --build
# SSO instead: -f docker-compose.oidc.yml  (needs GF_OIDC_* variables, see that file)
```

Postgres is not published to the host. Grafana, the health port (`/healthz`) and Grafana listen on
`127.0.0.1` (`GRAFANA_PORT`, `FINOPS_PORT`, `GRAFANA_BIND` change that). The `finops` container
applies migrations on start.

Then add a connection and sync (run the CLI in the container, or from a local build with the same
`FINOPS_DATABASE_URL` and `FINOPS_MASTER_KEY`):

```bash
finops connections add --cloud aws --name aws-default --method default_chain
finops connections test aws-default
finops sync --days 30
# Grafana: http://localhost:3000  (folder "FinOps")
```

| Variable | Purpose |
|---|---|
| `FINOPS_DATABASE_URL` | owner connection used by the CLI and the daemon |
| `FINOPS_AI_DATABASE_URL` | login as the read-only `finops_ai` role, used by `finops ai ask` |
| `FINOPS_MASTER_KEY` / `FINOPS_MASTER_KEY_FILE` | base64 32-byte key that encrypts stored secrets |
| `FINOPS_DB_SSLMODE`, `FINOPS_DB_HOST` | TLS mode and host:port Grafana uses (managed Postgres) |

### Commands

| Command | What it does |
|---|---|
| `finops db migrate` | apply migrations (also done by `serve`) |
| `finops db set-role-passwords` | enable login for the read-only roles (managed Postgres only) |
| `finops key generate` / `key rotate --yes` | new master key / re-encrypt all secrets with `FINOPS_NEW_MASTER_KEY` |
| `finops connections add\|import\|list\|test\|rm` | manage cloud connections (read and write are separate) |
| `finops sync [--connection N] [--days N]` | collect now (a manual sync also refreshes tags and anomalies) |
| `finops serve [--worker NAME]` | scheduled sync, rule reconciliation, report exports, `/healthz` |
| `finops pilot check -C examples/pilot.toml` | validate managed readers, schedules and inventory settings offline |
| `finops serve --dashboard --worker billing --load-allocations -C config.toml` | load keyless billing readers, sync optional inventory and serve the dashboard and `/readyz` |
| `finops dashboard [--demo \| --billing-csv daily.csv] [--inventory snapshot.json]` | local dashboard for billing history and inventory with no sync or migrations |
| `finops inventory --demo --out snapshot.json` | export example resources or specify authorized cloud targets |
| `finops lifecycle --inventory snapshot.json --id ID --action stop` | preview a single resource against the stop policy |
| `finops digest [--demo]` | preview the owner digest, with explicit Slack delivery available via `--send-to NAME` |
| `finops rules plan\|apply\|list\|rm\|run` | budgets, anomaly monitors, report exports (`examples/*.yaml`) |
| `finops savings list\|dismiss\|reopen` | savings backlog found by the daily audit |
| `finops slack report [--send\|--demo]` | print the daily report, or send it now |
| `finops notify add\|import\|list\|test` | Slack and signed-webhook channels |
| `finops ai ask "..."` | LLM with read-only tools and SQL |
| `finops iam render --cloud C --mode read\|write` | print the least-privilege policy |

`config.example.toml` has a `[[connections]]` example for every authentication method (default
chain, profile, keys, AssumeRole, role chain, web identity, GCP federation, organization discovery,
Azure secret/certificate/managed identity/workload identity/federation/CLI, GCP ADC/key/
impersonation/workload identity federation). Secrets in config files must be `env:VAR` or `file:/path`.

### Slack bot

For owner messages and optional cost questions, follow the [Slack setup guide](docs/slack.md). The bot records approvals. Cloud operations still require a separate operator command.

`finops serve` can post a daily report and answer questions in one channel. It uses Socket Mode, so
it needs no public address.

1. Create an app from [`deploy/slack/manifest.yaml`](deploy/slack/manifest.yaml) at
   <https://api.slack.com/apps> and install it.
2. Copy the bot token (`xoxb-...`). Under Basic Information, create an app-level token (`xapp-...`)
   with the scope `connections:write`.
3. Invite the bot to a channel. Everyone in that channel can read the costs; the bot refuses to
   answer anywhere else.
4. Add `[slack_bot]` to the config file (see `config.example.toml`), set `SLACK_BOT_TOKEN` and
   `SLACK_APP_TOKEN`, and start `finops serve --config-file config.toml`.

The report covers spend, a forecast, new anomalies, top movers, budgets running out, new savings and
sources with missing data. Mention the bot with `report`, `ttl [owner or project]`, `anomalies`,
`movers`, `budgets` or `savings`.

The TTL forecast carries the daily average of the last 7 days forward and stops each workload at its
TTL. It lists what still bills after its TTL and what has no valid TTL. It needs connections with
`billing_mode = "allocation"`, which collect owner, project and TTL.

With Docker Compose, mount the config file into the `finops` service and set
`command: ["serve", "--config-file", "/etc/finops/config.toml"]`.

### What the numbers mean

- **Cost metric** (`cost_metric`, default `amortized`): AWS `AmortizedCost`, Azure `AmortizedCost`;
  `actual` uses AWS `UnblendedCost` and Azure `ActualCost`. GCP is always net of credits.
  Changing it only affects newly collected days: run `finops sync --days 90` (or more) afterwards.
  The dashboards' "Data definition" table shows the metric and the date it took effect.
- **Currency** is stored per row, but the dollar tiles sum all rows. Check the "Data definition"
  table: if it lists more than one currency the totals mix them.
- **Tags**: only the keys in `cost_tag_keys` are collected (default Environment, Team, Owner,
  CostCenter). On AWS they must also be activated as cost allocation tags in billing. Tag and
  anomaly passes are billed per request on AWS, so scheduled runs repeat them at most every
  `slow_sync_interval` (23h, so a daily slot is not missed); the untagged totals refresh every run.
  Azure tag queries follow the same interval, because Cost Management limits queries.
  GCP labels are always lowercase, so `Team` also collects the label `team`.
- **Showback**: the Showback dashboard splits the bill by any collected tag, or by owner and project
  for `billing_mode = "allocation"`. Costs without the tag appear as "(untagged)".
- **Anomalies**: AWS uses Cost Anomaly Detection. GCP, Azure and `billing_mode = "allocation"` compare
  each of the last two complete days with the 14 days before it (`anomaly_min_impact`).
- **Late corrections**: each run rewrites the last 3 days, or back to 3 days before the last good
  sync after an outage. Restated older days need a larger `--days`.
- **AWS cost**: Cost Explorer is $0.01 per request. `sync_runs.billed_requests` records the
  requests of every run; `ce_requests_per_second` (default 5) throttles all accounts together.
- **BigQuery cost**: all projects of one connection share a single query per sync. The scan is limited
  to recent partitions when the export table is partitioned by ingestion time, `export_time` or
  `usage_start_time` (reading that needs `bigquery.tables.get`, part of `roles/bigquery.dataViewer`).
  Set the connection parameter `max_scan_gb` to fail, unbilled, instead of scanning more.
- **Budget alerts** are sent once per threshold and calendar month, and again when the limit changes.
- **Forecast and MoM** use complete days only. They are empty on the first of the month.

### Savings backlog

Once per `slow_sync_interval` the sync audits every account of a standard read connection and stores what
it finds, with owner, age and an estimated monthly cost. See the "FinOps - Savings" dashboard or
`finops savings list`.

- **Likely savings** include unused disks and IP addresses with a known price.
- **Review** includes gp2 to gp3 candidates, NAT gateways, old snapshots, stopped databases and VMs, and findings without prices.
- Azure and GCP check unattached disks and unused static IPv4 addresses. See [pricing assumptions](docs/savings-prices.md) before acting.
- A finding is resolved when a completed check no longer sees it. If a check fails, its findings stay
  open and the failure appears in the sync notes. `finops savings dismiss ID --reason "..."` hides a finding.
- The audit covers all regions, or the connection's `regions` if set. It needs the reader role from
  `iam/`; set `savings_audit = "off"` in the connection parameters for a cost-only role. Allocation
  connections are never audited.

### Health, alerts and workers

`/healthz` (port 8080) answers 200, or 503 when the database is down or an enabled read connection
has had no successful sync for `stale_after` (default: two sync intervals + 15 minutes). The
`finops` container's Docker healthcheck uses it. A `sync.stale` notification is sent once when a
connection goes stale and `sync.recovered` when it recovers, so a dead worker or an expired
credential does not go unnoticed. Failed individual syncs still raise `sync.failed`.

Connections can be pinned to a worker (`--worker NAME` on `connections add`, then
`finops serve --worker NAME` elsewhere). Workers need the same `FINOPS_MASTER_KEY` and network
access to the same Postgres. Postgres advisory locks keep two instances from running the same
sync, rule or report. Write connections and rules always run on the default instance.

### Backups and the master key

- The master key encrypts every stored cloud secret. **Back it up separately from the database**
  (Secret Manager or similar). A database dump without it cannot restore any connection.
- Dumps: `docker compose --profile backup up -d` writes a `pg_dump` into the `backups` volume every
  `BACKUP_INTERVAL_SECONDS` (default 1 day), keeping `BACKUP_KEEP` files (default 14). Copy them off
  the host. Restore into an empty database with `deploy/backup/restore.sh FILE`.
- Rotate the key: stop other instances, back up, then
  `FINOPS_NEW_MASTER_KEY=$(finops key generate) finops key rotate --yes` and restart everything with
  the new key. The rotation is one transaction: if any secret cannot be opened, nothing changes.
- Managed Postgres (Cloud SQL, RDS): use `-f docker-compose.external-db.yml`, run
  `finops db migrate && finops db set-role-passwords` once as the owner, and use
  `sslmode=require` (or `verify-full`).

### Least-privilege roles

`iam/terraform/{aws,azure,gcp}/{reader,writer}` and `iam/cloudformation/` (member roles and a
service-managed StackSet) create separate read and write identities. Writers can only touch
resources named `finops-*` and tagged `managed-by=finops-dashboard`, and upload reports only to
`finops/*` in one bucket. `finops iam render` prints the same action lists the code is tested
against.

### Status

Unit tests, an integration suite against PostgreSQL (`go test -tags integration ./internal/store/...
./internal/collector/...`) and the Docker build run in CI. Cloud collection, rule application,
notifications, the LLM providers and the cross-cloud federation methods have not been exercised
against live cloud accounts in CI.

## 🔐 Required Permissions

### AWS

```json
{
  "Version": "2012-10-17",
  "Statement": [{
    "Effect": "Allow",
    "Action": [
      "ce:GetCostAndUsage",
      "budgets:ViewBudget",
      "budgets:DescribeBudgets",
      "ec2:DescribeInstances",
      "ec2:DescribeRegions",
      "ec2:DescribeVolumes",
      "ec2:DescribeAddresses",
      "sts:GetCallerIdentity",
      "rds:DescribeDBInstances",
      "lambda:ListFunctions",
      "elasticloadbalancing:DescribeLoadBalancers"
    ],
    "Resource": "*"
  }]
}
```

### Azure

Required roles on the subscription:
- `Cost Management Reader`
- `Reader` (for VM enumeration)

### GCP

Required roles on the project:
- `roles/billing.viewer`
- `roles/compute.viewer`

## 📁 Project Structure

```
finops-dashboard/
├── cmd/finops/          # CLI entry point
├── internal/
│   ├── core/            # Cloud-agnostic types & interfaces
│   ├── providers/
│   │   ├── aws/         # AWS provider
│   │   ├── azure/       # Azure provider
│   │   └── gcp/         # GCP provider
│   ├── export/          # CSV, JSON, PDF, S3, Slack
│   ├── ui/              # Terminal UI (pterm)
│   └── temporal/        # Temporal activities & workflows
├── pkg/finops/          # Public API for embedding
└── config/              # Config file loading
```

## 🛠️ Development

```bash
# Run locally
make run ARGS="--all"

# Run tests
make test

# Run linter  
make lint

# Build for all platforms
make build-all
```

</details>

## Contributing

Use the [demo](#try-it-locally) to reproduce a problem without cloud credentials. For a bug report, include your version, the steps you took and what you expected. Use sample data in examples, logs and screenshots.

For a pull request, keep the change focused, add a test when behavior changes and run `go test ./...`. If Go dependencies change, run `python3 scripts/notices.py` and include the updated notices.

Report security issues [privately](SECURITY.md).

## License

FinOps Dashboard uses the [MIT license](LICENSE). The [third-party notices](THIRD_PARTY_NOTICES.txt) cover the Go components in the CLI and dashboard.
