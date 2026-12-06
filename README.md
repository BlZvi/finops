# FinOps Dashboard

**Multi-cloud FinOps Dashboard** - Cost monitoring, auditing, and reporting for AWS, Azure, and GCP.

## ✨ Features

| Feature | AWS | Azure | GCP |
|---------|-----|-------|-----|
| **Cost Analysis** | ✅ Cost Explorer | ✅ Cost Management | ✅ Cloud Billing |
| **MoM Trends** | ✅ | ✅ | ✅ |
| **Budgets** | ✅ AWS Budgets | ⏳ | ⏳ |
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

```bash
go install github.com/BlZvi/finops-dashboard/cmd/finops@latest
```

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
 clouds (read connections) --sync--> PostgreSQL --> Grafana (3 dashboards)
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
| `finops rules plan\|apply\|list\|rm\|run` | budgets, anomaly monitors, report exports (`examples/*.yaml`) |
| `finops notify add\|import\|list\|test` | Slack and signed-webhook channels |
| `finops ai ask "..."` | LLM with read-only tools and SQL |
| `finops iam render --cloud C --mode read\|write` | print the least-privilege policy |

`config.example.toml` has a `[[connections]]` example for every authentication method (default
chain, profile, keys, AssumeRole, role chain, web identity, GCP federation, organization discovery,
Azure secret/certificate/managed identity/workload identity/federation/CLI, GCP ADC/key/
impersonation/workload identity federation). Secrets in config files must be `env:VAR` or `file:/path`.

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
  `slow_sync_interval` (24h); the untagged totals refresh every run.
- **Late corrections**: each run rewrites the last 3 days. Restated older days need a larger
  `--days`.
- **AWS cost**: Cost Explorer is $0.01 per request. `sync_runs.billed_requests` records the
  requests of every run; `ce_requests_per_second` (default 5) throttles all accounts together.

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

## 📄 License

MIT License - see [LICENSE](LICENSE) for details.
