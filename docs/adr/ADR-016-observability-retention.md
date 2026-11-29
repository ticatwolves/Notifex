# ADR-016 — Observability read model, run status, cancel/replay, retention jobs, alerts

- **Status:** Proposed (2026-11-28), Phase 5 plan approved as proposed
- **Decider:** Shobhit
- **Builds on:** ADR-006 (retention, encryption), ADR-007 (billing), ADR-014 (trigger and dispatch), ADR-015 (receipts, gRPC)

## Context
Notifex records every run, notification and timeline event, but tenants can only read one run or one notification by id. Runs never leave `accepted`/`failed`; nothing purges payloads, so ADR-006's 1–7-day promise isn't enforced; partitions are never dropped; there are no aggregates, no cancel, no replay and no alerts. Phase 5 builds the read model and the retention jobs.

## Decisions

### 1. Rollups: Go, in the scheduler, recompute-and-replace
- Product rollups run in the leader-elected scheduler (Go), not the Python insights service (docs/11 is amended: Python takes analytics and the billing export later). They need minutes of freshness and sit on our own read path.
- **Facts are `notification_events`.** Every event row carries its dimensions (§2), so a rollup is a single-table aggregation; no join to `notifications`.
- **Method:** every 5 minutes the job recomputes the last **3 hourly buckets** from events (`GROUP BY tenant, application, environment, workflow_key, channel, hour`) and **replaces** them in `notification_rollups_hourly` (upsert of absolute values, idempotent). Hours older than 3 h are final. The trailing window absorbs events that commit late with an earlier `created_at` (event ids are UUIDv7, generated before commit). Daily rows (`notification_rollups_daily`) are rebuilt from the hourly rows for today and yesterday on each run.
- **Measures per bucket:** counts of `accepted`, `sent`, `delivered`, `failed`, `sent_unconfirmed`, `expired`, `canceled`, `deferred`, `retrying` events; and two latency histograms with fixed log buckets (accept → first vendor acceptance, from the notification id's UUIDv7 time to the `sent`/`delivered` event; vendor acceptance → delivery receipt). Percentiles are estimated from the buckets (bucket upper bound; documented as approximate).
- **Error rollup:** `error_rollups_daily` counts `failed` events by `(tenant, application, environment, workflow_key, channel, code)`.
- **Retention:** hourly rows 35 days, daily rows 400 days (ADR-006 allows aggregates beyond 90 days; they hold no identifiers below workflow level).
- A **BRIN index** on `notification_events(created_at)` makes the 3-hour range scans cheap on append-only partitions.

### 2. Schema additions on the partitioned tables
- `notification_events` gains nullable `application_id`, `environment_id`, `workflow_key`, `channel`. Every writer (trigger accept, dispatcher, receipts, sweeper, cancel, replay) fills them from the notification it already has loaded. Rows written before this ship have NULL dimensions and are excluded from rollups.
- `notifications` gains `workflow_key` (written at accept; receipts and the sweeper then need no run lookup) and `replay_of` (the original notification of a replay).
- Hand-written `ADD COLUMN … NULL` statements (no default: metadata-only on Postgres, no rewrite). The BRIN index is created per partition plus on the parent (ADR-015 slice 2 explains the partitioned-index constraint).

### 3. Run status
- A run is **settled** when none of its notifications is `queued`, `deferred`, `sending` or `retrying`. Then: `completed` if every notification is `sent` or `delivered`; `failed` if none is; `partially_failed` otherwise. `canceled` is set by cancel (§4). While unsettled with any notification past `queued`, the run is `processing`.
- A **finalizer** scheduler job (every minute) evaluates runs created in the last **4 days** that are not `canceled` and sets `status` / `terminal_at`. Re-evaluation catches late bounces and the 72 h sweeper, so a run can move `completed` → `partially_failed`; each change is a run-level event in the run's timeline response.
- `GET /v1/runs/{id}` and `GetRun` return the stored status (no compute on read), plus per-status counts.

### 4. Cancel
- `POST /v1/runs/{id}/cancel` (data plane, scope `trigger`; gRPC later) moves the run's `queued`, `deferred` and `retrying` notifications to `canceled` with a conditional update, so one being claimed (`sending`) is untouched and finishes normally. Platform-SMS reservations of canceled notifications are released; their `scheduled_dispatch` rows are deleted (outbox rows left behind find a canceled notification and are acked). The run becomes `canceled` once nothing is pending; otherwise the finalizer settles it.
- Idempotent: cancelling a settled or already canceled run returns `200` with the current run.

### 5. Replay
- `POST /v1/notifications/{id}/replay` (scope `trigger`) creates a **new notification** in the same run: same action, locale, snapshot, credential reference and billing basis; `replay_of` = the original. The recipient is decrypted and re-encrypted (its AAD is bound to the notification id). Platform SMS reserves the daily limit again (`platform_sms_daily_limit` per notification, as at accept).
- Allowed from `failed`, `expired` and `sent_unconfirmed` (the last can deliver twice; the API says so). One open replay per original at a time (`409 conflict` while a replay of it is still pending).
- `409 payload_expired` once the run's payload is purged. The replay is billed on its own (new notification id, so `usage_records` stays unique per notification).
- Response `202` with the new notification. It is dispatched through the outbox like any accepted notification.

### 6. Retention jobs
- **Purge** (hourly, `PURGE_ENFORCE`, dry run by default): for each tenant, notifications with `terminal_at < now - payload_retention_days` and `purged_at IS NULL` get `recipient`, `rendered_content`, `vendor_response` set to NULL and `purged_at = now()`, in batches. A run's `payload` is set to NULL (`runs.purged_at`) once all its notifications are purged, so the payload lives at most retention + the 48 h dispatch window. Non-terminal notifications are never touched (the predicate requires `terminal_at`).
- **Partition drop** (daily, `PARTITION_DROP_ENFORCE`, dry run by default): `partition.Manager.Drop` on `notifications` and `notification_events` with a cutoff of **100 days**; the manager's own 90-day guard refuses anything newer.
- **Coverage metric:** `notifex_partition_coverage_days{table}` (days of partitions ahead), for an alert below 7.

### 7. Read APIs
- Data plane: `GET /v1/runs` (the caller's environment, newest first, filters `workflow`, `status`, `from`, `to`, keyset-paginated; run summaries with counts, not notification lists).
- Console (session, any member; `/v1/admin/tenants/{t}/applications/{a}/…`): runs list and run detail across the app's environments, notification detail with timeline, metrics (`granularity` hour|day, `group_by` workflow|channel|environment, series of counts and latency percentiles), failures (top error codes, then the failing notifications for a code), and tenant usage (`usage_daily`: billable counts by day, channel, credential mode and billing basis). Every console read is tenant-scoped through the store and covered by the BOLA sweep.

### 8. Streaming
- gRPC `StreamNotificationEvents` (re-added to v1; adding an RPC isn't breaking) streams a run's or a notification's events: it polls the events table every second for events after the last one sent, ends after **15 minutes** (clients reconnect with the last event id), requires a deadline, and allows **20 concurrent streams per API key**. No `LISTEN/NOTIFY`, no new infrastructure. Server-sent events over REST wait for the Phase 6 console.

### 9. Tenant alerts
- `alert_rules` per application: a metric (`failure_rate`, `latency_p95`, `platform_sms_remaining`), a threshold, a window (15 min – 24 h), optional workflow/channel filters, a cooldown, and the **workflow key to trigger** in the same application when it fires or resolves.
- A scheduler job evaluates enabled rules every 5 minutes on the rollups and keeps state in `alert_state` (ok → firing → ok, with cooldown). Firing triggers the tenant's chosen workflow through `trigger.Service` with `source = alert` and a payload describing the alert (rule, metric, value, threshold, window, firing|resolved). Delivery, channels and billing are ordinary Notifex behaviour. Off unless `ALERTS_ENABLED`.
- Rules are control-plane config: console CRUD (admin, owner), audited.

## Consequences
- Tenants get history, aggregates, cancel, replay and alerts; ADR-006's purge promise is enforced.
- Writes to `notification_events` carry four more columns; rollups cost one indexed 3-hour scan every 5 minutes.
- Replay and alerts create notifications outside the trigger API (both billed normally; alerts are tenant-configured).
- Irreversible jobs (purge, drop) ship as dry runs and need an explicit switch per environment.

## Alternatives considered
- **Counters incremented in the dispatcher/receipt transactions:** always fresh, but hot-row contention for large tenants and rollup logic on the hot path. Rejected.
- **Rollups in Python insights now:** a new service, task and database role for a product read path. Deferred to analytics/billing export.
- **Computing run status on read:** cheap for one run, impossible to filter lists by. Rejected for a stored status.
- **Replay as a new run:** loses the link to the original run and its snapshot semantics. Rejected.
- **`LISTEN/NOTIFY` for streaming:** fewer queries, but a connection per listener and fan-out logic; not needed at this scale.
- **A separate alert-delivery path:** duplicates channels, credentials and billing. Rejected in favour of triggering the tenant's workflow.

## Amendment (2026-11-29, Phase 5 slice 2): data model as built
- **Migrations:** `20261128171134_observability` (generated: `notification_rollups_hourly`, `notification_rollups_daily`, `error_rollups_daily`, `usage_daily`, `alert_rules`, each with a unique key on its dimensions) and `20261128171200_observability_partitioned` (hand-written: the four event dimension columns, `notifications.workflow_key` and `replay_of`, and the BRIN index on `notification_events(created_at)`, which carries the same justified `squawk-ignore` as ADR-015's partial index).
- **Two small deviations from §2 and §9:** `notifications.workflow_key` is `NOT NULL DEFAULT ''` (like the table's other string columns; a constant default is still metadata-only), and alert state (`state`, `last_fired_at`, `last_evaluated_at`, `last_value`) lives on `alert_rules` rather than a separate `alert_state` table, since only the scheduler leader evaluates rules.
- **Rollup rows hold absolute counts and two latency histograms** (`jsonb` arrays over fixed log buckets) plus `computed_at`; rollup tables have no foreign keys to configuration (history outlives it). `alert_rules` cascade with their application (composite tenant key).
- **Writers:** every timeline event is built with `store.EventFor(notification, type, detail)`, which copies the application, environment, workflow key and channel; trigger accept, the dispatcher, receipts and the sweeper all use it (the sweeper's work list now returns the dimensions). Accept writes `notifications.workflow_key`.
- **Tested:** events round-trip their dimensions and notifications their workflow key and replay link; after a full accept → dispatch run no event of the tenant lacks a dimension; receipt and sweeper events carry them; the BRIN index exists. Mutation checks (EventFor dropping the workflow key, Append ignoring dimensions, accept not recording the workflow key) each fail a test.

## Amendment (2026-11-29, Phase 5 slice 3): retention jobs as built
- **Package `internal/retention`**, run by the scheduler leader: `Purge` hourly (then the partition-coverage gauge), `Cleanup` daily. Both are cross-tenant raw SQL behind `store.RetentionStore`, in batches of 1,000, at most 50 batches per run; a dry run counts once and changes nothing. Counter `notifex_retention_rows_total{kind,mode}`.
- **Purge as §6**, with the policy value clamped to 1–7 days in SQL (`LEAST(GREATEST(COALESCE(days, 7), 1), 7)`), so a bad policy row can never extend retention. The run payload is cleared once the run is over a day old and none of its notifications still holds data.
- **Addition to §6: metadata cleanup beyond partitions.** `runs` and `config_snapshots` are not partitioned and would otherwise grow forever. `Cleanup` deletes runs created before the 100-day cutoff, then snapshots older than the cutoff that no remaining run references (a snapshot shared with a newer run stays). Same `PARTITION_DROP_ENFORCE` switch.
- **Migration `20261129030621_retention_indexes`:** a partial index on `runs(created_at) WHERE purged_at IS NULL AND payload IS NOT NULL`, `runs(created_at)`, `runs(tenant_id, snapshot_hash)` (the in-use check) and `config_snapshots(created_at)`. They are plain `CREATE INDEX` with a justified `squawk-ignore`: the migration runner wraps each file in a transaction, and these tables are still small. Threat model R18 tracks the non-transactional mode needed before production.
- **Local compose enables both switches;** every other environment defaults to dry run and logs a warning at start-up.
- **Tested:** boundary tests for 1-, 3- and default 7-day tenants (just inside, just past), pending notifications never purged, a run payload kept while any notification is unpurged, idempotence, the dry run changing nothing; an end-to-end test from a real trigger leaving no recipient, rendered content, vendor response or payload while status, masked recipient and timeline stay and the API reports the payload as expired; cleanup dropping exactly the partitions the dry run listed, deleting old runs and their snapshots and keeping shared ones; the coverage gauge; batching bounds; scheduler cadence and enforce flags. Twelve mutations (retention default, window sign, run-payload and snapshot in-use checks, run cutoff, dry-run partition cutoff, dry-run batching, batch loop, scheduler flag and cadence) each fail a test.
