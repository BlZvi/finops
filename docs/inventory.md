# Resource explorer and cost API

Open the [local explorer](http://127.0.0.1:8097/#resources) after starting the dashboard. For an offline example with all three providers, run the following from the repository root.

```sh
go run ./cmd/finops dashboard --demo --addr 127.0.0.1:8097
```

## Collect an inventory

Use only authorized targets. The CLI reads the metadata of named VMs and disks. It requires a new output path on every export. Omit `--out` for JSON on stdout. Keep snapshots and audit logs private. They include identifiers, cost estimates and ownership tags.

```sh
finops inventory --gcloud --gcp-project example-project --out gcp.json
finops inventory --aws-account 123456789012 --aws-region us-east-1,us-west-2 --aws-profile reader --rates rates.json --out aws.json
finops inventory --azure-subscription 00000000-0000-0000-0000-000000000001 --rates rates.json --out azure.json
finops dashboard --inventory gcp.json --addr 127.0.0.1:8097
```

Combine the target flags in one command for a combined file. The GCP project and Azure subscription flags accept lists. The AWS collector checks the caller account before reading any requested region. A failed read aborts the export.

| Target | Reader | Coverage |
| --- | --- | --- |
| GCP | Application Default Credentials or `--gcloud` | Project labels and creation time, Compute Engine instances and disks |
| AWS | AWS SDK credentials or `--aws-profile` | STS caller identity, EC2 instances and EBS volumes |
| Azure | Azure SDK credentials | VM inventory with power state and managed disks |

Additional kinds such as images and repositories can be supplied as priced records in JSON. Pod metadata and shares also require a separate source. The inventory CLI does not collect these automatically. The [trust guide](../deploy/gcp/README.md) covers scheduled billing readers and their permissions separately.

`--inventory FILE` loads one snapshot at startup. For new data on refresh use [snapshot history](insights.md). Add `--billing-csv charges.csv` or configure the database and a billing worker to include actual charges. Files are visible to every viewer by default. Supply only data in the intended worker's scope. Bind to loopback or restrict access through IAM. Optional [personal logins](insights.md#personal-logins) restrict both the UI and API.

## Costs and time

Start with [the rate file structure](../examples/inventory-rates.json) and replace every illustrative amount and source. Match the exact `cloud`, `location`, `kind` and `class` from the exported inventory. Use an hourly base price plus an optional per-GiB hourly rate. The model applies `discountPct` to their sum. AWS and Azure require matching or supplied rates. GCP has a limited built-in Iowa rate table. Unsupported items have a null rate and are excluded from cost totals. A stopped Azure VM still counts as allocated until deallocation. Disk charges continue independently.

The **current rate** scenario holds state constant. The **TTL plan** caps usage at expiry and applies the optional VM schedule. **Optimized** also removes flagged costs for explicitly unprotected, unmanaged development or test resources. Review detached disks and their dependencies before deciding whether any savings are realistic. The budget date assumes a constant rate and requires complete prices.

Forecasts start at the UTC snapshot time. Use positive whole numbers with `h`, `d`, `w`, `mo` or `y` up to five years. Calendar months clamp to the last day when necessary. For historical charges use **Billing trends**. Daily charges remain separate by currency. The stacked service chart shows positive amounts. The table includes net charges and credits.

A FOCUS CSV needs `ChargePeriodStart`, `ProviderName`, `SubAccountId` or `BillingAccountId`, `BillingCurrency` and `BilledCost`. The reader also accepts `ServiceName` and `Tags` as a JSON object of string values. It uses the UTC start day, preserves credits and ignores `EffectiveCost`. Use nonoverlapping daily or hourly records. Do not combine duplicate exports. The [normalized daily CSV](../deploy/gcp/README.md#billing-history) also works.

## Inventory tags

Keys are case insensitive. Spaces and hyphens normalize to underscores. Resource tags override inherited defaults for attribution. The detail view shows the source of each value. The scheduled billing connectors use the configured allocation keys in [allocation.toml](../examples/allocation.toml).

| Key | Aliases or accepted values |
| --- | --- |
| `owner` | `uc_owner`, `created_by`, `creator` |
| `project` | `uc_project`, `workload` |
| `team` | `team_name`, `owner_group` |
| `stack` | `environment_id`, `deployment_id` |
| `pipeline` | `job_name`, `ci_project_path` |
| `run_id` | `build_id`, `build_number`, `ci_pipeline_id`, `jenkins_build`, `test_run` |
| `environment` | `env`, `stage` |
| `cost_center` | `costcenter` |
| `managed_by` | `managedby` |
| `ttl` | `uc_ttl`, `time_to_live`. Examples include `72h`, `2w`, `1mo`, `infinite` and absolute dates |
| `expires_at` | `expiry`, `expiration`. Use a UTC date, RFC 3339 timestamp or Unix seconds or milliseconds |
| `schedule` | `business-hours` means Monday through Friday from 09 to 17 UTC |
| `protected` | `do_not_stop` |
| `on_expiry` | `stop` opts an otherwise eligible VM into review |

Relative TTLs require a creation time. Inherited relative TTLs use the parent creation time. Use an absolute expiry for EC2 because a launch timestamp can change after restart. Missing, conflicting, invalid and infinite expiry policies keep the full horizon in the estimate, subject to scheduling. The API reports each status.

For Kubernetes, add `podAsOf` and a `pods` array to the snapshot. Use `cloud`, `account`, `cluster`, `namespace`, `name` and `state`. To allocate costs, match `nodeId` to a VM with the same cluster and supply `cpuShare` and `memoryShare` as fractions of its allocatable capacity. Allocation uses the mean of the two shares. Totals above capacity are rejected. Remaining node cost stays unallocated. Node VMs already count toward the resource total.

## Integrate with the API

The [OpenAPI description](http://127.0.0.1:8097/api/v1/openapi.json) is served by the same process. The API reads the same data as the UI.

```sh
curl 'http://127.0.0.1:8097/api/v1/forecast?range=2w&budget=500'
curl 'http://127.0.0.1:8097/api/v1/resources?cloud=aws&kind=VM'
curl 'http://127.0.0.1:8097/api/v1/costs?range=30d&currency=USD'
curl -H 'Content-Type: application/json' -d '{"quantity":4,"hourlyUSD":0.15,"range":"1mo","ttl":"72h"}' http://127.0.0.1:8097/api/v1/estimate
```

Use `owner=` for unassigned inventory. URL-encode the complete resource ID as a single path segment when reading details. The history API accepts `7d`, `30d`, `90d` and `12mo`. The anomalies endpoint compares each day to seven preceding recorded days in the same currency and flags increases of at least 50 percent. Gaps suppress the comparison.

## Lifecycle review

The UI and HTTP API can only preview. A preview contains the policy blockers and a Slack draft. No scheduler executes these previews.

```sh
finops lifecycle --inventory gcp.json --id EXACT_RESOURCE_ID --action stop
finops lifecycle --inventory gcp.json --id EXACT_RESOURCE_ID --action extend --duration 24h
```

The separate operator command requires `--execute`, a repeated `--confirm-id`, a local `--audit` JSONL path and a non-demo snapshot at most 15 minutes old. A notification or extension request requires a named existing Slack bot channel via `--send-to`. The extension is a proposal. It does not edit cloud tags.

Stopping requires a separate `--executor` role ARN, managed identity client ID or impersonated service account. The command rereads the provider and checks the reviewed resource identity, tags and current eligibility. Only running unmanaged VMs with a finite expired TTL, a direct owner, environment `dev`, `test` or `sqa`, direct `protected=false` and direct `on_expiry=stop` qualify. Conflicts and protective parent policies block the action. This command may interrupt a workload. It requests a stop or Azure deallocation without deleting disks. A submitted request still requires verification in the provider. Keep write permissions off billing readers.
