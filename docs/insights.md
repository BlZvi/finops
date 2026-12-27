# Cost insights

Run `go run ./cmd/finops dashboard --demo --addr 127.0.0.1:8097` and open [Insights](http://127.0.0.1:8097/#insights). The example includes 32 snapshots, sample usage, two currencies, a savings record and commitment reports. No cloud connection is needed.

For your own data, use [local credentials or a reader identity](../README.md#use-your-own-data-locally). Start with the sources you already have. Missing bills, rates, metrics and commitments are shown separately.

## Compare inventory

Keep one directory per set of accounts, regions and resource types. This example reads two GCP projects every six hours. Only run it for authorized targets.

```sh
finops inventory --gcloud --gcp-project project-a,project-b --history-dir tmp/history --interval 6h
```

In a second terminal, start the dashboard. Omit `--billing-csv charges.csv` if you only have inventory. To use synced allocations instead, replace the CSV flag with `--worker billing` and set `FINOPS_DATABASE_URL`.

```sh
finops dashboard --history-dir tmp/history --billing-csv charges.csv --addr 127.0.0.1:8097
```

- **Changes** compares the latest collection with the preceding one or a baseline you select. Each amount uses the recorded hourly rate times 24. A missing item might have moved out of scope.
- **Environments** groups by cloud, account, project, environment and stack. Select an hour, day, week, calendar month or year for a TTL-adjusted estimate. Add `pipeline` and `run_id` for CI runs. See [CI checks](ci.md).
- **Tag policy** shows the percentage of resources passing all rules in each account and team. The cost outside policy uses priced resources only. A missing team goes into **Unassigned**.
- **Savings** shows idle disk and IP charges and potential gp2 migrations. Use `--unused-ips` on GCP or Azure inventory to include unused public addresses. See [rates and checks](savings-prices.md).

Omit `--interval` for one collection. With an interval, a failed cycle logs an error and retries after the delay. Stop with Ctrl+C. The collector publishes complete JSON files using filesystem hard links. Use a private local directory on a filesystem that supports links. Refresh reads up to 366 recent `snapshot-*.json` files. Leave published files unchanged and manage disk retention separately. Keep demo and real snapshots in different directories. Restart the dashboard to change other inputs.

For tag rules, add `--policy examples/insights-policy.json`. The default requires direct `owner`, `project` and `ttl`. An account entry replaces the default rule. Set `allowInherited` to accept defaults. A positive `maxTTLHours` requires a finite expiry and a verifiable creation time. The policy checks the original lifetime. See the [key and alias list](inventory.md#inventory-tags) and [Slack owner messages](slack.md).

## Compare charges and verify changes

Under **Bill drivers**, compare two adjacent 7, 30 or 90 day windows. Pick a completed UTC end date. Each row shows the difference in recorded net costs by cloud, account, service, project, owner and currency. Review missing days and credits before drawing conclusions. Enable [AWS and Azure service detail](billing-coverage.md) when needed. The same guide covers importing `--commitments coverage.json` for **Commitments**.

**Inventory vs. bill** integrates the observed hourly rate until the next collection, for at most 26 hours per observation. It includes only fully priced 24-hour UTC days with matching account and USD charges. The difference can include discounts, credits, changes between collections or services outside inventory. Demo inventory never reconciles to real bills.

To track an action already taken, supply `--remediations changes.json` with a JSON array. Use a unique name and the exact billing account, service and currency. Owner and project are optional filters.

```json
[{"name":"Resize checkout database","day":"2026-12-10","cloud":"aws","account":"123456789012","currency":"USD","service":"Amazon RDS","owner":"platform","project":"checkout","expectedWeekly":42}]
```

**Savings** compares the seven complete days before and after the change, skipping the day itself. Missing days stay unverified. A zero charge counts when explicitly reported. The difference is an observation and can include unrelated changes. The lookback covers 180 days ending on the selected billing date.

## Rightsizing

The native inventory collectors read VMs and disks. Add a database using `--supplement extra.json` on the inventory command. A supplement can also provide `pods` and `podAsOf`. Keep each resource ID unique across the collection.

```json
{"resources":[{"id":"checkout-db","name":"checkout-db","cloud":"azure","account":"test","location":"eastus","kind":"Database","class":"large","state":"running","created":"2026-10-01T00:00:00Z","hourlyUSD":0.44,"priceSource":"Example","tags":{"owner":"platform","project":"checkout","ttl":"120d"}}]}
```

Use the [Prometheus range API](https://prometheus.io/docs/prometheus/latest/querying/api/#range-queries) or supply an equivalent JSON file. The default query for each metric expects a recording rule named `finops_usage_percent` with `resource_id` matching the inventory ID and `metric` set to `cpu`, `memory` or `filesystem`. Each timestamp should identify the start of the UTC hour containing the peak percentage. Use `--cpu-query`, `--memory-query` and `--filesystem-query` for custom expressions. An empty query skips a metric. Set `FINOPS_PROMETHEUS_TOKEN` for bearer authentication. Use HTTPS or loopback.

```sh
finops metrics --prometheus https://metrics.example.com --days 30 --alternatives alternatives.json --out usage.json
finops dashboard --history-dir tmp/history --usage usage.json --addr 127.0.0.1:8097
```

The optional `alternatives.json` array lists approved candidate sizes. Ratios mean new capacity divided by current capacity. The candidate rate must be lower than the observed rate. These numbers are illustrative.

```json
[{"id":"checkout-db","fromClass":"large","class":"medium","hourlyUSD":0.22,"cpuRatio":0.5,"memoryRatio":0.5}]
```

An offline usage file has the following shape. Supply one record per metric for every complete hour. A single pair is insufficient for a recommendation.

```json
{"samples":[{"id":"checkout-db","at":"2026-12-01T10:00:00Z","metric":"cpu","value":11},{"id":"checkout-db","at":"2026-12-01T10:00:00Z","metric":"memory","value":21}],"alternatives":[]}
```

The dashboard looks back 7–30 days from the latest snapshot. It takes the maximum of duplicate readings and requires at least 80% of hours plus a reading in the last four hours. VMs and databases require paired CPU and memory. Candidate CPU and memory must remain at or below 65% and 70% at p95 and 90% at peak after scaling. Possible savings assume continuous operation. Verify I/O, bursts, availability and application limits separately. Filesystem growth compares the first and final day averages with at least 18 readings on both days. Time to full extrapolates that trend.

## Personal logins

On a loopback dashboard, create a file such as `viewers.json`. Each username maps to an exact owner value. Supply a unique secret of at least 16 characters through the named environment variable. The monthly USD budget is optional.

```json
{"alex":{"owner":"Alex Chen","passwordEnv":"FINOPS_ALEX_PASSWORD","monthlyBudgetUSD":2500}}
```

```sh
finops dashboard --demo --viewers viewers.json --addr 127.0.0.1:8097
```

The browser prompts for HTTP Basic credentials. Use only on loopback or behind a TLS proxy that forwards the credentials and sets an upstream loopback Host header. The API filters inventory and billing before aggregation. Personal accounts cannot access account-wide commitments, shared pod details or connection lists. The budget uses recorded USD charges across all accounts from the first of the month through the selected date. The balance stays blank if any date has no USD charge. Select **All accounts** to see the budget.

Only use this feature where owner tags are trusted and controlled. It relies on the owner value across all accounts, including inherited inventory ownership. Exclude conflicting owners and keep separate datasets for unrelated organizations. These logins are independent of Cloud Run IAM and Slack membership.

## Read the API

```sh
curl 'http://127.0.0.1:8097/api/v1/insights?window=7d&usageDays=14&range=1mo'
curl 'http://127.0.0.1:8097/api/v1/resources?pipeline=checkout&run_id=842'
```

Use `cloud` or `account` to narrow the response. `compare` is the zero-based index of a previous observation. Check `billingError` and unpriced counts before using totals. The same optional inputs work with `serve --dashboard`, which also runs the configured sync jobs. Keep all files within the intended audience's scope.
