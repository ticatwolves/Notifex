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
  - Default: half of `DISPATCH_CONCURRENCY`, rounded up. **Superseded 2026-12-17: off by default (the whole pool); see the amendment at the end.**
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
> Built in slice 4 with four deliberate changes (no `FORCE`, a policy instead of `BYPASSRLS`, a missing scope raises, the scheduler stays on the owner). See the slice 4 amendment below; it overrides this section where they differ.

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
  - Default half the pool, rounded up (**superseded 2026-12-17: no cap unless the quota is set**); the `dispatch_concurrency` quota overrides, clamped to the pool. The operator API refuses values above 500.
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

### Slice 4 — row-level security (built 2026-12-15)
- **Migration `20261215090000_rls_tenant_isolation`** (hand-written; ent doesn't model policies):
  - NOLOGIN group roles `notifex_app` and `notifex_system` (created if missing), with DML grants on all tables and sequences, default privileges for future tables and partitions, and none on `schema_migrations`. Login roles are members, created outside migrations (Terraform in AWS, `deploy/docker/local-roles.sql` in compose, `storetest` in tests), so no password is in a migration.
  - `notifex_current_tenant()` returns `app.tenant_id` as a uuid and **raises** (SQLSTATE 42501) when it is missing or empty.
  - The 27 tenant tables with a non-null `tenant_id` (partitioned parents included) get `ENABLE ROW LEVEL SECURITY`, a `tenant_isolation` policy for `notifex_app` (`USING` and `WITH CHECK` on `tenant_id = notifex_current_tenant()`), and a `system_all` policy for `notifex_system`.
  - `audit_events` (nullable `tenant_id` for user and platform events): the app role reads only its tenant's rows and may append its tenant's or NULL-tenant events; it can't update or delete any.
  - `TestEveryTenantTableHasRLS` fails when a table with `tenant_id` lacks RLS or either policy.
- **Changes from §5, each for a reason:**
  1. **`ENABLE` without `FORCE`.** With `FORCE`, the owner would be confined too, so the rollout §5 describes (policies inert while services connect as the owner, rollback by connection string) would not hold, and migrations and the scheduler would need a scope. Instead, every service that opts in **checks its login at startup** and refuses to start if it is a superuser, `BYPASSRLS`, a member of the table owner, outside its group, or in both groups.
  2. **`notifex_system` sees everything through a `USING (true)` policy, not `BYPASSRLS`.** `BYPASSRLS` is a role attribute that members don't inherit, so each Terraform login would need it; a policy follows group membership. The effect on the tenant tables is the same.
  3. **A missing scope raises instead of matching no rows.** An unscoped relay that saw nothing would look healthy. Raising made the first full run under RLS name every unscoped raw-SQL path (below).
  4. **The scheduler stays on the owner connection**, not `notifex_system`: creating and dropping partitions (ADR-014) needs table ownership. It has no inbound surface and is leader-elected. The API, dispatcher and operator CLI are the RLS-confined services.
- **How the scope reaches Postgres** (`internal/store/entstore/rls.go`), when a system pool is configured (`entstore.New(app, system)`):
  - **Scoped statement outside a transaction:** its own short transaction on the app pool. `BEGIN` and `set_config('app.tenant_id', …, true)` go as one round trip (the tenant is re-parsed and only a canonical UUID is inlined); `COMMIT` when the rows are closed. Transaction-local, so the scope can't outlive the statement on a pooled connection, and it is safe with PgBouncer in transaction mode.
  - **Inside a transaction:** `set_config` runs only when the statement's scope differs from the last one set, and is cleared for an unscoped statement, so a raw query can't inherit an earlier statement's tenant.
  - **Bypassed (`tenantscope.Bypass`):** the system pool. A transaction begun with a bypassed context runs entirely on the system pool. A bypassed statement inside a transaction that began on the app pool is an error (`errBypassInTenantTx`), because a transaction can't change roles.
  - `entstore.New(db)` alone is unchanged: one pool, nothing set (local runs and the scheduler).
  - Raw SQL goes through the same path: sub-stores hold a `client` whose `ExecContext` and `QueryContext` route through the driver, not `*ent.Client`'s.
- **Unscoped paths the first run found, and how each was resolved:**
  - **Scoped** (the method has a tenant id but ran its raw SQL unscoped): `snapshots.Put`, `smsLimits.Reserve/Release/Count`, `usage.Record`, `vendorEvents.Insert/LockParked`, `reputation.Add/Window`, `rollups.Metrics/ErrorCodes/Usage`, `runs.Lock/Counts`, `workflows.Lock`, `memberships.LockOwners`, `audit.Append` (tenant events) and `audit.List`.
  - **Cross-tenant, bypassed with a reason inside the store method:** the outbox relay methods, `scheduled.TakeDue`, `idempotency.DeleteExpired`, receipt sweeps, `reputation.Over/DeleteBefore`, `notifications.Unconfirmed`, retention, rollup jobs and `runJobs.Settle` (new reason `system_job`); `invitations.Consume` (new `invitation`); `credentials.Lookup` for vendor callbacks (new `callback_credential`); `memberships.CountOwnedBy` (`user_memberships`).
  - **Transactions that span tenants start bypassed:** the scheduler's relay and mover, tenant provisioning (`platform`) and accepting an invitation (`invitation`).
- **Wiring:** `DATABASE_SYSTEM_URL` turns RLS on for the API, dispatcher and operator CLI (`app.Store` / `app.OpenStore`, with the role checks above); `/readyz` checks both pools. **Outside local it is required**, as the KMS key is. Compose runs the API and dispatcher as `notifex_app_local` / `notifex_system_local`.
- **Tests:**
  - every store, service, transport and scheduler suite now runs with RLS on (`storetest.Pools`): app and system logins, as deployed; fixtures and assertions keep the owner connection;
  - `TestRLSEnforcedByPostgres` goes around every Go-side guard with raw SQL: unscoped raises; a scoped query sees one tenant even without a `WHERE`; another tenant's rows can't be updated and `WITH CHECK` refuses inserting them; a transaction follows each statement's scope and clears it; the bypass runs as the system login; a bypass can't join an app transaction; the scope never survives on a reused connection;
  - `TestOpenStoreChecksRoles` covers the startup checks;
  - **Mutation checks**, each failing a test: commit becomes rollback, the scope set session-wide, never cleared inside a transaction, set only once per transaction, bypass ignored, a transaction ignoring bypass, bypass allowed inside an app transaction, a scoped statement run unscoped, deployed without a system pool, and each of the role checks dropped.
- **End to end:** `make load-smoke` with the compose stack under RLS: 3,000 triggers at 50/s, every notification sent or delivered, no duplicate claims or usage records, no RLS errors logged.
- **Cost, and an exception to the 10% budget:** accept latency on the same stack, RLS off vs on (steady runs): median 4.6 → 5.6 ms, p99 7.6 → 9.8 ms. That is about +1 ms median and +2 ms p99, inside the SLO (p99 < 100 ms) but over the charter's 10% regression budget, so it is recorded here as a deliberate exception and the new numbers are the baseline. The cost is two extra round trips per scoped statement run outside a transaction. Moving the accept path's pre-transaction reads into its transaction would remove most of it; not done here.
- **Not verified:** RDS (8b). Terraform (slice 5) must create the two login roles with generated passwords in Secrets Manager, and give migrate and the scheduler the owner, the API, dispatcher and operator task the app and system logins.

### Slice 5 — Terraform foundation and database logins (built 2026-12-15)
- **Layout** (`deploy/terraform`, docs/10 §14):
  - `bootstrap/` per account: the state bucket (versioned, KMS-encrypted, TLS-only, public access blocked; S3 native locking), GitHub OIDC roles, budgets and a cost-anomaly alert.
    - **Plan** (pull requests and `main`): `ReadOnlyAccess` plus state.
    - **Apply:** only from the protected GitHub environment of the same name; `AdministratorAccess`, because it manages IAM and KMS. The trust condition is the guard; slice 7 adds the workflows and environment protection.
  - `modules/`: `network`, `secrets-kms`, `rds-postgres`, `sqs-dispatch`, `messaging`, `ecr`, `iam-tasks`, and `foundation`, which composes them.
  - `envs/staging` and `envs/prod`, one account each; the provider refuses any other account id.
- **The stage switch** (`foundation`):

  | stage | RDS | NAT | interface endpoints | min tasks | RDS class |
  |---|---|---|---|---|---|
  | alpha | single-AZ | fck-nat | none | 1 | t4g.small |
  | beta | single-AZ | one NAT gateway | sqs | 1 | t4g.medium |
  | prod | Multi-AZ | NAT per AZ | sqs, sns, kms, secretsmanager, logs, ecr | 2 | t4g.medium |
  | ga | Multi-AZ | NAT per AZ | as prod | 2 | m7g.large |

- **Database logins:**
  - **Ownership:** a NOLOGIN `notifex_owner` owns the schema. `migrate up` with `MIGRATE_MANAGE_ROLES` (required outside local) connects as the RDS master and:
    1. ensures the groups `notifex_owner`, `notifex_app` and `notifex_system`; the master gets `SET` on the owner but not `INHERIT`, so it can't read tenant data without switching role;
    2. applies migrations as `notifex_owner` (`role` as a startup parameter), so every object is the owner's;
    3. ensures the logins:
       - `notifex_app_login` and `notifex_system_login` for the api and dispatcher, and for `cmd/operator` through the database tunnel (ADR-011 amendment, 2026-12-17);
       - `notifex_scheduler_login`, a member of `notifex_owner`, for partition DDL. Its session defaults to the owner role, so partitions it creates are owned like everything else.
  - **Each login is in exactly its group.** Memberships the master granted are revoked; one granted by anyone else fails the run, because a `REVOKE` can't remove another grantor's grant.
  - **Passwords never reach the server in plaintext.** They are sent as SCRAM-SHA-256 verifiers computed in Go, since DDL can't take bind parameters and would otherwise put them in logs or `pg_stat_statements`. All are checked (at least 32 characters) before any login changes.
  - **Where the passwords live:** Terraform generates them as ephemeral values and writes them to Secrets Manager write-only (`secret_string_wo`), so they are never in a plan or state. The API-key pepper and the recipient hash key are generated the same way; OAuth secrets are empty shells filled by hand. Rotation: docs/runbooks/rotate-secrets.md.
  - **No service connects as the master;** only the one-off migrate task does, with the RDS-managed master secret (`manage_master_user_password`).
  - On PG16+, a `CREATEROLE` master can't change `SUPERUSER`, `REPLICATION` or `BYPASSRLS` on another role, even to off. Created logins start without them, and the services refuse `BYPASSRLS` logins at startup.
- **App side:**
  - `DATABASE_PASSWORD` and `DATABASE_SYSTEM_PASSWORD` are merged into the URLs at load, so a secret holds only a password and the URL is plain task config. A URL that already has a password is refused.
  - `foundation` outputs each service's plain environment and secret references for slice 6's task definitions.
  - Every database URL uses `sslmode=verify-full` with the RDS CA bundle at `/etc/ssl/certs/rds-global-bundle.pem`; **slice 6 must add it to the core image.**
- **IAM** (docs/10 §3), built with `jsonencode` so tests can read it:
  - only the dispatcher consumes queues, sends SES email, publishes SMS (topics denied) and assumes tenant SES roles (only with an external id);
  - only the api creates tenant DEKs; operator TOTP is sealed by people in the `operator-access` role and decrypted by the api;
  - every tenant-data key grant except `DescribeKey` is conditioned on the purpose;
  - no wildcard actions;
  - the migrate task role has no AWS permissions;
  - each execution role reads only its service's secrets, decrypting only through Secrets Manager.
- **Other defaults:**
  - RDS: TLS forced, SCRAM only, `log_statement = none`, PITR for 14 days, deletion protection, a final snapshot.
  - Every queue and DLQ uses SSE-KMS, with `maxReceiveCount` 5 and alarms on DLQ depth and queue age.
  - Every key rotates.
  - Flow logs record rejected traffic.
  - fck-nat requires IMDSv2.
- **Checks, all offline** (`make tf-check`):
  - `terraform fmt` and `validate` on every root and module;
  - tflint with the AWS ruleset, built from the Go module proxy;
  - Trivy config scan: no HIGH or CRITICAL. One MEDIUM is accepted in `.trivyignore.yaml`: RDS IAM authentication is off, for the reasons recorded there;
  - `terraform test` on mocked providers: 18 runs across the network, rds-postgres, sqs-dispatch, iam-tasks, secrets-kms and foundation modules.
- **Tests:**
  - **`TestMigrateWithRolesLikeRDS`** runs the deployed migrate path on its own Postgres as a non-superuser `CREATEROLE` master, as on RDS, with every statement logged. It covers:
    - ownership; exact memberships; the services' startup checks; partition DDL by the scheduler login;
    - that the master can't read tenant data;
    - an idempotent rerun with rotated passwords; revoke and refuse of extra memberships; short passwords;
    - that no plaintext password appears in the server log.
  - **Mutation checks:**
    - 20 Terraform mutants, each failing a test: RDS public or unencrypted, TLS not forced, a queue without SSE, `maxReceiveCount` 10, NAT per AZ sharing a gateway, IMDSv1, a DEK grant without its purpose, the api sending email, the topic deny dropped, assume-role without an external id, the scheduler reading the app login, the dispatcher reading the master secret, a wildcard action, a secret stored in state, key rotation off, prod single-AZ, a password in a service URL, the scheduler given a system URL, TLS not verified;
    - 7 Go mutants on the roles code, each failing a test.
- **Not verified:** any real `plan` or `apply` (8b). In particular: AMI and endpoint service names in `ap-south-1`, the SES and SNS account settings, and the RDS parameter values the engine accepts.

### Slice 6 — Compute, edge and the egress proxy (built 2026-12-16)
- **Corrections to §6 as written:**
  - A security group can't deny, so "the proxy's security group denies the VPC CIDR" is built as a **network ACL** on the proxy's own subnets, plus the proxy's own checks, plus in-VPC security groups that admit only groups they name.
  - **Edge: CloudFront now** (owner's decision), not ALB-only. This needs us-east-1 for CloudFront's certificate and WAF: an ADR-008 amendment.
  - The dispatcher's security group keeps 443 to the internet for AWS APIs, so routing through the proxy is enforced by configuration, not the network (threat model R3 residual).
- **Egress proxy** (`internal/egress`, `cmd/egress`, in the core image):
  - CONNECT only; the target must be an IP literal (no DNS in the proxy, so no rebinding); public unicast only (`netguard.PublicAddr`); ports 443, 25, 465, 587 and 1024–65535; the dialer re-checks the address it connects to.
  - Bytes sent ahead of the 200 are refused; 4 KB header cap and a 10 s header deadline; 60 s idle timeout across both directions; 1024 concurrent tunnels (503 beyond); shutdown drains tunnels until the deadline, then cuts them.
  - Metrics `notifex_egress_requests_total{result}`, `notifex_egress_connections`, `notifex_egress_bytes_total{direction}`.
  - **`netguard` proxy mode** (`Guard.WithProxy`): resolves the host, drops every disallowed address, then asks the proxy for each checked IP in turn; TLS still verifies the requested hostname. A proxy 403 is `ErrBlocked`; other failures are `ErrProxy` and the next address is tried.
  - **Wiring:** `RegisterLive` puts every third-party sender behind it; a deployed dispatcher with live vendors refuses to start without `EGRESS_PROXY_ADDR`. AWS SDK calls stay direct. The api's SNS certificate fetch stays direct (it only reaches validated `sns.<region>.amazonaws.com` hosts).
- **Client address behind CloudFront:**
  - A CloudFront Function (`modules/edge/client-ip.js`) sets `X-Notifex-Client-IP` from the viewer address on every request, replacing any client value.
  - `TRUST_CLIENT_IP_HEADER` makes REST (gin's trusted platform, with values that aren't exactly one IP dropped) and gRPC (metadata) key per-IP limits on it; the console forwards it. Off locally.
  - This also fixes gRPC's failed-auth limiter, which saw the load balancer's address.
  - `TRUSTED_PROXIES` in AWS is the private subnets (internal ALB and web tasks).
- **Terraform:**
  - `modules/network`: egress subnets and their ACL.
  - `modules/ecs-services`: cluster, services, task definitions, security groups, Cloud Map names (`api.` and `egress.<env>.notifex.internal`), log groups (logs CMK), autoscaling.
  - `modules/edge`: internal ALB (HTTPS, TLS 1.3 policy, invalid headers dropped, strictest desync mitigation, access logs to S3 with SSE-S3 as ALB requires), host routing with a gRPC target group, CloudFront with a VPC origin, the client-IP function, security headers, WAF and its logging, certificates in both regions, Route 53 aliases.
  - `iam-tasks`: execution-only roles for web and egress. `foundation` composes it all; envs take `domain`, `domain_zone_id`, `core_image` and `web_image` (pinned by digest) and an aliased us-east-1 provider.
  - The core image now ships the RDS CA bundle (checksum-pinned) and the `egress` and `operator` binaries.
- **Checks** (`make tf-check`, all offline):
  - `terraform test`: 30 runs across 8 modules; the CloudFront Function's behaviour under Node (5 tests).
  - Trivy: two more documented exceptions (`.trivyignore.yaml`): the 443 egress rule and the proxy's port list (AWS-0104), and SSE-S3 on the ALB log bucket (AWS-0132). Tests pin exactly which rules may use 0.0.0.0/0.
- **Tests and mutation checks:**
  - Go: proxy tests (refusals never reach the destination, dialer re-check, capacity, slow headers, idle and shutdown cuts), a fuzz target on the request parser, `netguard` proxy-mode tests, TLS hostname verification through the real proxy, each layer blocking alone, client-IP tests for REST and gRPC, and a test that `RegisterLive`'s webhook sender goes through the proxy.
  - 24 Go mutants and 28 Terraform mutants, each failing a test; the four that first survived led to stronger tests (a shutdown upper bound, the `RegisterLive` wiring test, the function tested by behaviour, exact ingress sources).
- **Not verified until 8b:** a real plan and apply; gRPC through CloudFront with a VPC origin and whether the viewer-request function runs for gRPC (threat model R1, R21); long trigger streams against CloudFront's 60 s origin read timeout; the VPC-origin security group lookup on first apply; ECR KMS pulls; the console with a writable root filesystem (Next.js cache).
- **Not built:** PgBouncer (no measured need; RLS is per transaction, so transaction pooling will work), the MCP service (no `cmd/mcp` yet), the OTel collector sidecar (slice 9), a compose egress service (local dispatch uses mock vendors, so it would carry no traffic).


### Slice 7 — CI and deploy pipeline (built 2026-12-16)
- **Deploys go through Terraform, in two applies** (owner's decision): apply the migrate task definition alone (`-target`, the one sanctioned use), run `migrate up` as a one-off ECS task, then apply everything with the new image digests. Terraform stays the only source of truth for task definitions; a deploy costs a few minutes of Terraform. Rejected: registering revisions outside Terraform and `update-service`, because Terraform's image variables go stale and the next infrastructure apply rolls back.
- **Workflows** (all switched off until 8b by the repository variable `DEPLOY_ENABLED`):
  - `deploy.yml`: build the core and console images once (linux/arm64, OCI archives), scan with Trivy, then call `deploy-env.yml` for staging and then prod.
  - `deploy-env.yml`, per environment, in the GitHub environment of the same name with the apply role (OIDC): push with `skopeo --preserve-digests`; targeted apply; `deploy/ci/run-migrate.sh` (refuses a task definition without the image being deployed; must exit 0; waits up to 270 min for concurrent index builds); full apply from a saved plan, shown in the job summary; `deploy/ci/wait-services.sh` (every service on the new image, fails at once when the circuit breaker rolls one back); `deploy/ci/smoke.sh` (api `/readyz`, `/v1/whoami` with the smoke key from `deploy/smoke-api-key`, console `/login`; read-only).
  - `tf-plan.yml`: plan both environments on Terraform pull requests with the read-only role, re-planning with the images in state, into the job summary; same-repository branches only.
  - Configuration is one non-secret repository variable, `DEPLOY_CONFIG` (role ARNs, state bucket, tfvars per environment). The env roots gain a `deploy` output (cluster, subnets, migrate security group, services, hosts, ECR, images); `secrets-kms` gains the `deploy/smoke-api-key` shell.
- **CI:** a `terraform` job runs `make tf-check`; a `workflows` job runs `make actions-lint` (actionlint 1.7.12, every `uses:` pinned by a 40-character SHA with a version comment, and the module names `MIGRATE_TARGET` relies on). Actions are pinned by SHA and the gitleaks and Trivy images by digest; Dependabot proposes weekly grouped action bumps (R5).
- **No-transaction migrations (R18):** a file whose first line is `-- notifex:no-transaction` holds exactly one `CREATE [UNIQUE] INDEX CONCURRENTLY IF NOT EXISTS` or `DROP INDEX CONCURRENTLY IF EXISTS` (unquoted name; no `ON ONLY`, block comments or second statement). Every file, down files included, is checked before anything is applied; `CONCURRENTLY` without the marker is refused.
  - `migrateUp` now applies one file at a time. Transactional files go through golang-migrate as before (one implicit transaction each). A no-transaction file runs on the runner's own session with `ConcurrentLockTimeout` 15 min and `ConcurrentStatementTimeout` 4 h, then its version is recorded (`Force`). On failure the version stays where it was and isn't dirty: an INVALID index left by a failed build is dropped first on the rerun, and `IF [NOT] EXISTS` covers the rest. A partitioned target is refused with the per-partition-then-attach recipe.
  - The whole run holds a notifex advisory lock per migrations table, taken **before** golang-migrate connects (its constructor takes its own lock; the other order deadlocks) and **by polling** `pg_try_advisory_lock`: a blocked `pg_advisory_lock` holds a snapshot, and a concurrent build waits for every older snapshot, so racing migrators deadlocked (found by the test).
- **R19:** `bootstrap/tests` pins both OIDC trust policies (apply: exactly `repo:<repo>:environment:<env>`, one statement, 1 h sessions; plan: pull requests and `main`, `ReadOnlyAccess`). Environment protection is a repository setting for the owner (docs/runbooks/deploy.md): `main` only, required reviewers and no admin bypass on prod.
- **Tests:** parser table tests; on real Postgres: mixed files in order, a failed unique build retried cleanly, partitioned refusal, a malformed file stopping the run before anything applies, the concurrent lock timeout used (and bounded), four racing migrators. `smoke.sh` run against the compose stack (passes; fails on a wrong key without retrying, and on a down api). shellcheck and actionlint (with shellcheck) clean. Mutation checks: 11 on the runner and 8 on the CI guards and trust policies, each failing a test.
- **Not verified until 8b:** any workflow step that touches AWS (OIDC, ECR push, applies, run-task, service waits, smoke through CloudFront); whether ECR keeps the pushed digest; the first deploy, which is by hand (runbook).

### Slice 8 — Load and drill assets (built 2026-12-16)
- **Load scenarios on the local stack:**
  - `make load-pipeline` (`k6/pipeline.sh steady`): a steady trigger rate, then `k6/pipeline.sql` (outbox publish lag from `dispatch_outbox.published_at`, dispatch lag and sends per second from the dispatcher's outcome events, attempts) and `k6/verify.sql`, plus counter deltas from the three ops endpoints (`k6/metrics.sh`, which marks counters of a restarted process).
  - `make load-drain` (`k6/pipeline.sh drain`): the dispatcher stopped while a backlog builds, then started; measures dispatch capacity independent of the accept rate.
  - `k6/verify.sql` takes `-v require_receipts=false` for runs that don't replay SES receipts; the smoke scenario sizes its VUs to the rate.
- **Drills:**
  - `make drill-failover` (`deploy/drills/failover-local.sh`, `k6/failover.js`): Postgres restart, SIGKILLed dispatcher and api under load, with SDK-style retries reusing the Idempotency-Key; checks accept recovery (< 2 min), every trigger accepted, one run per accepted trigger, nothing lost, nothing billed twice.
  - `make drill-restore` (`deploy/drills/restore-local.sh`, `deploy/drills/restore-check.sql`): dump, restore into a scratch database, compare rows per table, schema version and RLS, and check `cmd/migrate` accepts the copy.
  - The AWS versions (forced RDS failover, stopped ECS tasks, RDS point-in-time restore) are written as steps in docs/runbooks/drills.md for 8b.
- **Results** (docs/perf/2026-12-16-pipeline-baseline.md, docs/perf/2026-12-16-drills-local.md): steady 50/s with accept p99 8.4 ms, outbox p99 7 ms, dispatch lag p99 6 ms; drain about 540 sends/s on one dispatcher task; both drills pass.
- **Finding, not fixed here (a dispatch change needs approval):** with one tenant owning a backlog, the per-tenant cap deferred each notification 1.8 times on average (receives 2.8× the sends), because the receive loop fetches up to the pool's free slots, not the tenant's. Correctness holds and the cost is about $2 per million notifications for such a tenant; the proposed fix is to wait briefly for a tenant slot before deferring.
- **Also seen:** a SIGKILLed dispatcher's in-flight messages return only after the 60 s visibility timeout (dispatch lag max 60 s in the drill); SIGTERM releases them (§2).
- **No RTO or RPO target exists yet;** the RDS restore drill in 8b supplies the numbers to set them (an open item before Stage 3).

### Slice 9 — Security sweep, SLOs and runbooks (built 2026-12-16)
- **Security sweep** (`make security`: govulncheck, pip-audit, gitleaks over the history, Trivy on the Terraform, npm audit, and the tests below):
  - `TestNoSensitiveValuesInLogs`: per-run canaries for every kind of sensitive input (recipient email and phone, payload values, a webhook signing secret) through accept → a failed send whose vendor error echoes them → retry → success, at debug level; no canary may appear in any log line. The path never logs recipients at all, masked or not.
  - `TestQueueMessagesCarryIDsOnly`: the raw SQS messages (ElasticMQ) have exactly the envelope's id fields and no canary in the body or any attribute.
  - `TestCredentialIsolation`, end to end through the worker: each tenant sends with its own credential; a notification pointed at another tenant's credential fails closed; another tenant's sealed secret copied onto a credential doesn't open.
  - 3 Go mutants (log the vendor error text, debug-log recipients, an extra envelope field) are each caught.
  - Dependency audits: `pip-audit` (pinned 2.9.0) now runs in the Python SDK gate; clean. npm audit: the console has one **low** advisory (minimatch, in lint tooling; below the high threshold), the Node SDK none.
- **Metrics pipeline:** an ADOT collector sidecar (v0.51.0, pinned by digest) in the api, dispatcher and scheduler tasks; not in the egress proxy, which has no task role by design (slice 6).
  - It scrapes the task's Prometheus endpoint, keeps an allowlist (9 metric names, about 25 series), and writes embedded-metric documents to one log group (`/notifex/<name>/metrics`, 3-day retention, logs CMK); CloudWatch extracts them into `Notifex/<env>`. Dimensions are declared (`service`, plus `outcome` or `table`), so no tenant or per-request label can become a metric.
  - Traces go to X-Ray after the sidecar strips the client address, user agent and full URLs (the HTTP and gRPC middleware record them by convention).
  - Non-essential, read-only, 128 MiB cap. The task roles of those three services gain `logs:CreateLogStream/DescribeLogStreams/PutLogEvents` on the metrics log group only, and X-Ray's two write actions on `*` (X-Ray has no resource-level permissions; the IAM test allows exactly those).
  - Verified against the real collector image: the config loads; scraping the local stack produced exactly the declared series (captured at a stand-in CloudWatch endpoint, nothing sent to AWS); a span with a client address, user agent and tokenised URL reached the stand-in X-Ray endpoint without them, and with them when the strip processor was removed (control).
  - Found while verifying: `notifex_scheduler_job_failures_total`'s `job` label collides with Prometheus' own and is renamed `exported_job`, so that metric is exported per service only.
- **Changed from the plan:** the accept SLOs (latency p99, availability) alarm on the load balancer's own metrics, per api target group (REST and gRPC), not on the sidecar's histograms: CloudWatch computes true percentiles there, and it doesn't depend on how the exporter converts Prometheus histograms.
- **Alarms** (`modules/alarms`): two topics per environment, **page** and **ticket**, encrypted with a new `alerts` CMK that only CloudWatch (this account) may use; the topic policy lets only this environment's alarms publish, over TLS.
  - Page: accept p99 > 100 ms (5 min), no healthy api targets, 5xx > 1% (5 min), error-budget fast burn (14.4× over 1 h), outbox lag > 5 s, no scheduler leader, data-key unwrap errors, egress proxy down, RDS CPU/storage/connections, queue age > 300 s, DLQ > 0, SMS spend 90%.
  - Ticket: slow burn (6× over 6 h), queue age > 30 s, scheduler job failures, poison messages, partition coverage < 3 days, metrics missing (the sidecar alarms treat missing data as OK, so the pipeline's silence alarms on its own), SES bounce/complaint rates, SMS spend 70%.
  - The alarms that existed before (DLQ, queue age, SMS spend) had no topic to notify; they are now routed.
  - Thresholds are `var.slo`, defaulting to docs/07; a CloudWatch dashboard shows the same signals.
  - Not alarmed: estimated charges (the bootstrap's Budgets and Cost Anomaly Detection email the owner; a billing alarm needs a us-east-1 topic), Spot interruption rate (no native metric; queue age catches the effect), NAT bytes (anomaly detection). Multi-AZ RDS instances have no replica-lag metric.
  - **Found by the composed test:** the per-target-group alarm keys were first derived from target-group ARNs, unknown until apply, so the first real plan would have failed; they are now static (`rest`, `grpc`).
- **Runbooks:** `alerts.md` (every alarm has an anchored section; a Terraform test fails otherwise), `dlq.md`, `kms.md`, `sms-spend.md`, `database.md`; with `deploy.md`, `rotate-secrets.md` and `drills.md` from earlier slices. docs/07 gains where each SLO is measured and the **error budget policy** (Stage 3 gate).
- **Tests:** `modules/alarms` (routing, the paging set, SLO thresholds and burn rates, tunability, runbook coverage), ECS (sidecar placement, pinning, essential flag, memory cap, namespaces, dimensions, span stripping), IAM, queues and KMS (severity routing, the alerts key), foundation (everything composed and routed). 16 Terraform mutants, each caught.
- **Log retention** was open here (docs/10 said 14/7 days, the ECS module defaulted to 30); decided by the owner on 2026-12-17: at most 7 days (amendment at the end).

## Phase 8a exit (2026-12-16)
All nine slices are built and committed on `feat/phase8`, verified offline: nothing has been planned or applied against AWS. **8b needs, in order:**
1. **Owner:** create the accounts; set the GitHub environment protection and `DEPLOY_CONFIG` (docs/runbooks/deploy.md); fill each env's tfvars.
2. **First deploy by hand** (docs/runbooks/deploy.md), then **subscribe on-call to the page and ticket topics** and fire a test alarm (docs/runbooks/alerts.md).
3. **Owner:** SES production access and SNS SMS spend quota, per account.
4. Staging: the forced-failover and restore drills (docs/runbooks/drills.md); capacity tests at 2× and then 5–10× expected peak, and a 4-hour soak (docs/07); tune `var.slo` from them.
5. Verify what only AWS can show: gRPC and long trigger streams through CloudFront (R21), RDS rejecting a tampered wrapped key's header, the collector's metrics landing in `Notifex/<env>`.

**Decided 2026-12-17 (owner):** every log is kept at most 7 days (see the amendment below). The per-tenant cap is off by default (amendment below). **Pending decisions:** billing export provider (deferred, §1).

### Amendment — log retention at most 7 days (owner decision, 2026-12-17)
Replaces docs/10's 14 days (prod) / 7 (staging) and the ECS module's 30-day default. Every log store Terraform creates keeps at most 7 days: service logs, VPC flow logs (were 90), SNS SMS delivery logs (were 30; they hold phone numbers), WAF logs in us-east-1 (were 30; they hold client IPs, R20), and ALB access logs in S3 (were 90: now 6 days, plus 1 as a noncurrent version of the versioned bucket). The metrics log group stays at 3. The retention variables accept only 1, 3, 5 or 7, and module tests pin the values.
- **Consequence:** an investigation that starts more than a week after an event has no logs to read; run, notification and audit records in Postgres (90 days for metadata, ADR-006) are the longer trail.
- **Not covered:** X-Ray keeps traces a fixed 30 days and can't be shortened; they carry ids only (R24). If traces must also stay within 7 days, the option is to stop sending them to X-Ray.

### Amendment — per-tenant concurrency cap off by default (owner decision, 2026-12-17)
The slice 8 drain showed the default cap (half the pool) deferring each notification of a tenant that owns the backlog about 1.8 times, for no benefit when no other tenant is waiting. Options considered: remove the cap entirely; keep it but off by default; keep it on and wait briefly before deferring. **Decision: off by default.** A tenant without the `dispatch_concurrency` quota may hold the whole pool, so nothing is deferred and the extra queue traffic is gone. The code, `Delivery.Defer` and the quota stay as an incident lever: an operator caps one tenant (audited, with a reason) without a deploy.
- **Consequence:** fairness between tenants rests on SQS fair queues, which balance how long each tenant's messages wait to be received but not how long they hold a handler. One tenant with a slow endpoint can fill a task's handlers for up to 15 s per send until an operator caps it (R14). Queue-age alarms and autoscaling on queue age are the signal and the buffer.
- **If this proves wrong:** setting the default back is a one-line change (`NewTenantCaps`), tested by `TestTenantCapLimits` and `TestNoCapByDefault`.

### Amendment — database tunnel replaces the operator task (2026-12-17)
Closes 8b gaps 1 and 2 (`docs/runbooks/phase-8b.md`): the first platform operator, and SQL access for the drill checks. Details in the ADR-011 amendment of the same date. Changes here: the `operator` one-off task and its roles are gone; a `tunnel` task definition, security group and task role take its place in `ecs-services` and `iam-tasks`; the cluster logs no ECS Exec output; the new `operator-access` module holds the MFA-only role; `foundation` and both envs output `operator_access` (ids and ARNs, no secrets) for the scripts. Terraform tests cover each property, and 14 mutations were each caught.
