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

## Amendment (2026-11-29, Phase 5 slice 4): run status and run reads as built
- **Finalizer (`internal/runs`, scheduler leader, every minute)** applies §3's rules in one SQL statement per batch: aggregate each run's notifications (index `notifications_tenant_run`, partition-pruned to the run's first hour), derive the status, and write only runs whose status changed, matching the status it read so a concurrent cancel wins. `terminal_at` is the last notification's when settled, NULL while unsettled. Runs without notifications are left alone.
- **Two passes, each bounded (20 batches of 500 a minute) with a leader-local cursor that wraps:**
  - *Unsettled* (`accepted`, `processing`) **at any age**, through a new partial index `runs_unsettled`. §3's "runs created in the last 4 days" would miss scheduled runs (up to 7 days ahead plus dispatch), so the age bound is dropped for this pass.
  - *Settled* (`completed`, `partially_failed`, `failed`) for **4 days after they settle** (`terminal_at`), scanning ids from 11 days back (schedule horizon + dispatch + window). This is what catches late bounces and the sweeper.
  - Trade-off: settled re-evaluation is a rotating scan, not change-driven, so a reclassification waits up to one cycle (4 days of settled runs ÷ 10,000 per minute; about 7 h at 1M runs a day, minutes at beta volume). `notifex_run_settle_cycles_total{pass}` exposes the cycle rate. Change-driven marking from the receipt and sweeper paths is the fix if that lag matters.
- **Deviation from §3:** status changes are not written as run-level timeline events. The approved contract has no run events, so changes are counted (`notifex_run_status_changes_total{status}`) and logged at debug. Run-level events can be added with the cancel/replay contract if wanted.
- **Reads:** `GET /v1/runs` (scope `read`, the key's environment; filters `workflow`, `status`, `from` inclusive, `to` exclusive; keyset by run id, newest first); `GET /v1/runs/{id}` and gRPC `GetRun` now return `counts` and `terminal_at`. Console: application run list (all environments or `environment=`; an environment the app lacks returns an empty page), run detail and notification detail, for any member (`tenant.view`). Counts are computed on read with one grouped query per page (§3's stored status, counted on read).
- **Migration `20261129032016_run_status_indexes`:** `runs_unsettled` and `runs(tenant_id, application_id, id)` for the console list across environments, with the same justified `squawk-ignore` as slice 3 (threat model R18).
- **Tested:** each §3 rule; idempotence; progress, a late bounce within the window, finality after it, an old scheduled run, canceled runs and runs without notifications; a concurrent cancel winning over the finalizer; cursor resume, wrap and bounds; list filters, keyset pages and store tenant isolation for list and counts; console reads across environments, another application's runs and notifications not found, another tenant's member not found, RBAC; data-plane list, filters, validation and environment scoping over HTTP with spec validation; REST/gRPC counts parity; scheduler cadence; the BOLA sweep covers the three console routes. Twenty mutations (status rules, the read-status guard, settled window, terminal_at, tenant/application/environment scoping, keyset, cursor logic, settled lookback) each fail a test.

## Amendment (2026-11-29, Phase 5 slice 5): cancel and replay as built
- **Both serialize on the run's row lock** (`RunStore.Lock`, `SELECT … FOR UPDATE`), so a cancel and a replay of the same run can't interleave, and the one-open-replay rule holds under concurrency.
- **Cancel** (`POST /v1/runs/{id}/cancel`, scope `trigger`, per-key trigger rate limit): queued, deferred and retrying notifications → `canceled` with a conditional update (a notification claimed meanwhile finishes normally and keeps the run open), a `canceled` event, the platform-SMS reservation released (tenant and platform counters, day = the notification's), scheduled rows deleted. Leftover outbox messages find a canceled notification, fail the claim and are acked. The run becomes `canceled` with `terminal_at` when nothing is left in `sending`; a settled or canceled run is returned unchanged. As §4 says, a run with a claimed notification at cancel time is settled by the finalizer (canceled notifications count as not sent).
- **Replay** (`POST /v1/notifications/{id}/replay`, scope `trigger`, per-key trigger rate limit): §5 as written, plus:
  - **Replay horizon of 9 days** after the run (`store.ReplayHorizon`: schedule horizon + dispatch window). It bounds where a run's notifications live, so every per-run query (list, counts, finalizer) now prunes to `[run, run + 9 days + 1 h)` instead of one hour. `409 payload_expired` also when the original's recipient was purged, even if the run's payload remains.
  - **No replay into a canceled run** (`409 conflict`).
  - **A replay into a settled run reopens it** (`processing`, `terminal_at` cleared) so the finalizer's unsettled pass settles it again, whatever its age.
  - **The original gets a `replayed` event** naming the replay; the replay's `accepted` event names the original.
  - Over the platform-SMS limit, the replay is created `failed` with `platform_sms_daily_limit` (as at accept, `202`), with no outbox row.
- **Consequence for retention:** a replay's own retention keeps the run payload alive, so the payload can now live up to the replay horizon + retention + dispatch (about 18 days) instead of retention + 48 h. That is still within ADR-006's intent (personal data is purged per notification after its retention), and it is stated in docs/03.
- **gRPC:** cancel and replay are REST-only for now (no RPCs in the v1 proto); adding them later is not a breaking change.
- **Tested:** cancel with a claimed notification, SMS release, scheduled-row deletion, leftover messages unclaimable, idempotence, closing the run, settled runs untouched, environment and tenant scope; replay routing and re-encryption (the ciphertext doesn't open under the original's id), the outbox row, events, run reopening, counts including the replay, pending/sibling rules, status rules, purged recipient or payload, canceled runs, SMS re-reservation and the limit, eight concurrent replays creating one; HTTP status codes and error codes with spec validation and scopes. Sixteen mutations each fail a test.

## Amendment (2026-11-29, Phase 5 slice 6): rollups, metrics, failures and usage as built
- **Package `internal/rollup`**, every 5 minutes on the scheduler leader (pruning daily). Each step is one upsert statement of absolute values, so a re-run is harmless:
  - *hourly*: the last 3 hours from `notification_events`, as §1;
  - *daily*: today and yesterday, summed from the hourly rows (histograms summed bucket by bucket);
  - *errors*: today and yesterday from failed events by `detail.code`;
  - *usage*: today and yesterday from `usage_records` into `usage_daily`.
- **Measures, made precise:** `accepted` counts every created notification, accept-time rejections included (a `rejected` event counts as both `accepted` and `failed`). Dispatch latency runs from the notification id's time to the dispatcher's `sent`/`delivered` event (receipt events excluded); it includes scheduled and quiet-hours delays, so it reads as "accept to vendor", not pure processing time. Delivery latency runs from the first `sent` event to a `delivered` receipt. Events without dimensions (written before slice 2) are excluded.
- **Histogram:** 13 bounds (50 ms … 1 h) plus an overflow bucket; bucket *i* holds samples in [bound *i*-1, bound *i*). Percentiles report the upper bound of the bucket holding the rank (the last bound for the overflow), and are null with no samples.
- **Reads (console):**
  - **metrics** (any member): hourly from at most 35 days back or daily from at most 400 days back; `from` is rounded down to its bucket; `group_by` workflow, channel or environment (environment names, not ids); filters by environment, workflow and channel; sparse points (buckets with data only).
  - **failures** (any member): top 50 codes from the daily error rollup; with `code`, the failed notifications, newest first, keyset-paginated.
  - **usage**: `usage_daily`, at most 400 days per request.
- **Usage permission:** the docs/03 matrix said all roles could view usage, while §7, the contract and docs/03 §Phase 5 say admin/owner. Usage is billing data, so it follows the contract: a new capability `usage.view` (admin, owner), and the matrix now has a separate "View billable usage" row.
- **Migrations:**
  - `20261129035647_usage_rollup_index`: `usage_records(billable_at)` for the cross-tenant usage recompute.
  - `20261129035700_rollup_partial_indexes`, hand-written on the partitioned tables: `notification_events(created_at) WHERE type IN ('failed','rejected')` keeps the error rollup's two-day scan proportional to failures; `notifications(tenant_id, application_id, last_error_code, id) WHERE status = 'failed'` serves the drill-down. Both carry the justified `squawk-ignore` (R18).
- **Retention:** hourly 35 days, daily and error rollups 400 days; `usage_daily` is billing data and is never pruned.
- **Tested:** each measure, both histograms and their sample sources, legacy events excluded, idempotence, a late event inside the trailing window counted and hours before it left final, daily equal to the sum of hours; metrics grouping, filters, percentiles, environment names, from-rounding, validation and retention bounds; failure codes, code filtering and keyset pages; usage and its RBAC; tenant isolation at the service and directly at the store; pruning; HTTP responses against the spec, validation and the BOLA sweep; scheduler cadence. Nineteen mutations each fail a test.

## Amendment (2026-11-29, Phase 5 slice 7): gRPC event streaming as built
- **Auth for streams:** the gRPC server previously had only unary interceptors, so any streaming RPC would have skipped API-key checks. Stream interceptors now share the unary logic (deadline required, `authorization: Bearer`, per-peer failure limit, principal in the stream context); health and reflection stay exempt.
- **`StreamNotificationEvents`** (`read` scope): the target run or notification must be in the key's environment. The handler polls `EventStore.After` every second (up to 500 events per query; a full batch is followed immediately by the next) and ends with OK after 15 minutes or at the client's deadline.
- **Cursor:** the new public id kind `nev_` (`NotificationEvent.id`, now also set by `GetNotification`), ordered like the UUIDv7 it encodes. `after_event_id` resumes after an event.
- **Gap-free resume:** event ids are generated before their transaction commits, so a newer id can become visible before an older one. The poll returns only events older than a 2-second grace window. Trade-off: about 2 s of extra latency; a transaction holding an event uncommitted for longer than the grace (none on the current write paths) could still be skipped by a stream already past it.
- **Concurrency:** at most 20 open streams per API key per API task (in-process, like the per-key rate limits); beyond that `RESOURCE_EXHAUSTED` / `rate_limited`.
- **Also added:** the `alr_` id kind for slice 8.
- **Tested:** id order, live events, resume, notification targets, a clean end at the maximum, event ids matching `GetNotification`; missing deadline, missing and bad API keys, scope, target and cursor validation, another tenant's run, another environment's run and notification, the 21st stream; the store query's cursor, grace cutoff, run scoping, limit and tenant isolation. Mutation checks: eleven fail a test; removing the store query's explicit tenant filter does not, because ent's tenant-scope interceptor enforces it as well (kept as defense in depth).

## Amendment (2026-11-29, Phase 5 slice 8): tenant alerts as built
- **Package `internal/alert`.** Console CRUD for any member to read, admin/owner to write (`settings.manage`), audited (`alert_rule.create|update|delete`, before and after). Rules are validated as a whole on create and on every patch:
  - name 1–200 characters;
  - window 15–1440 minutes, cooldown 5–1440 (default 60);
  - thresholds: `failure_rate` in (0, 1], `latency_p95` > 0 ms, `platform_sms_remaining` ≥ 0;
  - filters valid;
  - the workflow exists in the application.
  At most 50 rules per application. Public ids use the `alr_` kind.
- **Evaluation** (scheduler leader, every 5 minutes, only with `ALERTS_ENABLED`):
  - Enabled rules are listed across tenants through a new, reviewed tenant-scope bypass reason, `alert_evaluation`; each rule is then evaluated within its own tenant.
  - **Values:** `failure_rate` = failed / accepted, and `latency_p95` = the dispatch-latency p95 estimate; both come from the hourly rollups over the window **widened to whole hours** (the rollups are hourly). `platform_sms_remaining` is the tenant's daily limit minus today's reservations. No traffic or no samples means no value, which never fires and resolves a firing rule.
  - **Breach:** at or above the threshold, or at or below it for SMS remaining.
  - **States:** ok → firing on a breach once the cooldown since the last firing has passed; firing → ok when the breach ends. Each transition triggers once: the state change is a conditional update, and an evaluator that loses the race doesn't notify.
- **Notification (new decisions; the contract left them open):**
  - **Environment:** the rule's workflow runs in the application's `prod` environment, else `staging`, else `dev`. Rules are per application, as in the contract.
  - **Run identity:** `source = alert`, actor `system` with the rule id, and an idempotency key per transition.
  - **Payload:** `{"alert": {rule_id, name, metric, status (firing|resolved), value, threshold, window_minutes, at}}`.
  - **Recipient:** the contract gives rules no recipients, so the run has one address-less recipient (`alert:<rule id>`). Webhook actions and channel-style Slack/Teams actions deliver; email and SMS actions fail visibly as `recipient_missing`. **Follow-up:** add recipients to alert rules (a contract change).
  - **Failures:** a transient trigger failure puts the previous state (and last-fired time) back, so the next evaluation retries. A workflow that can't run (deleted, inactive, payload-schema mismatch) is logged and counted (`notifex_alert_notify_failures_total{kind="dropped"}`) without a retry loop.
- **Operations:** with `ALERTS_ENABLED`, the scheduler builds its own trigger service, so it needs the API's key provider (KMS in AWS) and `RECIPIENT_HASH_KEY` (the Phase 8 scheduler task role and secrets). The local compose turns alerts on.
- **Tested:**
  - CRUD validation per field, patch validation of the whole rule, RBAC, audit trail, the per-app limit, tenant isolation on every operation.
  - Fire once with the right environment, workflow, source, actor and payload; no repeat while firing; resolve; cooldown; transient-failure retry; non-retryable drop; a stale state update rejected; a lost transition not notifying; channel filters; disabled rules.
  - Metric values (p95 from the histogram, SMS remaining, no data).
  - HTTP CRUD against the spec, the BOLA sweep (tenant A's rule untouched), scheduler cadence.
  - Sixteen mutations each fail a test.

## Amendment (2026-11-29, Phase 5 slice 9): sweep
- **Every Phase 5 operation in the contract is implemented** (`x-notifex-status: implemented`); the spec/router drift test, response validation in the HTTP tests and the BOLA sweep cover all of them.
- **Query cost with the 9-day run window (slice 5):** every per-run notification query prunes to the run's window, so it probes about 10 daily partitions' `(tenant_id, run_id)` index instead of one. That applies to run reads, counts, the finalizer (up to 10,000 runs a minute per pass) and the event stream. The purge's "no unpurged notification" check, which probed every partition, is now bounded to the same window.
- **Off or dry-run outside local until enabled per environment:** payload purge (`PURGE_ENFORCE`), metadata cleanup (`PARTITION_DROP_ENFORCE`), tenant alerts (`ALERTS_ENABLED`). The finalizer, rollups and streaming are always on.
- **Open follow-ups:**
  - recipients on alert rules (a contract change);
  - cancel/replay over gRPC;
  - change-driven re-evaluation of settled runs if the rotating finalizer's lag matters at volume;
  - server-sent events for the Phase 6 console;
  - the non-transactional migration mode for `CREATE INDEX CONCURRENTLY` before production (threat model R18).
