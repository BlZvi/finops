# One FinOps service for multiple accounts

Run one IAM-protected Cloud Run service with the dashboard, API and scheduled `billing` worker. It uses one attached Google service account and a dedicated Cloud SQL PostgreSQL 16 database. The deployment team owns the Terraform states, image mirror, access grants and cloud charges.

**Using a prepared kit?** Follow [Deploy FinOps](deployment.md) to check the packaged image, then skip straight to planning. The same kit supports a separate single-VM Compose deployment.

## Check the source first

From the repository root with Go 1.27.5 or newer, run

```sh
go run ./cmd/finops pilot check --config-file examples/pilot.toml
go run ./cmd/finops dashboard --demo --addr 127.0.0.1:8097
```

Expect four example billing sources, three inventory sources and two AWS regions. The first command validates a file without accessing any account or database. Go may download dependencies on the first build. The second serves sample data at [localhost](http://127.0.0.1:8097). Stop with Ctrl+C.

## Plan the pilot

1. Pick a dedicated host project, region, service name and viewer group. **Every authorized viewer can see every configured account**, including resource names and selected tags. Use separate deployments for groups that must be isolated. Review inherited Cloud Run access too.
2. Start with two small accounts that have recent bills and a known tagged workload. Record the expected daily total, currency and owner for each. Agree on `owner`, `project` and `ttl`. Prefer an absolute expiry date if creation time is uncertain. Billing estimates anchor relative TTL to the first observed billing day, which may be later than creation.
3. Copy [terraform.tfvars.example](../deploy/gcp/terraform.tfvars.example) to `deploy/gcp/terraform.tfvars`. Use the [deployment instructions](../deploy/gcp/README.md#before-provisioning) for exact commands. Bootstrap with only the host details, then configure target readers using the numeric `google_subject` output. Use a separate protected Terraform state for every AWS account and Azure subscription. Keep passwords in a secret store.
4. Review the target and host plans. After approval, copy the tested Linux amd64 image into Artifact Registry and pin its destination digest. The host module generates the mounted JSON from Terraform inputs. [pilot.toml](../examples/pilot.toml) shows the equivalent settings for manual operation. Editing the example alone has no effect on Cloud Run.

| Target | Required billing input | Optional inventory settings |
| --- | --- | --- |
| GCP | `gcp_exports` maps each project ID to a BigQuery export or authorized view. A shared table grants access beyond the project filter. | Add selected IDs to `inventory.gcp_projects`. The host module grants project metadata and Compute Engine [instance](https://docs.cloud.google.com/compute/docs/reference/rest/v1/instances/aggregatedList) and [disk](https://docs.cloud.google.com/compute/docs/reference/rest/v1/disks/aggregatedList) list permissions. Confirm the source APIs are enabled. |
| AWS | Use [aws-reader](../deploy/gcp/aws-reader) for each member and add its ARN to `aws_roles`. Enable Cost Explorer and activate the tag keys. | Set `inventory_regions` in that reader and the identical region list under `inventory.aws_regions["123456789012"]` on the host. The policy limits [EC2 instance and volume reads](https://docs.aws.amazon.com/service-authorization/latest/reference/list_amazonec2.html) to these regions. |
| Azure | Use [azure-reader](../deploy/gcp/azure-reader) for each subscription. Map the subscription to its tenant and app client ID in `azure_subscriptions`. | Set `inventory = true` in that reader and add the subscription to `inventory.azure_subscriptions` on the host. This adds [VM and disk reads](https://learn.microsoft.com/en-us/azure/role-based-access-control/permissions/compute). |

Inventory is off by default. For unused external IPv4 checks, set `inventory.unused_ips = true` on the host and `unused_ips = true` on each enabled Azure reader. This includes [GCP address lists](https://docs.cloud.google.com/compute/docs/reference/rest/v1/addresses/aggregatedList) and [Azure public IP reads](https://learn.microsoft.com/en-us/azure/role-based-access-control/permissions/networking). The managed service has no permission to stop or delete workloads.

## Control cost and scope

- The first successful scheduled billing import requests seven complete UTC days. Set `initial_billing_days` to 7–365 before adding a source to request more history. Later refreshes replace the latest seven complete days. Increasing this setting later leaves existing sources unchanged. Provider limits and available history still apply.
- Set `max_scan_gb` to an approved whole GiB limit **per BigQuery job**. Zero leaves it unlimited. [Service breakdown](billing-coverage.md) on AWS and Azure is opt-in. Review AWS query counts before enabling it. Repeated manual syncs may incur additional charges.
- VM and disk forecasts need prices. Use `inventory_rates` with the fields in [the example](../examples/inventory-rates.json), or enable `inventory.catalog_clouds` for selected AWS and Azure inventory. Built-in GCP rates cover selected Iowa classes. Review `unpriced` counts before using totals. Missing prices are excluded from the estimate.
- The dashboard reads saved data. Startup and six-hourly checks refresh inventory and check whether billing is due. A 23-hour minimum normally yields one billing refresh a day. Rightsizing needs [usage data](insights.md) and commitment coverage needs a [separate report](billing-coverage.md). Kubernetes pods are a separate import. Keep [Slack](slack.md) disabled until the workspace and recipients are approved.

## Accept the rollout

Start the authenticated proxy from the deployment guide. Check the following through the proxy on port 8098.

| Check | Expected result |
| --- | --- |
| [Readiness](http://127.0.0.1:8098/readyz) | HTTP 200, `ready=true`, one entry per source. Billing must have a successful recent sync and a row within the last seven complete days. Enabled inventories must be fresh. |
| [Trends](http://127.0.0.1:8098/#trends) and [allocations](http://127.0.0.1:8098/api/v1/allocations) | Match two accounts to their provider consoles for the **same complete dates, currency and metric**. Check one tagged group and one untagged charge. |
| [Resources](http://127.0.0.1:8098/#resources) and [Insights](http://127.0.0.1:8098/#insights) | If enabled, confirm resource counts by account and region, ownership, price source, expiry and the next scheduled snapshot. |
| Access | A viewer can open the dashboard. A request without a permitted identity is denied. No owner messages or cloud changes occur with default inputs. |

`/readyz` returns 503 during startup or when data needs review. `pending` means no completed result, `empty` means no recent billing rows, `stale` means outside the freshness window (36 hours by default). For `error` or `partial` inspect the affected reader, IAM, query limits, restricted logs and `sync_runs`. A genuinely quiet account can stay empty. Check it manually. Treat this endpoint as a data check, never a restart trigger.

## Recovery and removal

A failed inventory scan retains the last complete snapshot for the entire selection. Billing runs independently. Only matching inventory scopes are restored after restart. The database retains up to 120 successful snapshots per worker. The in-memory history is limited to approximately 48 MiB of serialized snapshots. Each individual scan must fit within 48 MiB. Start small and check memory before expanding.

To remove a source, remove it from the inventory selection and billing inputs, apply the reviewed changes and revoke any separate target trust. History remains in the database and backups. For rollback, restore the previous image digest **and** matching inputs and review the plan. Keep the database and backups. Clearing the image on an existing deployment requests deletion of runtime resources.
