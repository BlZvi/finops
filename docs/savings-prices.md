# Savings checks and public prices

## Review the scheduled audit

For the local dashboard, add `--unused-ips` to a GCP or Azure `inventory` command. This reads unused external IPv4 addresses in addition to the normal VM and disk inventory. Allow the IP permissions below. Azure IPs need a custom rate matching the exact inventory class, for example `public-ip/Standard/Regional`, with kind `IP`. GCP unused IPv4 addresses have a built-in estimate. Attached AWS gp2 disks are checked in the normal disk scan. Review findings under **Insights → Savings**. Use separate history directories if you change the scope.

Run `finops savings list` after the daily collector has read the configured accounts. Use `--all` for previously dismissed or resolved findings. The collector honors `savings_audit = "off"`. A failed check leaves earlier findings open for that check and scope. The collector never deletes, migrates or releases a resource. Confirm the owner, retention policy, backups, DNS dependencies, allowlists and failover requirements before acting.

| Check | Evidence and estimate | Additional reader permissions |
| --- | --- | --- |
| AWS gp2 migration | In-use gp2 only. Unattached disks appear separately. Estimates preserve peak throughput and IOPS and remain in review. | Existing `ec2:DescribeVolumes` |
| Azure managed disks | [Unattached](https://learn.microsoft.com/azure/virtual-machines/disks-find-unattached-portal) with no managing VM, including shared disk references. Check the regional performance tier. | `Microsoft.Compute/disks/read` |
| Azure public IPs | [Provisioned static IPv4](https://learn.microsoft.com/rest/api/virtualnetwork/public-ip-addresses/list-all) with no configuration, NAT gateway, prefix or linked resource. | `Microsoft.Network/publicIPAddresses/read` |
| GCP disks | [Ready disks](https://docs.cloud.google.com/compute/docs/reference/rest/v1/disks/aggregatedList) with no users. Only supported Iowa zonal classes use the built-in list rate. | `compute.disks.list` |
| GCP addresses | [Reserved external IPv4](https://docs.cloud.google.com/compute/docs/reference/rest/v1/addresses/aggregatedList) with no users or special purpose. The [unused address rate](https://cloud.google.com/vpc/pricing) is USD 0.01 per hour, or USD 7.30 over 730 hours. | `compute.addresses.list` |

The scheduled checks use local reference estimates. They never fetch public catalogs automatically. Unknown monthly savings, including Azure disk and IP prices, appear as `?` in the backlog and stay out of the likely savings total.

For standard us-east-1 zones the gp2 review uses [AWS reference prices](https://docs.aws.amazon.com/prescriptive-guidance/latest/optimize-costs-microsoft-workloads/ebs-migrate-gp2-gp3.html). It subtracts gp3 storage at USD 0.08 per GiB-month from gp2 at USD 0.10, then subtracts USD 0.005 per additional IOPS and USD 0.04 per additional MiB/s above 3,000 IOPS and 125 MiB/s. It preserves [gp2 peak performance](https://docs.aws.amazon.com/ebs/latest/userguide/general-purpose.html) up to 16,000 IOPS and 128 or 250 MiB/s. For example, 2,000 GiB at 6,000 IOPS and 250 MiB/s saves an estimated USD 20 per month. Nonpositive estimates are omitted. Other regions require local pricing. Check workload measurements, instance limits and discounts before migration.

## Generate inventory rates

For automatic refresh, add `--catalog-prices` to a live `finops inventory` command instead of `--rates`. The collector requests public quotes on the first scan, after 24 hours, and when new classes appear. It retains the cache only for that process. Unmatched items keep any supplied or built-in price, otherwise they stay unpriced. A catalog request failure prevents publication of that collection. Public catalog access is off by default.

The `prices` command is a separate, opt-in catalog download. Use a fresh [inventory](inventory.md) so the class strings distinguish special tenancy, pricing models and nonstandard tiers. For example, with authorized AWS reader credentials, replace the account number and run the following commands.

```sh
finops inventory --aws-account 123456789012 --aws-region us-east-1 --out inventory.json
finops prices --inventory inventory.json --out rates.json
finops inventory --aws-account 123456789012 --aws-region us-east-1 --rates rates.json --out priced.json
finops dashboard --inventory priced.json --addr 127.0.0.1:8097
```

Open [Resources](http://127.0.0.1:8097/#resources). Each output file must be new. The last inventory command rereads the provider and can encounter new classes. Check price sources and unpriced coverage. Use the same flow for Azure, GCP or a combined snapshot.

| Public source | Supported USD list prices |
| --- | --- |
| [AWS Price List regional CSV](https://docs.aws.amazon.com/awsaccountbilling/latest/aboutv2/using-the-aws-price-list-bulk-api-fetching-price-list-files-manually.html) | Shared on-demand EC2 Linux/UNIX and Windows without bundled software. EBS gp2, st1, sc1 and gp3 with explicit IOPS and throughput. Regional EC2 downloads can be large. |
| [Azure Retail Prices](https://learn.microsoft.com/rest/api/cost-management/retail-prices/azure-retail-prices) | Regular Linux or Windows VM consumption and [standard disk tiers](https://learn.microsoft.com/azure/virtual-machines/disks-types) for Premium SSD, Standard SSD and Standard HDD. Disk prices cover capacity only. |
| [Google Cloud Billing Catalog](https://docs.cloud.google.com/billing/docs/reference/rest/v1/services.skus/list) | [E2 and N2 standard](https://docs.cloud.google.com/compute/docs/general-purpose-machines) CPU and memory, plus zonal pd-standard, pd-balanced and pd-ssd. Supply a restricted Cloud Billing API key in `GOOGLE_CLOUD_BILLING_API_KEY`. The command sends it in a header only to Google. |

The command sends pricing dimensions to the catalogs. It excludes account IDs, resource names and tags. AWS and Azure public price queries need no credentials. Requests have a ten-minute overall timeout. Use `--discount-pct 10` only if a uniform 10 percent discount applies to every generated rate. The inventory applies it once to the combined fixed and capacity charges. Monthly rates use 730 hours. Prices exclude additional license charges, data transfer, usage fees, taxes, credits and negotiated commitments.

Rates match the exact cloud, location, kind and class. Missing components, ambiguous meters and unsupported classes such as spot VMs are listed on stderr. By default these gaps prevent output. `--allow-partial` writes only the matches if any exist. A failed download always stops generation. For omitted classes the inventory keeps its existing behavior, including built-in Iowa rates where available. Review [custom rates](../examples/inventory-rates.json) before adding missing classes.
