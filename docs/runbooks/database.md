# Database: CPU, storage, connections

**Alarms** (page): `notifex-<env>-db-cpu` (CPU above 80% for 15 minutes),
`…-db-free-storage` (under 5 GiB free), `…-db-connections` (more than 150
for 10 minutes). PostgreSQL is the system of record: the accept
transaction, the dispatcher's claims and every timeline event go through it.

## CPU

1. Performance Insights (enabled, 7 days): top SQL by load. One statement
   dominating usually means a plan change or a missing index after a
   migration.
2. A workload change: a trigger spike (dashboard), a dispatch backlog
   draining (queue age falling fast), or a rollup or retention job
   (scheduler logs).
3. Mitigate: a missing index ships as a migration with `CREATE INDEX
   CONCURRENTLY` (ADR-019 slice 7); scale the instance class
   (`db_instance_class`; Multi-AZ fails over to resize, about a minute of
   accept errors that clients retry). Throttling one tenant's dispatch is an
   operator quota change (`dispatch_concurrency`, ADR-019 §3; the cap is
   off unless set).

## Storage

Storage autoscales up to `max_allocated_storage_gb` (500 GiB by default);
this alarm means it is near that ceiling or growing faster than autoscaling.

1. Which tables grew (`pg_total_relation_size` per table; partitions
   included).
2. Is retention running? Payloads purge after the tenant's 1–7 days and
   notification metadata after 90 (ADR-006): look for retention failures in
   the scheduler log ([scheduler-job-failures](alerts.md#scheduler-job-failures)).
3. Raise `max_allocated_storage_gb` and apply. Storage can grow, never
   shrink.

## Connections

Each api, dispatcher and scheduler task holds two pools (app and system
logins, ADR-019 §5).

1. `pg_stat_activity` grouped by `usename` and `state`: many
   `idle in transaction` means a leaked transaction (a bug); many `active`
   means load.
2. Task counts: autoscaling out multiplies pools. If the connection count
   follows the task count, the pools are too large for the instance, and
   PgBouncer (deferred in ADR-019 slice 6 until measured) is now measured.

## Failover

A Multi-AZ failover (prod) shows as a minute or two of connection errors;
services reconnect on their own and clients retry accepts with the same
Idempotency-Key. The drill is in [drills](drills.md).
