# Cost checks for Terraform and test runs

`finops ci` reads local files and writes one JSON report to stdout. It never runs Terraform, contacts a cloud provider or modifies resources. You can try both examples from the repository root with Go installed.

## Review a Terraform plan

```sh
go run ./cmd/finops ci --plan examples/ci-plan.json --account sandbox --rates examples/ci-rates.json --policy examples/ci-policy.json --range 6h --max-usd 10 --check
```

This example replaces a VM and its root volume and adds a results disk. At the illustrative rates, continuous use for six hours costs $0.618 before and $1.284 after. The increase is $0.666. The new workload costs $0.876 if the VM and its root volume go away after four hours. The budget check uses the full $1.284 because this command does not enforce expiry.

In a pipeline with an existing saved plan, pipe [Terraform's JSON output](https://developer.hashicorp.com/terraform/cli/commands/show) to the installed CLI. The following Bash step expects an existing `tfplan`, a billing account in `FINOPS_ACCOUNT` and your approved local rates and policy. Keep shell tracing disabled. Terraform's JSON can contain secrets in plain text. Restrict access to the saved plan and avoid logging, publishing or committing it.

```bash
set -euo pipefail
terraform show -json tfplan |
  finops ci --plan - --account "$FINOPS_ACCOUNT" --rates rates.json \
    --policy policy.json --range 7d --max-usd 250 --check > cost-check.json
```

The estimator reads managed entries in [`resource_changes` from plan format 1.x](https://developer.hashicorp.com/terraform/internals/json-format). It includes unchanged entries in both sides, uses the appropriate side of creates and deletes, and counts a replacement once on each side. It skips data sources. Unsupported managed resources remain visible. Deferred, incomplete, errored or malformed plans fail. IDs like `[0] aws_instance` point to the zero-based change index. Reports omit plan addresses, variable values and raw tags.

Supply `--account` for plans without a known account, subscription or project. This value selects the account policy. Use `--location` when the region or zone is unknown. Both options override every supported resource, so only use them for plans sharing that scope. Split plans with different billing accounts when they lack per-resource account data.

### Match rates

Use the array format in [ci-rates.json](../examples/ci-rates.json). Supply an exact cloud, location, kind and class with a nonnegative `hourlyUSD` and a source. A disk rate can add `perGiBHourUSD`. Optional `discountPct` applies to the sum. Only use a zero rate when the resource is genuinely free. The example values are fictional.

| Terraform type | Location | Class in the price file |
| --- | --- | --- |
| `aws_instance` | Region or standard availability zone converted to region | Instance type such as `m5.large`. Market options add `/market`, then any non-default tenancy adds `/<tenancy>`. Supply a rate suitable for the actual image and license. |
| `aws_ebs_volume` | Same as EC2 | Volume type plus positive IOPS and throughput when present, for example `gp3/3000-iops/125-MBps`. |
| `azurerm_linux_virtual_machine`, `azurerm_windows_virtual_machine` | Azure location | Size, priority and OS, for example `Standard_D2s_v5/Regular/Linux`. |
| `azurerm_managed_disk` | Azure location | Storage account type and size, for example `Premium_LRS/128-GiB`. Append tier and `/bursting` when set. |
| `google_compute_instance` | GCP zone | Machine type, for example `n2-standard-2`. Spot or preemptible instances add `/spot`. |
| `google_compute_disk` | GCP zone | Disk type, for example `pd-balanced`. |

The estimator prices explicit inline EC2 root and EBS devices, Azure OS disks and GCP boot disks with initialization parameters. These components share the VM policy and schedule of expiry. Separately managed disks use their own policy. A reference to an existing boot disk adds no new disk. Unknown disk sizes or missing SKU rates leave that item unpriced. The estimate assumes running VMs and provisioned disks throughout the horizon. New or replacement resources start at analysis time. Existing relative TTLs need a known creation timestamp. Implicit charges, overlapping replacement time, data transfer, accelerators, software, taxes and unmodeled add-ons are outside this estimate.

## Estimate one Jenkins or SQA run

```sh
go run ./cmd/finops ci --inventory examples/ci-run.json --pipeline checkout-sqa --run-id 42 --range 6h --rates examples/ci-rates.json --check
```

Both selectors are required. The example selects one runner by its `job_name` and `build_number` aliases. Another pipeline with the same build number is excluded. The runner costs $1.20 over six hours of continued operation or $0.60 if it stops at its tagged expiry. Missing matches fail the command. Inventory estimates start at the snapshot timestamp. They project forward and cannot reconstruct historical charges or resources already removed.

For a Jenkins pipeline, tag the workload with `pipeline` and `run_id` (or `job_name` and `build_number`) and make an authorized snapshot available as `inventory.json`. This stage uses the prices already in the snapshot. You can also supply `--rates` for exact SKU overrides.

```groovy
stage('Check test cost') {
  steps {
    sh '''
      finops ci --inventory inventory.json --pipeline "$JOB_NAME" \
        --run-id "$BUILD_NUMBER" --range 6h --max-usd 20 --check
    '''
  }
}
```

## Interpret results and gate builds

- `knownRunUSD` is the subtotal for continuous use. `knownPlannedUSD` applies known TTLs and business hours. `changeUSD` and `plannedChangeUSD` compare the plan's after and before estimates. They are null for inventory or an incomplete side. Unpriced items have null amounts.
- Without gates, inspect `passed`, `policyViolations`, `unpriced`, `unsupported` and item issues in JSON. Invalid inputs always return a failing exit code.
- `--check` fails if either plan side lacks complete pricing or the resulting resources violate policy. Defaults require direct owner, project and TTL tags. [ci-policy.json](../examples/ci-policy.json) also requires a pipeline, run ID and a finite lifetime of at most eight hours. An `accounts` object can replace the default rule for specific account IDs.
- `--max-usd` independently fails on incomplete post-change pricing or when the resulting full-run amount exceeds the limit. A limit of zero is valid. These gates emit their report before exiting unsuccessfully.
