# 2026-12-16 — Pipeline baseline and dispatch drain (local, Phase 8a slice 8)

**Scenarios:** `make load-pipeline` (steady, 50 triggers/s for 2 minutes) and `make load-drain` (80 triggers/s for 1 minute with the dispatcher stopped, then started).
**Commit:** `feat/phase8` at 22e7432 plus the slice 8 working tree (k6 and scripts only, no hot-path code changes).
**Environment:** one laptop (Apple M5, 10 cores; Docker Desktop with 10 CPUs and 7.7 GiB). Compose stack rebuilt from the commit: Postgres 18 with row-level security on (api and dispatcher as the app and system logins), ElasticMQ, one api task, one dispatcher task (mock vendor, `DISPATCH_CONCURRENCY=10`), one scheduler task. k6 1.4.2 in a container on the compose network. Load generator and system under test share the machine: these are **regression baselines, not capacity**.
**Workflow:** `order_shipped` (email + SMS): 2 notifications per trigger, one tenant.

## Steady: 50 triggers/s, 2 minutes

| measure | value |
|---|---|
| triggers accepted | 6,001 (50.0/s), 0 failed |
| accept latency, ms | med 5.5 · p90 6.2 · p95 6.5 · p99 8.4 · max 62.2 |
| outbox publish lag (accept → SQS), s | p50 0.004 · p99 0.007 · max 0.043; 0 unpublished, 0 over 1 s |
| fast path | 6,001 published, 0 failed; the relay published 2 rows (1 per channel) |
| dispatch lag (accept → vendor accepted), s | email p50 0.003 · p99 0.005 · max 0.070; SMS p50 0.003 · p99 0.006 · max 0.050 |
| dispatch throughput | 100.1 sends/s average (= the offered 2 × 50/s) |
| reclaims (attempt > 1) | 0 |
| correctness (`k6/verify.sql`) | 12,002 sent, 0 unbilled, 0 duplicate usage records |

Accept p99 8.4 ms is in line with the slice 4 baseline with RLS on (9.8 ms).

## Drain: 80 triggers/s for 1 minute, dispatcher stopped, then started

| measure | value |
|---|---|
| triggers accepted | 4,801 (80.0/s), 0 failed |
| accept latency, ms | med 5.0 · p90 7.9 · p95 13.3 · p99 93.8 · max 526.8 (noisy; the steady run is the accept baseline) |
| backlog | 9,602 notifications queued, all published by the fast path |
| drain | 17.8 s from the first to the last send; finished 19 s after the load ended |
| dispatch throughput | 538.5 sends/s average · peak 1 s 1,663 · peak 5 s average 1,116 |
| correctness | 9,602 sent, 0 reclaims, 0 unbilled, 0 duplicate usage records |

### Finding: the per-tenant cap multiplies queue traffic for a single busy tenant

> **Resolved 2026-12-17:** the cap is now off by default (owner decision, ADR-019 amendment); only a tenant an operator caps sees this. Rerun of `make load-drain` at `bc28d21` plus the change (same 80/s for 1 min, one tenant, one dispatcher task): 4,800 sent and 4,800 received per channel (1.0 receives per notification), no `deferred_cap` outcomes, the backlog drained 7 s after the load ended at about 1,930 sends/s (about 540/s with the cap on); none lost, none billed twice.

The dispatcher's counters for the drain (one process, from zero):

| channel | sent | received | deferred (`deferred_cap`) | receives per notification |
|---|---|---|---|---|
| email | 4,801 | 13,473 | 8,670 | 2.8 |
| SMS | 4,801 | 13,135 | 8,331 | 2.7 |

With `DISPATCH_CONCURRENCY=10`, one tenant may hold 5 handlers per channel per task (ADR-019 §3). The receive loop asks SQS for up to 10 messages (the free slots, not the tenant's), so when one tenant owns the whole backlog about half of each batch is over its cap and is deferred: republished with a 1–3 s delay and deleted. Each notification was deferred 1.8 times on average.

- **Correctness held:** deferral never counts as an attempt and never moves a message towards the DLQ (by design), and every notification was sent exactly once.
- **Cost:** each deferral is a `SendMessage` and a `DeleteMessage`, plus a share of a later `ReceiveMessage` (up to 10 messages each): 2–3 extra SQS requests per deferral, so about 4–5 per notification here. At $0.40 per million requests that is roughly $2 per million notifications sent by a tenant with a standing backlog: small, but it grows with how often one tenant dominates a queue.
- **Throughput:** the cap halves what one tenant can use of a task, by design; the drain still ran at about 540/s on one task.
- **Proposed follow-up (dispatch change, needs approval):** before deferring, wait briefly for one of the tenant's slots (for example up to 250 ms, bounded by the message's visibility), and defer only if none frees. With a mock vendor slots free within milliseconds, so most deferrals would disappear; with a slow real vendor the behaviour stays as now. Measure with this same `make load-drain`.
