# Slack owner reviews and cost questions

Preview both formats offline. These commands use sample charges and need no database, Slack tokens, provider credentials or AI key.

```sh
go run ./cmd/finops slack report --demo
go run ./cmd/finops slack reminders --demo
```

The daily report and fixed commands continue to work independently. Scheduled owner messages and AI questions both default to off. **Slack cannot stop a VM, edit tags, hide a savings finding or approve a cloud operation for execution.** Its buttons record owner decisions for an operator.

## Connect one workspace

For the [Cloud Run pilot](pilot.md), owner reminders use stored bills by default. Add `inventory_reminders = true` inside the Terraform `slack` block to include the last complete inventory. This also requires `owner_reminders = true`, a workspace, an owner map and at least one inventory target. The equivalent configuration file setting is `inventory = "managed"` inside `[slack_bot]`. Preview from a trusted runner connected to the same database with `finops slack reminders --worker billing --inventory managed --config-file config.toml`.

1. Create or update the app from the [manifest](../deploy/slack/manifest.yaml), install it in the intended workspace and invite it to the private cost report channel. Everyone in that channel can read the daily report and use the ordinary report commands. Keep it internal.
2. Enable [Socket Mode](https://docs.slack.dev/apis/events-api/using-socket-mode/) and interactivity. Give the app-level token `connections:write`. The bot needs `app_mentions:read`, `chat:write` and, for [opening a DM](https://docs.slack.dev/reference/methods/conversations.open/), `im:write`. Reinstall after adding permissions. No public request endpoint is needed.
3. Set `FINOPS_DATABASE_URL`, `SLACK_BOT_TOKEN` (xoxb) and `SLACK_APP_TOKEN` (xapp) through the service environment or secret store. Use the two tokens from the same app. The service applies migrations on startup. For a separate CLI installation, the database owner must apply migration 0009 with `finops db migrate` before sending or reading decisions.
4. Add this section to a trusted configuration file and replace every example ID. A workspace URL contains the T and C IDs. Copy each member ID from the member's Slack profile.

```toml
[slack_bot]
team_id = "T0123456789"
channel = "C0123456789"
bot_token = "env:SLACK_BOT_TOKEN"
app_token = "env:SLACK_APP_TOKEN"
owners = { "Maya Patel" = "U0123456789", "platform" = "U9876543210" }
owner_reminders = false
reminder_schedule = "15 * * * *"
reminder_lead = "72h"
# inventory = "snapshot.json"
# policy = "policy.json"
```

Owner values match exactly, including case. Each mapping applies to every account in this database. Only map a value if its recipient may see that owner's data across those accounts. Unknown and blank owners are skipped. No tag is used directly as a Slack ID. Inventory messages require a direct, unambiguous owner. There is no channel fallback.

## Preview and schedule owner messages

```sh
finops slack reminders --config-file config.toml
finops slack reminders --config-file config.toml --inventory snapshot.json --policy policy.json
finops slack actions --limit 50
```

Previews show candidates before delivery deduplication and make no Slack calls. To send a reviewed batch, explicitly add `--send`. Run `finops serve --config-file config.toml` to listen for button clicks. This also runs the normal configured synchronization and report jobs, which can incur charges. To schedule DMs, set `owner_reminders = true` before starting the service. The default schedule runs hourly at minute 15 in server time. The schedule rereads the optional inventory and policy files each time.

| Notification | Trigger | Owner response |
| --- | --- | --- |
| Expiring | Positive recent allocation rate and a finite expiry inside the lead time, or a directly owned inventory resource approaching expiry | Request an additional 24 hours before the deadline |
| Billed after expiry | A positive net amount on complete UTC days starting at or after expiry within the past seven days | Request 24 hours from the time of the click, within 72 hours of the notice |
| Waste | Open savings finding seen within 36 hours, or an inventory finding | Acknowledge for operator review within seven days for savings or 72 hours for inventory |
| Tag policy | An owned resource fails the inventory policy | Review the issues and correct the source tags separately |

Allocation billing requires `billing_mode = "allocation"` and charges in the last two complete UTC days. Billing groups retain cloud, account, owner, project, raw TTL, expiry and currency. Relative TTLs start at the first recorded charge. Intraday expiry can delay the follow-up until the next full billing day has closed. An inventory estimate alone never proves a new charge. A workload may have separate group and individual resource notices.

Use a non-demo inventory no more than 36 hours old. Set `inventory = "tmp/history"` in the bot configuration or pass `--inventory tmp/history` to reminders to read the newest published snapshot from a [recurring collection](insights.md#compare-inventory). Stop reviews still require a specific file. Without a policy file the default checks for direct owner, project and TTL tags. An example JSON policy is `{"required":["owner","project","ttl","environment"],"maxTTLHours":168}`. Use the inventory workflow to find unassigned resources, since a bot cannot route a missing owner.

## Request a stop review

```sh
finops slack request-stop --config-file config.toml --inventory snapshot.json --id EXACT_RESOURCE_ID
```

This previews one request. Use `--send` only to deliver the request. The VM must pass the [lifecycle policy](inventory.md) in a non-demo snapshot less than 15 minutes old. The owner must confirm in the original DM before that 15-minute window ends. A new snapshot requires a new review. No stop request is produced automatically.

The bot checks workspace, current owner mapping, member, DM, original message, button type and deadline. PostgreSQL accepts one decision per notice. Run `finops slack actions` for a JSON audit of recent deliveries and decisions. Check the subject, recipient, actor, timestamps, deadline and proposed expiry. An empty decision with a future deadline on a delivered action is pending. An approval records consent only. The operator must separately verify current identity and eligibility before taking any action. The lifecycle command keeps its own confirmation, identity and audit requirements.

The private `slack_notices` table stores identifiers and decisions. Limit operator access to this data. Successfully recorded deliveries are suppressed across service restarts and replicas. If delivery fails, the next eligible sweep can retry after a two-minute lease. For a manual stop review, retry with the same snapshot while still valid. A crash between Slack accepting the message and PostgreSQL recording it may create a duplicate. Only the recorded DM and timestamp can accept a click.

## Optional AI questions

Use this only after approving disclosure of questions and cost query results to the configured model provider, including any associated charges. Add these keys inside the existing `[slack_bot]` section.

```toml
ai_questions = true
allow_ai_data_sharing = true
ai_users = ["U0123456789"]
```

Configure `[ai]` as for `finops ai ask` with provider, model and credentials. Set `FINOPS_AI_DATABASE_URL` to the separate read-only `finops_ai` login. The bot checks the role and read-only setting before contacting the model. The allowed members can ask about every account visible to this role. No owner filter is applied.

Mention the bot in the configured channel with `@finops why did AWS go up this week?` or `@finops ask compare Azure compute costs for the last two weeks`. The bot accepts questions up to 1,000 characters from allowed workspace members, skips edited and bot messages, and rejects external shared channels for AI. It sends the question without surrounding thread history and replies privately. The original question remains visible in the channel. Only the parameterized `cost_summary` tool is available. Model-written SQL, cloud APIs and owner actions are inaccessible to this path. The model has 30 seconds and at most 12 tool calls. Verify any explanation against the billing data.

## Offline checks

```sh
go test ./config ./internal/slackbot ./cmd/finops
```

The unit tests simulate Slack HTTP, Socket Mode, model responses and cost tools. With a disposable PostgreSQL test database, also run `go test -tags=integration ./internal/store -run TestSlackNoticeLifecycle`. Live delivery, workspace permissions, installed app configuration and the chosen model require separate environment-specific validation.
