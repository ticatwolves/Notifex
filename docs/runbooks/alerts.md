# Alerts: what each alarm means and what to do

Every CloudWatch alarm Terraform creates links to a section here
(`modules/alarms`, `modules/sqs-dispatch`, `modules/messaging`; a test fails
if an alarm has no section). Alarms go to one of two SNS topics per
environment (`terraform output alert_topics`):

- **page** (`notifex-<env>-alerts-page`): customers are affected or will be
  within the hour. Someone acts now.
- **ticket** (`notifex-<env>-alerts-ticket`): needs action within a working
  day.

Thresholds are docs/07's starting points (`var.slo`); tune them after the 8b
load tests, and record the change in docs/perf.

## First deploy: subscribe someone

Nothing is subscribed by Terraform (email subscriptions need a manual
confirmation, and the endpoints are yours). After the first apply:

```bash
aws sns subscribe --topic-arn <page topic> --protocol email --notification-endpoint <on-call address>
aws sns subscribe --topic-arn <ticket topic> --protocol email --notification-endpoint <team address>
```

Confirm each from the email, then test the path once:

```bash
aws cloudwatch set-alarm-state --alarm-name notifex-<env>-scheduler-no-leader --state-value ALARM --state-reason "alert path test"
```

The alarm returns to OK on its next evaluation. For Slack or PagerDuty, use
their SNS integrations (AWS Chatbot, or PagerDuty's CloudWatch endpoint
with `--protocol https`).

## Where to look first

- **Dashboard:** CloudWatch → Dashboards → `notifex-<env>`: accept latency,
  requests and 5xx, queue age, outbox lag, dispatch outcomes, database.
- **Logs:** `/notifex/notifex-<env>/<service>` (7 days: no log is kept
  longer, ADR-019).
  Filter by `run_id`, `notification_id` or `tenant_id`; payloads and
  recipients are never logged.
- **Traces:** X-Ray, from the sidecars (every service except the egress
  proxy and the console).
- **Deploys:** a page soon after a deploy is a reason to roll back first
  (docs/runbooks/deploy.md) and diagnose second.

---

## Accept path

<a id="accept-latency-p99"></a>
### Accept latency p99 (page)

`accept-latency-p99-<target group>`: the api's p99 at the load balancer is
above 100 ms for 5 minutes (REST and gRPC are separate alarms).

1. Dashboard: is it one target group or both, and did request volume jump?
2. Database first: RDS CPU, connections and `Performance Insights` top SQL.
   The accept path is one transaction; slow commits show here.
3. api CPU and task count (ECS service): autoscaling may be lagging a spike.
4. A recent deploy or migration (a missing index shows as one query type).

Mitigate: scale the api (`desired_count` or the autoscaling max), roll back
a bad deploy. Triggers are not lost while slow; clients retry with the same
Idempotency-Key.

<a id="api-no-healthy-targets"></a>
### No healthy api targets (page)

`api-no-healthy-targets-<target group>`: no api task passes its health check;
every accept fails (502/503 from the load balancer).

1. ECS → the api service: tasks starting and stopping? Read the stopped
   reason and the last log lines of a stopped task.
2. `/readyz` checks both database pools: a database outage shows here
   (see [database](database.md)).
3. A deploy whose tasks never became healthy is rolled back by the circuit
   breaker; if not, roll back by hand (docs/runbooks/deploy.md).

<a id="api-error-rate"></a>
### Api error rate (page)

More than 1% of api requests answered 5xx for 5 minutes.

1. Logs of the api: `level=ERROR`, grouped by `msg`.
2. A dependency: database (connections, failover), KMS (see
   [dek-unwrap-errors](#dek-unwrap-errors)), SQS (the fast path's publish
   failures fall back to the relay and don't fail the request).
3. Roll back if it started with a deploy.

<a id="error-budget-fast-burn"></a>
### Error budget: fast burn (page)

The 5xx share over the last hour is 14.4× the 99.9% budget (more than
1.44%): at this rate the month's budget is gone in about two days. Same
diagnosis as the error rate; this one catches a sustained lower error rate
the 5-minute alarm doesn't.

<a id="error-budget-slow-burn"></a>
### Error budget: slow burn (ticket)

Over 6 hours, 6× the budget (more than 0.6% 5xx). Not urgent, but the
month's SLO is at risk: find the error source in the logs and fix it this
week. Record the budget spent in the weekly review (the error budget policy
is in docs/07).

---

## Dispatch pipeline

<a id="queue-age"></a>
### Queue age (ticket at 30 s, page at 300 s)

`notifex-<env>-<channel>-oldest-message-age` (ticket) and `…-severe` (page):
the oldest message on a channel's queue is older than the dispatch-lag SLO.

1. Dashboard: one channel or all? One channel points at its vendor (slow
   or failing; the dispatcher retries with backoff) or its tenant caps.
2. All channels: the dispatcher. ECS task count, CPU, and whether tasks are
   being replaced (Spot interruptions release their messages at once on
   SIGTERM; a crash leaves them for the 60 s visibility timeout).
3. Dispatch outcomes widget: `deferred` means quiet hours or rate limits,
   which is working as designed. `deferred_cap` appears only for a tenant
   an operator has capped (`dispatch_concurrency`, off by default,
   ADR-019 §3). If one tenant owns the backlog and is slowing everyone
   else (a slow webhook endpoint, for example), capping it is the lever:
   `PATCH /v1/operator/tenants/<id>` with its full `quotas` map plus
   `dispatch_concurrency` and a reason. The patch replaces the whole map.

Mitigate: add dispatcher tasks (the autoscaling policy follows queue age;
raise its max if it's at it). Nothing is lost while queued.

<a id="outbox-lag"></a>
### Outbox lag (page)

Accepted notifications are waiting more than 5 s to reach SQS: the api's
fast path failed and the scheduler's relay is behind or stopped.

1. Is there a scheduler leader? See [scheduler-no-leader](#scheduler-no-leader).
2. SQS errors in the api and scheduler logs ("fast-path publish failed;
   the relay will publish"), and the rise of
   `notifex_trigger_fast_publish_total{result="deferred_to_relay"}`.
3. The database: the relay reads `dispatch_outbox` in batches.

Nothing is lost: rows stay in `dispatch_outbox` until published.

<a id="scheduler-no-leader"></a>
### Scheduler has no leader (page)

No scheduler task holds the leader lock, so the outbox relay, scheduled
dispatch, retention, partition creation and rollups are all stopped.

1. ECS → the scheduler service: running tasks? Their logs for the leader
   election and database errors.
2. The scheduler connects as `notifex_scheduler_login` (owner role); a
   rotated password not yet rerun through migrate fails its login
   (docs/runbooks/rotate-secrets.md).

<a id="scheduler-job-failures"></a>
### Scheduler job failed (ticket)

A scheduler job (relay, scheduled moves, retention, partitions, rollups)
returned an error in the last 15 minutes. It retries on its next run. Read
the scheduler log for `job` and `error`; a single failure during a database
failover is expected. Repeated failures of one job need a fix.

<a id="dispatch-poison"></a>
### Poison message (ticket)

The dispatcher received a message it could not parse and dropped it to the
DLQ path. Messages carry IDs only, so this is a producer bug or a message
not written by Notifex. See [dlq](dlq.md).

<a id="partition-coverage-notifications"></a><a id="partition-coverage-notification-events"></a>
### Partition coverage (ticket)

Fewer than 3 days of future partitions exist for `notifications` or
`notification_events`. Inserts fail when they run out (accepts and events
stop). The scheduler creates partitions daily: check
[scheduler-job-failures](#scheduler-job-failures) and the leader. Creating
partitions needs the owner role (`notifex_scheduler_login`).

<a id="egress-not-running"></a>
### Egress proxy not running (page)

No egress proxy task is running, so webhook, Slack, Teams, push, WhatsApp
and BYO third-party vendor sends fail and retry. Platform email (SES) and
SMS (SNS) are unaffected.

1. ECS → the egress service: stopped reason, last logs.
2. Its network ACL and subnets (it is the only service with a route to the
   internet for third-party sends, ADR-019 slice 6).

Sends retry with backoff; restore the proxy within the retry window
(`max_attempts`) and nothing is lost.

---

## Keys, data and the database

<a id="dek-unwrap-errors-api"></a><a id="dek-unwrap-errors-dispatcher"></a><a id="dek-unwrap-errors-scheduler"></a>
### Tenant data key unwrap errors (page)

A service failed to unwrap a tenant's data key through KMS. That tenant's
encrypted fields (payloads, recipients, credential secrets) can't be read,
so its sends fail. See [kms](kms.md).

<a id="db-cpu"></a><a id="db-free-storage"></a><a id="db-connections"></a>
### Database CPU, storage or connections (page)

See [database](database.md).

<a id="metrics-missing-api"></a><a id="metrics-missing-dispatcher"></a><a id="metrics-missing-scheduler"></a>
### Metrics missing (ticket)

No metrics from a service's telemetry sidecar for 10 minutes. The alarms
built on those metrics (outbox lag, scheduler leader, key errors, partition
coverage) treat missing data as OK, so they are blind until this clears.

1. Is the service itself running? If not, that's the real incident.
2. The sidecar (`otel` container) is non-essential: it can stop without
   stopping the task. Its logs are in the service's log group with the
   `otel/` stream prefix.
3. Its task role needs `logs:PutLogEvents` on the metrics log group.

---

## Platform messaging

<a id="ses-bounce-rate"></a><a id="ses-complaint-rate"></a>
### SES bounce or complaint rate (ticket)

The account's SES reputation is degrading. AWS reviews the account at a 5%
bounce or 0.1% complaint rate and may pause sending. Notifex suspends a
tenant's platform email automatically on its own reputation (ADR-015 §6);
this alarm is the account-wide view.

1. Which tenants send the bounces: `sender_reputation` (per tenant, per day).
2. Their recipients' validity; a list import gone wrong is the usual cause.
3. Lifting a tenant's suspension is an operator action with a reason
   (`PATCH /v1/operator/tenants/:id`, `platform_email_suspended=false`).

### SMS spend (ticket at 70%, page at 90%)

See [sms-spend](sms-spend.md).

### DLQ not empty (page)

See [dlq](dlq.md).
