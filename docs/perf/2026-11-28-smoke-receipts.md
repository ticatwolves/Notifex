# 2026-11-28 — Trigger smoke with delivery receipts (local, Phase 4 slice 8)

**Scenario:** Smoke (docs/07): `make load-smoke`, 50 triggers/s arrival rate for 1 minute, then a receipt phase: `cmd/devreceipts` publishes an SES `Delivery` event (SNS-wrapped, with the dispatcher's `tenant_id` / `notification_id` tags) for every platform email still `sent`, onto the local receipts queue; the dispatcher's SES consumer applies them (ADR-015 §2).
**Commit:** `feat/phase4` at cc6b567 plus the slice 8 working tree (image build fix, receipt simulator, verification queries).
**Environment:** as in 2026-11-28-smoke.md (one laptop; regression baseline, not capacity). Receipts consumer: 4 in-flight handlers.
**Workload:** seeded `order_shipped` (platform email + platform SMS), 2 notifications per trigger.

## Results

| Signal | Result | Target | |
|---|---|---|---|
| Accept | 3,001 at 50.0/s, 0 failed; med 4.4 ms · p95 5.5 · **p99 7.4** · max 13.6 | p99 < 100 ms | ✅ |
| Dispatch lag (accept → vendor accepted) | email p99 5 ms, SMS p99 6 ms | p99 < 30 s | ✅ |
| Receipts applied | 3,001 of 3,001 SES `Delivery` events `applied`; every platform email `delivered` | all | ✅ |
| Receipt latency (vendor event time → applied) | p50 0.76 s · p99 1.39 s · max 1.40 s, for 3,001 events published in one burst | — (no SLO yet) | ✅ |
| Billing | 6,002 usage records (3,001 SMS at `sent`, 3,001 email at `delivered`); 0 billable without a record; 0 duplicates | 0 / 0 | ✅ |
| Lost / reclaimed | 0 / 0 | 0 | ✅ |

## Found while running
- **The container image didn't build** after slice 7: `.dockerignore` (an allowlist) and `core.Dockerfile` (explicit `COPY`s) didn't include `api/gen/`, where the committed gRPC code lives. CI's image job would have failed on the PR. Fixed in both files.
- **`cmd/devreceipts` first ran without `SQS_ENDPOINT`**, so its SQS client used real AWS (ap-south-1) and the host's default credential chain. Its only call, `GetQueueUrl`, returned "queue does not exist": nothing was created or sent. The tool now refuses to run unless `SQS_ENDPOINT` is a local host, and `make load-smoke` passes ElasticMQ's endpoint with dummy credentials.
- The first version of the verification query counted a receipt's `delivered` event as dispatch lag (inflating email p95 to 55 s) and measured "receipt lag" from send to simulated publication (an artifact of replaying after the run). Both were rewritten: dispatch lag ignores receipt-sourced events; receipt latency runs from the vendor's event time to when Notifex applied it.
- ElasticMQ had to be restarted to pick up the new receipts queue from its config (local only).

## Not measured here
BYO callbacks under load (signature verification cost, per-credential rate limit), WhatsApp and Microsoft 365 adapters against real vendors, gRPC throughput. Those belong to staging (Phase 8).
