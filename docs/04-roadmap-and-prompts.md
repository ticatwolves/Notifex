# 04 — Roadmap and Ready-to-Use Prompts

> Updated 2026-11-27 for ADR-004 to ADR-008.

Work in phases. Each phase ends with a demo-able, tested slice. Start every phase in **plan mode**, review, then execute. Tell Claude Code: *"Read CLAUDE.md and docs/ (including docs/adr/) first."*

## Phase 0 — Foundations
- Repo scaffold, Makefile, docker-compose (**postgres, elasticmq**, mock vendors), CI (lint, test -race, buf, migrations check).
- ent schemas for core entities, migrations, `store.Store` interface + ent implementation, tenant-scoping helpers.
- `crypto.KeyProvider` (local key in dev, KMS interface for AWS) and per-tenant DEK lifecycle.
- Daily partitioning helpers for `notifications` / `notification_events`.
- Config, slog, OpenTelemetry, Prometheus wiring.

> **Prompt:** "Read CLAUDE.md, docs/ and docs/adr/. Plan Phase 0: scaffold the repo per the target layout, set up docker-compose with Postgres and ElasticMQ, CI, the ent schemas for Tenant, User, Membership, Application, Environment, ApiKey, and the KeyProvider interface with a local implementation. Show the plan, the store interface and the KeyProvider interface first. Don't write code until I approve."

## Phase 1 — Control plane core
- Registration, login, OAuth, sessions; tenants, memberships, RBAC middleware with the permissions matrix.
- Applications, environments, API keys (hash, prefix, revoke).
- Plans and limits (quotas, `platform_sms_daily_limit`, sandbox flag); operator realm basics.
- Audit events on every mutation.

> **Prompt:** "Implement auth (password + Google/GitHub/Microsoft OAuth) and RBAC per docs/03. Add a table-driven permission test covering every role × capability. Every mutation writes an audit event."

## Phase 2 — Workflows, templates, credentials, rendering
- Workflow, Action, Template CRUD; payload schema validation; template renderer with brand injection; preview endpoint.
- Brand profile and policy CRUD (incl. `payload_retention_days` 1–7).
- **ChannelCredential** CRUD with platform/BYO modes and resolution order (ADR-005); BYO secrets encrypted via KeyProvider.
- **Plan approved 2026-11-27** (ADR-012, ADR-013). Slices: 1 contract + ADRs · 2 renderer · 3 brand + policy · 4 workflows, actions, templates, preview · 5 channel credentials · 6 sweep + docs. Deferred: action `conditions`, workflow exposure flags, real credential verification (Phase 3/4).
- **Built 2026-11-28** (branch `feat/phase2-contract`): every Phase 2 operation in the OpenAPI spec is implemented and contract-tested. The BOLA sweep covers every tenant-scoped admin route at every id depth, plus ids in query strings and bodies (52 routes, 111 calls).
- **Handed to Phase 3** (built here, used there): `tenant.Service.EffectiveBrand` / `EffectivePolicy` and `credential.Service.Resolve` for the snapshot at accept; `credential.Service.Secret` for dispatch; `workflow.CompileSchema` for payload validation (compile once per workflow, cache); the renderer's locale order (ADR-012 §7, `template_missing`).
- **Phase 3 must add:** the dialer-level check on resolved addresses for SMTP and webhooks (`credential.PublicAddr`, DNS rebinding); the policy engine (quiet hours, rate limits, allowed channels) over the stored policy; content guardrails for platform senders (ADR-005).

> **Prompt:** "Implement the sandboxed template renderer and the preview endpoint. Include brand variables, per-channel validation (SMS ≤ 3 segments, push size, Slack blocks), and fuzz tests for the renderer. Then plan the ChannelCredential model and resolution (env BYO → app BYO → tenant BYO → platform) per ADR-005; wait for approval before the schema."

## Phase 3 — Trigger and dispatch (the critical path)
- **Plan approved 2026-11-28** (ADR-014). Slices: 1 contract + ADR-014 · 2 data model (partitioned notifications, config snapshots) · 3 trigger intake · 4 JobQueue, sqsqueue, outbox relay, scheduler · 5 dispatcher core · 6 channel adapters · 7 load smoke + docs.
- **Built 2026-11-28** (branch `feat/phase3`): everything below, with the decisions as built recorded in ADR-014's slice amendments. Webhook endpoints live in the `webhook/signing` credential (`config.url`). Local load smoke: `make load-smoke` (results in `docs/perf/`).
- **Handed to Phase 4:** delivery receipts (SES events, SNS SMS logs, Twilio and SendGrid callbacks) to move email and SMS from `sent` to `delivered` and bill BYO email/SMS (ADR-014 §6); the `sent_unconfirmed` sweeper; push, Outlook and WhatsApp adapters behind the same `channel.Sender` registry.
- **Handed to Phase 5:** run status rollup (runs stay `accepted`/`failed` until then), payload purge and partition drop, the timeline read model over `notification_events`.
- **Handed to Phase 8:** egress allowlist proxy behind `netguard`; shared (cross-task) rate limits if load tests show the need; dispatcher IAM per the ADR-014 slice 6 amendment; per-endpoint circuit breaking for slow webhook endpoints (threat model R14).
- Trigger intake (REST first): auth, idempotency, quota, credential resolution, **atomic platform-SMS daily reservation**, snapshot, encrypted payload, **single-transaction write of run + notifications + outbox / scheduled_dispatch**, fast-path publish.
- `JobQueue` with `sqsqueue` and `inmem` impls; outbox relay and scheduled_dispatch mover in the scheduler (leader lease).
- Dispatcher: per-channel SQS consumers, conditional claim with lease, visibility heartbeat, policy engine (defer/deny), jittered backoff via delay re-publish or scheduled_dispatch, retryable vs permanent classification, business dead-letter, poison DLQ.
- Usage records in the same tx as billable transitions (ADR-007).
- Channel registry with email (SES), SMS (**SNS** platform + Twilio BYO), Slack, webhook adapters and `MockVendorClient`.

> **Prompt:** "Plan, then implement trigger intake and the dispatcher per docs/02 and ADR-004. I want: one-transaction accept writing run + notifications + dispatch_outbox, idempotency with request-hash mismatch → 409, snapshot at accept including credential refs, outbox relay with SKIP LOCKED, per-channel SQS consumers with MessageGroupId = tenant_id, conditional claim with lease, jittered backoff (≤ 15 min via delay, longer via scheduled_dispatch), retryable vs permanent errors, and usage_records unique on notification_id. Integration tests against real Postgres + ElasticMQ: API crash after commit (relay publishes), duplicate SQS delivery (one send), consumer crash mid-send (lease expiry → redelivery), concurrent daily-SMS reservations never exceeding the limit, two tenants never seeing each other's data, and duplicate receipts never double-billing."

## Phase 4 — More channels and gRPC
- **Plan approved 2026-11-28** (ADR-015). Slices: 1 contract + ADR-015 · 2 receipt core, 72 h sweeper, platform SES events (SNS → SQS), sender reputation · 3 signed callbacks (SendGrid, Twilio, BYO SES) · 4 push (FCM, APNs) · 5 WhatsApp Cloud API · 6 Outlook (Graph) + Teams (Workflows) · 7 gRPC + parity · 8 sweep. Platform Outlook/Slack install flows moved to Phase 6; gRPC streaming to Phase 5.
- **Built 2026-11-28** (branch `feat/phase4`): everything below, with what was built recorded in ADR-015's slice amendments. Local smoke with receipts: `docs/perf/2026-11-28-smoke-receipts.md`.
- **Handed on:** to Phase 5, `StreamNotificationEvents` (with the timeline), run-status rollup, payload purge; to Phase 6, platform Slack and Outlook install flows (OAuth admin consent) and onboarding docs for receipts (SendGrid verification key, SNS `SignatureVersion=2`, a Graph application access policy, the WhatsApp verify token); to Phase 8, SNS SMS delivery-log ingestion, the egress proxy, staging load tests of callbacks and gRPC; right after Phase 4 merges, `make buf-breaking` joins CI.
- Push (FCM/APNs, BYO only), Outlook/Teams (Microsoft Graph), WhatsApp (BYO, template-message rules).
- gRPC service sharing the same service layer; buf setup.
- Vendor delivery callbacks → status updates (SES events, SNS SMS delivery-status logs, Twilio DLR, WhatsApp), `sent_unconfirmed` sweeper (72 h).

> **Prompt:** "Add the Outlook channel via Microsoft Graph behind VendorClient with a mock, and the WhatsApp channel enforcing approved-template variables in Validate. Then add the gRPC transport reusing the trigger service. Don't duplicate business logic in transports."

## Phase 5 — Observability product
- **Plan approved 2026-11-28** (ADR-016). Slices: 1 contract + ADR-016 · 2 data model (event dimensions, `workflow_key`, `replay_of`, rollup/usage/alert tables) · 3 retention (purge, partition drop, coverage) · 4 run status + run reads · 5 cancel + replay · 6 rollups, metrics, failures, usage · 7 gRPC streaming · 8 tenant alerts · 9 sweep.
- **Built 2026-11-29** (branch `feat/phase5`): everything above, with what was built recorded in ADR-016's slice amendments. Irreversible jobs (purge, metadata cleanup) and alerts are off or dry-run outside local until enabled (`PURGE_ENFORCE`, `PARTITION_DROP_ENFORCE`, `ALERTS_ENABLED`).
- **Handed on:** recipients on alert rules (contract change); cancel/replay over gRPC; change-driven re-evaluation of settled runs if the rotating finalizer's lag matters at volume; server-sent events for the Phase 6 console; the non-transactional migration mode before production (threat model R18).
- Notification timeline, run views, per-workflow/channel/tenant metrics (aggregates + rollups), failure drill-down, replay/cancel (respecting purge), tenant alerts, usage views.
- Retention: hourly payload purge job, daily partition create/drop (≈ 100 days), "payload expired" UX.

> **Prompt:** "Implement the observability read model: notification timeline, per-workflow success/failure/latency aggregates, the replay endpoint (409 payload_expired after purge), and the purge + partition jobs per ADR-006. Propose the rollup strategy first."

## Phase 6 — Console (Next.js)
- Dark ops-console UI: onboarding, apps, workflow builder, template editor with live preview (SMS segment counter), runs explorer, notification timeline, dashboards, members/roles, brand/policy (retention slider 1–7 days), **channel credentials (platform vs BYO)**, usage and daily SMS remaining, API keys, audit log.
- Server components for data, typed API client generated from OpenAPI.
- **Plan approved 2026-11-29** (ADR-017). Slices: 1 contract + ADR-017 · 2 backend gaps (console cancel/replay, SMS remaining) · 3 web scaffold + CI · 4 auth · 5 tenant admin · 6 workflows + templates · 7 channel credentials · 8 runs + timelines · 9 dashboards · 10 sweep (Playwright, axe, Lighthouse). Platform Slack/Outlook install flows move to their own phase after this one; no operator UI.
- **Built 2026-11-29** (branch `feat/phase6`): everything above, with what was built recorded in ADR-017's slice amendments. The console is a BFF: the browser never reaches the API, sessions live in an HttpOnly cookie, mutations are CSRF-checked server actions, nothing tenant-specific is cached. Quality gates: Playwright journeys (golden path, each role, every page) with axe, Lighthouse floors, a client bundle budget with a server-string leak scan, `npm audit`. Console runbook: `docs/runbooks/console.md`.
- **Handed on:** to the integrations phase, platform Slack/Outlook install flows and receipt onboarding (SNS `SignatureVersion=2`, the Graph application access policy command; threat model R15, R16); to Phase 8, `TRUSTED_PROXIES` set to exactly the ALB and web subnets, a real-provider OAuth smoke test in staging, and a configurable rollup interval if the dashboard journey's wait (up to about 7 minutes) slows CI too much; server-sent events only if polling is measured as insufficient.

> **Prompt:** "Build the console shell, auth flow, and the runs explorer with the notification timeline view in Next.js App Router (server components, Tailwind v4, dark ops aesthetic). Use the generated OpenAPI client. Handle Next 16/React 19 async params/cookies/headers correctly."

## Phase 7 — SDKs and Terraform provider
- Go, Node, Python SDKs with retries/idempotency/typed errors (incl. per-notification errors); docs and quickstarts.
- Terraform provider: trigger and observe only (ADR-018), not configuration resources.
- **Plan approved 2026-11-30** (ADR-018). Slices: 1 contract + ADR-018 · 2 backend (API key `kind`, `exposed_to_terraform`, default deny in `trigger.Service`, `Notifex-Client` source, data-plane workflow read, console controls) · 3 Go SDK · 4 Node SDK · 5 Python SDK · 6 Terraform provider (data source + action) · 7 sweep (cross-transport parity, quickstarts). REST only; no CLI, GitHub Action or gRPC transport yet; nothing published.
- **Built 2026-12-14** (branch `feat/phase7`): everything above, with what was built recorded in ADR-018's slice amendments. Go, Node and Python SDKs (`sdk/`), each with unit, contract (against the OpenAPI spec) and stack tests; the Terraform provider (`terraform-provider-notifex`) with acceptance tests on Terraform 1.14 and latest; Terraform default deny on the API (key kind plus exposure flag); `make clients-parity` checks REST, the three SDKs and the Terraform action give equivalent runs.
- **Handed on:** publishing (package names, registries, accounts, provenance: the owner's call) and a default base URL once the production domain exists; a gRPC transport for the Go SDK; the CLI, GitHub Action and MCP server with the integration-credential model (docs/12 T3–T6); a trigger `dry_run` contract change; an OpenTofu check of the provider. To Phase 8: messages a killed dispatcher's long poll was holding reappear only after the 60 s visibility timeout (reproduced locally); measure on SQS during deploys and consider releasing in-flight messages on shutdown.

## Phase 8 — Scale and production hardening
- Load tests (k6) for accept path, outbox lag and dispatch throughput; fair-queue noisy-neighbor test; per-tenant concurrency caps; autoscaling on SQS queue age.
- Terraform for AWS (ECS/RDS/ALB/SQS/SNS/SES/KMS) in ap-south-1; **flip RDS Multi-AZ, NAT per AZ, ≥ 2 tasks per service** (ADR-008) and run the forced-failover drill under load.
- SNS SMS: production access + spend quota raise for each account; platform-wide SMS cap and spend alarms.
- KMS for tenant DEKs; RLS defense in depth; backup/restore drills; SLOs and runbooks.
- Security review: SSRF on webhook channel, key handling, PII in logs and queues, credential isolation, dependency audit.
- Metering → billing provider; AWS Marketplace readiness checklist.
- **Plan approved 2026-12-15** (ADR-019): split into **8a** (built and verified offline, branch `feat/phase8`) and **8b** (run against real AWS accounts).
  - **8a slices:** 1 ADR-019 · 2 dispatcher hardening (release unstarted messages on SIGTERM, per-tenant concurrency cap per channel with deferral) · 3 KMS key provider · 4 RLS (`notifex_app` / `notifex_system`, rollout by connection string) · 5 Terraform foundation · 6 Terraform compute and edge (WAF rate rule, webhook egress proxy, SQS-age autoscaling) · 7 CI and deploy pipeline (Terraform checks, SHA-pinned actions, OIDC deploy disabled until 8b, `CONCURRENTLY` migrations) · 8 load and drill assets · 9 security sweep, SLOs, runbooks.
  - **Built so far:** slices 1–6 committed (slice 6 added the CloudFront edge, ADR-008 amendment); slice 7 added the CI and deploy pipeline (deploys through Terraform in two applies, switched off until 8b); slice 8 added local load and drill assets (`make load-pipeline`, `load-drain`, `drill-failover`, `drill-restore`) with baselines in docs/perf; slice 9 adds the security sweep (`make security`), the telemetry sidecar, SLO alarms routed to page and ticket topics, and a runbook for every alarm. **8a is complete;** what 8b needs is listed at the end of ADR-019.
  - **8b (owner's accounts):** apply staging then prod, capacity tests and soak, forced-failover drill, SNS/SES production access and quotas, RDS restore. Steps and scripts: docs/runbooks/phase-8b.md and `deploy/8b/`.
  - **Deferred:** billing export (Stripe or Razorpay is the owner's call), SNS delivery-log ingestion, AWS Marketplace checklist.

## Reusable prompts

**Review:** "Review the diff as a staff engineer. Look specifically for tenant leakage, missing idempotency, unbounded queries, secrets/PII in logs or queue messages, missing audit events, races in claim/lease and daily-limit reservation, and double billing. Be blunt."

**Test gap check:** "List behaviors in internal/<pkg> not covered by tests, ranked by risk. Write the top three."

**Adding a channel:** "Add channel `<name>` following the Channel/VendorClient pattern: adapter, registry entry, SQS queue + DLQ (Terraform), template schema + validation, credential modes, mock client, tests for retryable vs permanent errors, docs update."

**Schema change:** "Propose the ent schema change and migration for <X>, including indexes for the access patterns, partitioning/retention impact, encryption of sensitive columns, and impact on tenant scoping. Wait for approval before generating."

## Decisions settled (see ADRs)
1. Vendors: platform-managed **and** BYO; platform SMS via SNS with per-tenant daily limits, no DLT in v1 → ADR-005.
2. Payload retention 1–7 days (max 7), metadata 90 days, per-tenant envelope encryption, 7-day schedule horizon → ADR-006.
3. Single region ap-south-1; multi-AZ network/compute from day one, RDS Multi-AZ before prod → ADR-008.
4. Pricing per delivered notification; platform SMS bills on sent → ADR-007.
5. SQS from day one with outbox; Kafka later behind `JobQueue` → ADR-004.

## Still open
- Statutory retention period for billing records (confirm with finance before GA).
- What would justify adding Kafka (e.g. event streaming to tenants, analytics fan-out, replay); define when it comes up.
- India DLT / third-party SMS providers as platform options (post-v1 enhancement).
