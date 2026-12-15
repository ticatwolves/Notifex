# ADR-019 — Scale and production hardening (Phase 8a)

- **Status:** Proposed (2026-12-15). Plan approved 2026-12-15; this ADR is slice 1 and is amended as later slices land.
- **Decider:** Shobhit
- **Builds on:** ADR-001 (ECS Fargate), ADR-004 (SQS + outbox), ADR-005 (platform SMS), ADR-006 (envelope encryption), ADR-008 (AZs), ADR-010 (tenant scope; RLS planned as the fourth layer), ADR-011 (no KMS yet), ADR-014 (claim and lease), ADR-018 (the 60 s redelivery handed on), docs/07, docs/10 §14

## Context
Phase 8 in docs/04 mixes two kinds of work:

1. **Work that can be built and verified offline:**
   - dispatcher shutdown and fairness;
   - a KMS key provider;
   - row-level security;
   - the Terraform code;
   - the deploy pipeline;
   - load-test and drill assets;
   - the security sweep, SLOs and runbooks.
2. **Work that needs a live AWS account, real spend or an owner's decision:**
   - applying Terraform;
   - capacity load tests on staging;
   - the forced-failover drill;
   - SNS SMS production access and spend-quota raises;
   - SES production access;
   - an RDS restore drill;
   - choosing a billing provider.

Doing both in one phase would leave the first kind blocked on the second.

## Decisions

### 1. Phase 8 splits into 8a (build) and 8b (live)
- **8a** (this ADR, branch `feat/phase8`), in nine slices:
  1. this ADR;
  2. dispatcher hardening;
  3. KMS key provider;
  4. RLS;
  5. Terraform foundation;
  6. Terraform compute and edge;
  7. CI and deploy pipeline;
  8. load and drill assets;
  9. security sweep, SLOs and runbooks.
- **8b** runs the 8a assets against real accounts:
  - `terraform apply` for staging, then prod at the B′ gate (ADR-008);
  - capacity tests at 2× and then 5–10× expected peak, plus a 4-hour soak (docs/07);
  - the forced-failover drill under load;
  - SNS/SES production access and quota raises, per account;
  - a restore on RDS.
- **Who does what in 8b:** the owner creates the accounts and makes the requests; Claude never calls real AWS (CLAUDE.md).
- **Deferred:**
  - **Billing export:** waits on the provider choice (Stripe or Razorpay, ADR-007). `usage_records` and `usage_daily` are already the source of truth.
  - **SNS delivery-log ingestion:** needs the real CloudWatch format from staging. Platform SMS keeps billing on `sent` (ADR-015).
  - **The AWS Marketplace checklist:** a launch-plan item (docs/08).

### 2. Dispatcher shutdown releases what it hasn't started
- **On SIGTERM**, the consumer stops starting new receives.
- **The long poll already in flight** is allowed to return. It runs on a context that survives the signal and is bounded by the wait time. Whatever it returns is released at once (`ChangeMessageVisibilityBatch` to 0), so another task gets those messages within seconds, not after the 60 s visibility timeout (the ADR-018 finding).
- **Handlers already running** keep a context that outlives the signal until a drain deadline (`DISPATCH_DRAIN_TIMEOUT`, default 30 s). After the deadline their context is cancelled. Work that didn't finish is covered by the existing claim and lease: duplicates are harmless (ADR-004, ADR-014).
- **Only unclaimed messages are released.** A message whose claim has started is never released early.
- **ECS `stopTimeout`** for the dispatcher is the drain deadline plus a margin (45 s), within Fargate's 120 s maximum and the 2-minute Spot warning.

### 3. Per-tenant concurrency cap per channel, per task
- **What it caps:** how many handlers one tenant may occupy in one channel pool on one task.
  - Default: half of `DISPATCH_CONCURRENCY`, rounded up.
  - Overridable per tenant with the quota key `dispatch_concurrency`, within 1–`DISPATCH_CONCURRENCY`. It is set through the operator API, which already requires a reason and writes an audit event.
- **Scope:** per task, with no cross-task coordination. The fleet-wide ceiling for a tenant is the cap times the number of tasks. That's enough to keep one tenant from filling a task while SQS fair queues (`MessageGroupId = tenant_id`) handle dwell time across tasks. A fleet-wide cap would need shared state and is not justified until a load test shows it is.
- **Where it's checked:** before any database work, using `tenant_id` from the envelope.
- **What happens over the cap:** the message is **deferred**, meaning republished with a short jittered delay (1–3 s) and the original deleted, as `Retry` does but without incrementing `attempt`.
  - **Why not leave it for redelivery:** the queues send a message to the DLQ after 5 receives (`maxReceiveCount = 5`). A busy tenant's messages would end up there.
  - **Duplicates:** a crash between the publish and the delete leaves one, which the claim makes harmless.
- **Metrics:** deferrals are counted per channel. A tenant id is never a metric label; it appears only in logs.

### 4. KMS key provider
- **What it is:** `internal/crypto/kms` implements the existing `KeyProvider`:
  - `GenerateDataKey` (AES-256) to create a DEK;
  - `Decrypt` to unwrap one;
  - both under the tenant-data CMK, with the existing `EncryptionContext` passed as the KMS encryption context.
- **Startup:** a deployed environment (`NOTIFEX_ENV` of `dev`, `staging` or `prod`) must use it. Config already refuses `NOTIFEX_LOCAL_MASTER_KEY` there; it will also refuse to start without a KMS key id. This closes the ADR-011 gap where deployed environments couldn't create tenants.
- **Tests:**
  - unit tests against a fake KMS client;
  - integration tests against `local-kms` in Docker, an emulator, never real KMS;
  - the existing crypto suite runs against both providers.
- **Caching and crypto-shred:** the DEK cache and its 5-minute crypto-shred lag are unchanged (R6).

### 5. Row-level security as the fourth isolation layer
- **What's in the migration:**
  - every tenant-owned table gets `ENABLE` and `FORCE ROW LEVEL SECURITY`, plus a policy `tenant_id = current_setting('app.tenant_id', true)::uuid` for all commands;
  - a missing setting gives NULL, so the query matches no rows: it fails closed.
- **Two roles:**
  - `notifex_app` is subject to RLS;
  - `notifex_system` has `BYPASSRLS`.
  - Neither owns the tables (the migration role does), so `FORCE` applies.
- **How a tenant scope reaches Postgres:** the store runs every scoped operation in a transaction that begins with `SET LOCAL app.tenant_id`. Reads that run outside a transaction today get wrapped in one. `SET LOCAL` is safe with PgBouncer in transaction mode.
- **Bypass goes to a different pool.** The existing `tenantscope.Bypass` reasons (`api_key_lookup`, `user_memberships`, `platform`, `alert_evaluation`, plus any the slice finds, such as receipt correlation) run on a separate pool connected as `notifex_system`.
  - The app role has no way to turn RLS off; a setting the app could change itself would not be a defense.
  - The scheduler, whose jobs are cross-tenant (relay, purge, partitions, rollups), connects as `notifex_system`.
  - The API and dispatcher use `notifex_app` plus the narrow system pool.
- **Rollout, reversible by connection string:**
  - The migration adds the roles and policies, which do nothing while services still connect as the table owner.
  - Staging switches `DATABASE_URL` to `notifex_app` first.
  - Rollback is switching it back, with no migration.
- **Tests:**
  - the full isolation and scope suites run as `notifex_app`;
  - a raw query without the setting returns nothing;
  - the bypass pool is used only for the listed reasons.
- **Cost:** about one extra round trip per read, measured against the local k6 baseline and reported in docs/perf.

### 6. Terraform is written and verified offline; nothing is applied in 8a
- **Layout:** as docs/10 §14, under `deploy/terraform`.
- **One `stage` variable** (`alpha|beta|prod|ga`) drives RDS `multi_az`, NAT mode (fck-nat, or a NAT gateway per AZ), minimum tasks per service (≥ 2 from `prod`) and the interface VPC endpoints.
- **Additions over docs/10:**
  - **Egress proxy (R3):** a webhook egress proxy service in its own subnet, whose security group denies the VPC CIDR and the metadata address; webhook traffic is forced through it. It's a second layer behind `netguard`, not a replacement.
  - **WAF (R1):** a rate rule on API-key auth paths.
  - **`TRUSTED_PROXIES`:** derived from the ALB and web subnets (ADR-017).
  - **Dispatcher autoscaling:** on `ApproximateAgeOfOldestMessage` per channel.
- **Verification, all offline:**
  - `terraform fmt` and `validate`; tflint; Trivy config scanning;
  - `terraform test` with mocked providers, asserting the stage switches, least-privilege IAM per docs/10 §3, that RDS is never public, and SSE on every queue.
- **What 8a can't check:** the first real `plan` happens in 8b, so whatever only a live plan reveals is expected to surface there.

### 7. CI and deploy
- **CI checks:** Terraform checks join CI.
- **Pinning (R5):** GitHub Actions are pinned by commit SHA, with Dependabot proposing bumps.
- **Deploy workflow (disabled until 8b):** OIDC only, then ARM64 images, scan, push to ECR, migrations as a one-off ECS task, deploy with the circuit breaker and automatic rollback, then smoke tests.
- **`cmd/migrate` non-transactional mode (R18):** for migrations that need `CREATE INDEX CONCURRENTLY`. It's chosen by a file marker, and such files may contain only that kind of statement.

## Consequences
- 8a ends with nothing running in AWS but everything needed to stand it up. The Stage 2 and Stage 3 gates (charter §5) still need 8b's evidence; this ADR does not claim them.
- RLS adds a second connection pool and a transaction per scoped read. The isolation tests become a two-role matrix.
- The concurrency cap can delay a busy tenant by seconds, by design. If deferrals turn out to be frequent, that is the signal for dedicated queues or cells (docs/10 §13).

## Alternatives considered
- **All of Phase 8 at once:** blocks offline work on account setup and spend; rejected.
- **An RLS bypass through a setting the app role can change:** an app bug or injection could set it too; rejected in favour of a separate role and pool.
- **Raising `maxReceiveCount` instead of republishing deferrals:** weakens poison-message detection for every tenant; rejected.
- **A fleet-wide concurrency cap held in Postgres or another shared store:** adds a hot row on the dispatch path; deferred until a load test shows the per-task cap isn't enough.

## Slice amendments

### Slice 2 — dispatcher hardening (built 2026-12-15)
- **A worse bug than the one handed on was found and fixed.** Before this slice, SIGTERM cancelled the handlers' context along with the receive loop, so a send already talking to a vendor was aborted mid-call. The notification then stayed leased until the lease expired, on top of the 60 s visibility delay ADR-018 measured.
- **Shared receive loop** (`internal/dispatch/sqsqueue/loop.go`), used by the dispatch queues and the SES receipts consumer:
  - the long poll runs on a context that survives the signal, bounded by the wait time plus 10 s;
  - messages it returns after the signal are released with `ChangeMessageVisibilityBatch` (visibility 0) and never started, counted in `notifex_queue_released_total`;
  - handlers run on their own context, cancelled when `DISPATCH_DRAIN_TIMEOUT` (default 30 s, allowed 1–100 s) has passed **since the signal**, so the worst-case shutdown is the longer of the poll and the drain, not their sum.
  - Compose gives the dispatcher `stop_grace_period: 45s`, matching the planned ECS `stopTimeout`.
- **`Delivery.Defer`** republishes the envelope unchanged (same attempt and `EnqueuedAt`) and acks; counted in `notifex_queue_deferred_total`. A fresh message starts at receive count 1, so deferral never walks a message towards the DLQ.
- **`worker.TenantCaps`**: per channel and tenant, per task.
  - Default half the pool, rounded up; the `dispatch_concurrency` quota overrides, clamped to the pool. The operator API refuses values above 500.
  - **Operator gotcha:** a quota patch replaces the tenant's whole quota map (existing behaviour, now stated in the OpenAPI description), so setting `dispatch_concurrency` must resend the tenant's other quotas.
  - Each tenant's cap is cached for 1 minute. A failed lookup uses the default (dispatch never blocks on it), cached for 5 s so a failing store isn't queried per message. The cache sweeps expired entries past 10,000 tenants.
  - `Dispatcher.Handler(channel)` checks the cap before any database work and defers over-cap deliveries after 1–3 s. The outcome is counted as `deferred_cap` in `notifex_dispatch_outcomes_total`.
- **Tests:**
  - On ElasticMQ: the in-flight poll's messages are released and visible to another consumer at once (not after 60 s), and never started; a running handler outlives the signal and acks; the drain deadline cancels a handler about 1 s after the signal; a deferred message comes back unchanged with receive count 1; a tenant capped at 1 never has two sends in flight on a pool of 4, and each of its notifications is still sent exactly once.
  - Unit: cap defaults, override, clamp and zero; separate pools per channel and tenant; release is idempotent; 200 contending goroutines never exceed the cap; lookup caching and failing open; a deferral takes no claim and sends nothing.
  - Mutation checks, each failing a test: no release on shutdown, handlers given the signal context, the poll cancelled by the signal, no drain deadline, cap off by one, default rounding down, no clamp, no cache, a leaking release, deferral via `Retry` (bumps the attempt), the cap ignored.

### Slice 3 — KMS key provider (built 2026-12-15)
- **`internal/crypto/kms`** implements `crypto.KeyProvider` over an `API` interface (`DescribeKey`, `GenerateDataKey`, `Decrypt`); `*kms.Client` satisfies it.
  - **Startup:** `New` resolves `NOTIFEX_KMS_KEY_ID` (ARN, key id or alias) to the key ARN with `DescribeKey`, and refuses a key that is disabled, pending deletion, asymmetric or not `ENCRYPT_DECRYPT`, or that the role can't describe.
  - **Generate:** AES-256 under the resolved ARN, with the tenant encryption context. The DEK records the ARN, never an alias, so retargeting an alias can't orphan existing DEKs.
  - **Unwrap:** only for accepted ARNs (current, plus `NOTIFEX_KMS_PREVIOUS_KEY_ARNS` during a CMK migration; aliases refused there); anything else is `ErrUnknownKey` without calling KMS. `Decrypt` always names the key, so a ciphertext can't be steered to another CMK.
  - **Errors:** `InvalidCiphertext` and `IncorrectKey` become `crypto.ErrDecrypt`, like the local provider. Throttling, network errors and a disabled key stay operational errors the caller may retry.
- **Wiring:** `app.NewKeyProvider` serves the API, dispatcher, scheduler and the operator CLI. Deployed environments refuse to start without a KMS key id and never fall back to a local key. `KMS_ENDPOINT` (for `local-kms`) is refused when deployed.
- **IAM** (for slice 5): every grant is conditioned on `kms:EncryptionContext:purpose`, as listed in docs/10 §3. The operator TOTP secrets (`operator-totp`) share the tenant-data CMK but not its grants.
- **The AWS SDK core moved from 1.48.2 to 1.50.0** with the KMS module (v1.65.0).
- **Tests:**
  - **Conformance suite** (`internal/crypto/cryptotest`), run against both the local provider and KMS on `local-kms` (pinned by digest; an emulator, never real KMS):
    - round trip; fresh keys;
    - binding to the encryption context (another tenant or purpose, an extra or missing key);
    - tampering with the authenticated tail fails, and no tampering anywhere yields a different key;
    - an unknown key id; concurrent use;
    - field encryption end to end, including a DEK copied to another tenant.
  - **Found while writing it:** `local-kms` puts the key ARN in clear at the start of the wrapped key and ignores it, because the key is named explicitly. The property was tightened to "never a different key", which is the security property.
  - **KMS-specific:** CMK migration (the old key unwraps when listed, is refused when not, and naming the wrong accepted key fails); a key disabled at runtime is operational, not `ErrDecrypt`; startup validation; error mapping.
  - Deployed environments without a key id refuse to start (`internal/app`).
  - **Mutation checks**, each failing a test: any key id accepted, `Decrypt` without the key id, without the context, generate without the context, every error as `ErrDecrypt`, bad ciphertext not `ErrDecrypt`, a disabled key accepted, no size check, the alias stored as the key id.
- **Not verified:** real KMS (8b). In particular, whether real KMS rejects tampering in its blob's metadata header is unknown; the property relied on holds either way.
