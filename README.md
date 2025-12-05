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
