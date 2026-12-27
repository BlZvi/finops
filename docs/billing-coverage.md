# Service allocation and commitment coverage

## Enable service names for an allocation reader

For Cloud Run you can set `allocation_services = ["aws", "azure"]` in the Terraform inputs. In **Cost to expiry**, open a project for its net charges by service or search by service name. The API returns the same breakdown in each allocation line's `services` field.

On an AWS or Azure read connection with `billing_mode = "allocation"`, set `allocation_services = "true"` inside `[connections.params]`. The corresponding argument to `finops connections add` is `--param allocation_services=true`. Existing readers default to false. GCP already groups its export by service.

A normal approved sync replaces its time window atomically per account. Open the dashboard at `/#trends` and filter by service. Older rows keep “All services” until their dates are refreshed. The seven-day expiry estimate continues to group by owner, project and TTL across services. The dashboard reads stored data without provider calls.

- AWS uses the existing `ce:GetCostAndUsage` permission and active allocation tags. [Cost Explorer allows two grouping keys](https://docs.aws.amazon.com/aws-cost-management/latest/APIReference/API_GetCostAndUsage.html). The first query enumerates project and service pairs. Each pair needs a query for owner and TTL. For example, ten pairs require eleven requests before pagination. Tests of live connections also incur [Cost Explorer charges](https://aws.amazon.com/aws-cost-management/aws-cost-explorer/pricing/). Collection stops above 100 pairs or after 200 requested pages per account per service sync. SDK retries can add requests. Choose a smaller time window or less granular project tag if needed.
- Azure reuses the subscription's Cost Management Reader access. One additional [daily query](https://learn.microsoft.com/en-us/rest/api/cost-management/query/usage) groups by resource ID and service name, with any additional pages. A single owner can have several service charges. If multiple owners and services coincide on one resource, day and currency, the collector retains owner costs as “Unknown service” because the split is ambiguous. Missing service names use the same label. Project and TTL still require one matching value per identified resource.
- Both readers reconcile the detail amounts within the same day and currency. A failed query or differing owner and service balances aborts replacement. Independent breakdowns never add extra charges.

## Review a commitment snapshot

Coverage describes usage that received a benefit. It does not measure the fraction of a purchased plan consumed or recommend purchases. Amounts are independent of invoice totals. Compare percentages within each scope and unit. Missing observations and zero eligible usage give a null percentage. A known positive eligible amount with no covered usage gives 0%.

Preview without credentials or a database.

```sh
finops commitments --demo
finops dashboard --demo
```

Open [Insights](http://127.0.0.1:8080/#insights) and select **Commitments**. To view a saved report add `--commitments coverage.json` to the dashboard command. Supply a snapshot for the intended audience and scope. The report has its own inclusive UTC dates. It loads at startup. Regenerate it explicitly and restart with the new file when needed. Output defaults to JSON on stdout. `--out` requires a new path. Keep exports, account IDs and snapshots private.

### AWS Cost Explorer

Use a dedicated AWS reader with `ce:GetSavingsPlansCoverage` and `ce:GetReservationCoverage` on `*` in addition to access to Cost Explorer. No standard billing role is expanded. The command checks the caller account via STS before querying. Both requests filter `LINKED_ACCOUNT` to that account. To include an account, use credentials for that account. Running the following command makes **billed requests**. Use it only with approval.

```sh
finops commitments --aws-profile reader --aws-account 123456789012 --allow-billed --days 30 --out coverage.json
```

The command requests [Savings Plans coverage](https://docs.aws.amazon.com/aws-cost-management/latest/APIReference/API_GetSavingsPlansCoverage.html) across eligible services and [reservation coverage](https://docs.aws.amazon.com/aws-cost-management/latest/APIReference/API_GetReservationCoverage.html) for EC2 by default. To select another supported service use, for example, `--aws-reservation-service "Amazon Relational Database Service"`. Each result can span multiple billed pages. Missing daily observations leave the metric unavailable. The report divides total [on-demand-equivalent spend covered](https://docs.aws.amazon.com/savingsplans/latest/userguide/ce-sp-cr-metrics.html) by eligible USD spend for Savings Plans, and total reserved hours by total running hours for reservations. Do not add those measures together.

By default the window ends two days ago so the exclusive end precedes today. Use `--days 1` through `--days 365` and optional `--through YYYY-MM-DD` within Cost Explorer history.

### Azure cost details

Use one complete, uncompressed [Microsoft Customer Agreement cost details CSV](https://learn.microsoft.com/en-us/azure/cost-management-billing/automate/understand-usage-details-fields) and the [Microsoft FinOps toolkit commitment discount eligibility CSV](https://learn.microsoft.com/en-us/cloud-computing/finops/toolkit/open-data#commitment-discount-eligibility). Use cost management read access at the relevant scope to obtain the export. The import itself reads local files only.

```sh
finops commitments --azure-subscription SUBSCRIPTION_ID --azure-cost-details details.csv --azure-eligibility CommitmentDiscountEligibility.csv --days 28 --through 2026-02-28 --out coverage.json
```

The importer groups usage by subscription, meter category and billing currency. It requires `SubscriptionId`, `Date` (YYYY-MM-DD or US month/day/year), `ChargeType`, `MeterId`, `PricingModel`, `MeterCategory`, `BillingCurrency` or `BillingCurrencyCode`, and `paygCostInBillingCurrency`. The numerator is the PAYG equivalent of Savings Plan and reservation usage. The denominator adds on-demand usage on meters eligible for either benefit, counting each row once. Purchases, refunds, unused commitments, Flex Plan and Spot are excluded.

This is a combined coverage estimate. The catalog covers primary meter regions and changes over time. Unlisted on-demand meters are excluded, while actual covered usage is direct evidence of eligibility. An incomplete export or a catalog from another period can bias the result. Use a single complete export for the requested period, without overlapping or duplicate rows. The default through-date is yesterday unless AWS options are supplied too.
