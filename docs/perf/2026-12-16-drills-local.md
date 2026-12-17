# 2026-12-16 — Failover and restore drills (local, Phase 8a slice 8)

**Commit:** `feat/phase8` at 22e7432 plus the slice 8 working tree (scripts only).
**Environment:** as docs/perf/2026-12-16-pipeline-baseline.md (one laptop, compose stack with RLS on, mock vendor). The local drills prove behaviour, not AWS timings: a local Postgres restart takes about a second, an RDS Multi-AZ failover 1–2 minutes.

## Failover under load: `make drill-failover` — PASS

Load: `k6/failover.js`, 20 triggers/s for 5 minutes (6,001 triggers, 12,002 notifications), each retried like the SDKs with the same Idempotency-Key on a network error, 429 or 5xx.

| at | event | result |
|---|---|---|
| 60 s | `docker compose restart postgres` | accepts recovered after 1 s |
| 120 s | SIGKILL dispatcher, started 5 s later | dispatch resumed; work it held returned after the 60 s visibility timeout |
| 180 s | SIGKILL api, started again | accepts recovered after 1 s |

| criterion | result |
|---|---|
| every trigger eventually accepted | 6,001 of 6,001; 16 needed a retry (17 failed requests); 0 given up; slowest 2.39 s including retries |
| one run per accepted trigger (retries reuse the key, including after the api died mid-request) | 6,001 runs for 6,001 accepted triggers |
| zero lost notifications | 12,002 sent; dispatch drained before the load ended |
| zero duplicate billing | 0 duplicate usage records, 0 billable without a record |
| accept recovery < 120 s | 1 s and 1 s |
| accept latency (all requests) | med 8.3 ms · p95 11.7 ms · p99 17.9 ms · max 85.8 ms |
| outbox publish lag | p99 0.013 s · max 0.070 s; 0 unpublished |
| dispatch lag | p50 0.005 s · p99 6.8 s · **max 60.0 s** |

- **The 60 s maximum is the SIGKILLed dispatcher's in-flight messages** reappearing after the queue's visibility timeout: a killed process can't release them (on SIGTERM it does, ADR-019 §2). On ECS, Spot interruptions and deploys send SIGTERM first (`stopTimeout` 45 s); only a crash pays the 60 s.
- **The claim held:** the restarted dispatcher saw `in_flight_elsewhere` twice per channel and one `duplicate` (a message whose notification was already sent); nothing was sent twice.
- Counter deltas across restarted processes are partial; `k6/metrics.sh` now marks them "(since restart)".

## Backup and restore: `make drill-restore` — PASS

| step | result |
|---|---|
| dump (`pg_dump -Fc`) | 97 MB in 4 s |
| restore into a scratch database | 6 s |
| manifest (rows in 40 tables, schema version, RLS tables and policies) | identical to the source |
| schema | version 20261215090000, not dirty; every table with `tenant_id` has RLS |
| `migrate version` / `migrate up` on the copy | current; a no-op |

The local restore is a logical dump of a small database. It proves the checks and the procedure; the RDS point-in-time restore (docs/runbooks/drills.md) gives the real restore time, from which the RTO is set.
