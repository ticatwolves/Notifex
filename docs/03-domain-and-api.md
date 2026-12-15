# 03 — Domain Model and API Contracts

> Updated 2026-11-27 for ADR-004 to ADR-008.

## Entities (ent schemas — start with these, refine as needed)
All tenant-owned entities carry `tenant_id`, `created_at`, `updated_at`. Ids are UUIDv7. Scoping and foreign keys: ADR-010. 🔒 = envelope-encrypted column (per-tenant DEK, ADR-006). ⏳ = purged at tenant payload retention.

| Entity | Key fields |
|---|---|
| `Tenant` | id (caller-generated, ADR-010), name, slug, status, plan, quotas (JSON; `dispatch_concurrency` = handlers per channel per dispatcher task, 0–500, 0 = default half the pool, ADR-019 §3), `platform_sms_daily_limit`, `sandbox` (bool, default true; lifted by operator), `dek_wrapped` (NULL after crypto-shred), `dek_key_id`, `dek_version` |
| `User` | email, password_hash?, oauth identities, status |
| `Membership` | tenant_id, user_id, role (`owner/admin/developer/viewer`) |
| `BrandProfile` | tenant_id, application_id? (override; null fields inherit), display_name, logo_url (https), colors (JSON), email from_name / reply_to, footer_text, legal_text, support_url, default_locale. One per scope |
| `Policy` | tenant_id, application_id? (override; null fields inherit), quiet_hours (start, end, timezone, use_recipient_timezone, channels), rate_limits_per_minute (per channel), allowed_channels, max_attempts (1–10, default 5), `payload_retention_days` (1–7, default 7; **tenant policy only**). One per scope. Masking of recipients is always on, not a setting |
| `Application` | tenant_id, name, key (slug), description |
| `Environment` | tenant_id, application_id, name (`dev/staging/prod`); composite FK (tenant_id, application_id) |
| `ApiKey` | tenant_id, application_id, environment_id, name, `kind` (`backend` default, or `terraform`: only exposed workflows, no cancel/replay; ADR-018), prefix, hash, scopes, expires_at, last_used_at (throttled to 1/min), revoked_at; composite FK (tenant_id, application_id, environment_id) |
| `ChannelCredential` | tenant_id, application_id?, environment_id? (composite FKs), channel, provider, `mode` (`platform/byo`), name, config (non-secret JSON), `secret_ciphertext` 🔒 (per provider), secret_hint, status (`pending/verified/disabled`; pending and verified are usable), verified_at, rotated_at. At most one non-disabled per scope and channel. ADR-013 |
| `Workflow` | tenant_id, application_id, key (stable slug, unique per application), name, description, payload_schema (JSON Schema 2020-12, optional, ≤ 64 KiB, no remote `$ref`), status (`draft/active/archived`), `exposed_to_terraform` (bool, default false; ADR-018). The MCP exposure flag (doc 12) is added with MCP |
| `Action` | tenant_id, workflow_id, channel (one action per channel per workflow), enabled. `conditions` are added when they are evaluated (not before Phase 3) |
| `Template` | tenant_id, action_id, locale (unique per action), content by channel: email subject/html/text/layout, sms text, slack text/blocks, webhook body (ADR-012) |
| `ConfigSnapshot` | tenant_id, hash (SHA-256 of canonical JSON), doc (JSONB: workflow, enabled actions, all their templates, effective brand and policy, resolved credential refs), created_at. PK (tenant_id, hash); immutable, deduplicated, deleted when no run references it (ADR-014 §2) |
| `Run` | tenant_id, application_id, environment, workflow_key, snapshot_hash → `config_snapshots`, `payload` 🔒⏳, context (JSONB), idempotency_key, source, actor, status, schedule_at |
| `Notification` | tenant_id, run_id, channel, `recipient` 🔒⏳, recipient_masked, recipient_hash (keyed HMAC), status, attempt, `lease_until`, last_error_code, last_error (redacted), vendor_message_id, `credential_id`, `credential_mode`, `billing_basis` (`delivered/sent`), `rendered_content` 🔒⏳, `vendor_response` 🔒⏳, terminal_at, purged_at. **Partitioned daily on created_at.** |
| `NotificationEvent` | tenant_id, notification_id, type, at, detail (redacted) — the timeline. Partitioned daily. |
| `DispatchOutbox` | id (bigserial), tenant_id, notification_id, channel, delay_s (≤ 900), attempt, created_at, published_at |
| `ScheduledDispatch` | tenant_id, notification_id, due_at, reason (`scheduled/deferred/backoff`), attempt |
| `PlatformSmsUsage` | tenant_id, day (UTC date), count — PK (tenant_id, day) |
| `IdempotencyRecord` | tenant_id, key, request_hash, run_id, expires_at (24 h); written in the accept transaction (ADR-014 §3) |
| `SchedulerLease` | name, holder, expires_at: one scheduler leader at a time (ADR-014 §7) |
| `AuditEvent` | tenant_id?, actor_type, actor_id, action, entity_type, entity_id, before/after (redacted), request_id, created_at |
| `UsageRecord` | tenant_id, `notification_id` (UNIQUE), channel, credential_mode, billing_basis, country, billable_at, unit_price_ref |
| `UsageDaily` | tenant_id, day, channel, credential_mode, country, count |

Removed: `DispatchJob` (replaced by SQS + `DispatchOutbox` + `ScheduledDispatch`), `VendorCredential` (renamed `ChannelCredential`).
No `workflow_versions` or `template_versions`. Snapshots on `Run` provide historical fidelity.

## Statuses
- Run: `accepted → processing → completed | partially_failed | failed | canceled`. From Phase 5 a finalizer settles runs (ADR-016 §3): settled when nothing is queued, deferred, sending or retrying; `completed` if every notification is sent or delivered, `failed` if none is, `partially_failed` otherwise; re-evaluated for 4 days after it settles, so a late bounce can move `completed` to `partially_failed`; unsettled runs (including scheduled ones) are evaluated at any age.
- Notification: `queued → deferred? → sending → retrying? → sent → delivered`, terminal alternatives `sent_unconfirmed | failed | suppressed | canceled | expired`.
  - `sent_unconfirmed`: no receipt 72 h after `sent` for a notification billed on `delivered` (not billed). Notifications billed on `sent` (platform SMS, push) are never swept. A late `delivered` receipt still moves it to `delivered` and bills it (ADR-015 §1).
  - Receipts (ADR-015) move `sent` → `delivered` or `failed` (`bounced`, `recipient_rejected`, …); complaints, opens and reads are timeline events only. Statuses never move backwards.
  - `suppressed`: policy deny. `expired`: exceeded 48 h retry/deferral window.
- Billable when: `billing_basis = delivered` and status reaches `delivered`; or `billing_basis = sent` (platform SMS) and status reaches `sent`.

## Retention (ADR-006)
| Data | Retention |
|---|---|
| 🔒⏳ columns (payload, recipient, rendered content, vendor response) | `payload_retention_days` (1–7) after `terminal_at`, then set NULL, `purged_at` set |
| Notification/Run/Event metadata | 90 days (partition drop at ≈ 100 days) |
| UsageRecord / UsageDaily | statutory |
| AuditEvent | per compliance plan (separate from payload retention) |

## Roles and permissions (tenant console)
| Capability | viewer | developer | admin | owner |
|---|---|---|---|---|
| View apps/workflows/runs/metrics/failures | ✓ | ✓ | ✓ | ✓ |
| View billable usage | | | ✓ | ✓ |
| Edit workflows/templates | | ✓ | ✓ | ✓ |
| Create/revoke API keys | | ✓ (non-prod) | ✓ | ✓ |
| View channel credential metadata (never secrets) | | ✓ | ✓ | ✓ |
| Manage channel credentials, brand, policy (incl. retention) | | | ✓ | ✓ |
| Replay/cancel notifications | | ✓ | ✓ | ✓ |
| Manage members and roles | | | ✓ (not owners) | ✓ |
| Billing, plan, delete tenant (crypto-shred), transfer ownership | | | | ✓ |

**Platform operator** is a separate realm (not a tenant role): tenant suspension, sandbox lift, plan limits (incl. `platform_sms_daily_limit`), platform-wide SMS cap, global health, with audited access.

## Trigger API (REST)
`POST /v1/trigger` — header `Authorization: Bearer <api_key>`, header `Idempotency-Key: <uuid>`
```json
{
  "workflow": "order_shipped",
  "recipients": [
    { "id": "r1", "email": "a@example.com", "phone": "+919999999999",
      "push_tokens": ["..."], "slack_user": "U123", "whatsapp": "+919999999999",
      "locale": "en", "timezone": "Asia/Kolkata" }
  ],
  "payload": { "order_id": "A123", "tracking_url": "https://..." },
  "context": { "source": "checkout-service", "trace_id": "..." },
  "channels": ["email", "sms"],
  "schedule_at": "2026-12-01T09:00:00Z"
}
```
Response `202`:
```json
{ "run_id": "run_...", "status": "accepted",
  "notifications": [
    { "id": "ntf_...", "channel": "email", "recipient_ref": "r1", "status": "queued" },
    { "id": "ntf_...", "channel": "sms", "recipient_ref": "r1", "status": "failed",
      "error": { "code": "platform_sms_daily_limit", "retry_after": "2026-11-28T00:00:00Z" } }
  ] }
```
- `channels` (optional) narrows the workflow's configured actions; it can never add channels the workflow lacks.
- `schedule_at` must be ≤ now + 7 days.
- Per-notification rejections (`channel_not_allowed`, `recipient_missing`, `template_missing`, `credential_unavailable`, `platform_sms_daily_limit`) are reported **per notification** in a `202`. A valid request is always `202`; if nothing was accepted, the run's status is `failed` (ADR-014 §3).
- `Idempotency-Key` is optional and kept 24 h. The workflow must be `active` (`409 workflow_not_active` otherwise). A past `schedule_at` means now.

### Error codes
| HTTP | code | Meaning |
|---|---|---|
| 400 | `validation_failed` | payload/recipient/schema invalid |
| 400 | `schedule_horizon_exceeded` | `schedule_at` > now + 7 days |
| 400 | `template_invalid` | template syntax, render budget or channel limit (console; `details` gives field, line, column) |
| 401 | `unauthenticated` | bad/missing API key |
| 403 | `channel_not_allowed` | policy disallows channel |
| 403 | `workflow_not_exposed` | a `terraform` key and a workflow not exposed to Terraform (ADR-018) |
| 404 | `workflow_not_found` | |
| 409 | `idempotency_conflict` | same key, different request hash |
| 429 | `rate_limited` / `quota_exceeded` | with `Retry-After` |
| per-notification | `credential_unavailable` | no BYO and platform not allowed |
| per-notification (429 if all) | `platform_sms_daily_limit` | tenant's daily platform SMS limit reached |
| per-notification | `platform_email_suspended` | platform email suspended by sender reputation (ADR-015 §6); BYO email unaffected |
| 503 | `unavailable` | e.g. DB failover; retry with same idempotency key |

## API keys
- **Format:** `nfx_<env>_<prefix>_<secret><checksum>`. `env` is `dev`, `staging` or `prod` and must match the key's environment. `prefix` is 12 characters `[a-z0-9]`: the unique, public lookup handle. `secret` is 43 base62 characters (256 random bits). `checksum` is 6 base62 characters of CRC32 over everything before it, so malformed keys are rejected without a DB lookup, and secret scanners get a self-validating pattern.
- **Stored** as `HMAC-SHA256(API_KEY_PEPPER, "nfx-api-key-v1\0" | prefix | ":" | secret)`, compared in constant time. The plaintext key is shown once. Rotating the pepper invalidates every key.
- **Auth:** `Authorization: Bearer <key>`. Every credential failure (malformed, unknown, wrong secret, revoked, expired, environment mismatch, inactive tenant) returns the same `401 unauthenticated` with `WWW-Authenticate: Bearer realm="notifex"`. If authentication can't be decided (e.g. the database is down), the response is `503 unavailable` with `Retry-After`, never 401.
- `last_used_at` is updated at most once per minute per key.
- **Lifecycle (console):** developers manage keys for non-prod environments only; admins and owners manage all keys. The permission is checked per key on create, revoke and rotate. **Rotation** issues a replacement with the same environment, name, scopes and expiry, and schedules the old key's revocation after a grace period (0–7 days, default 24 h). Both keys work during the grace period. **Revocation** takes effect immediately, including during a grace period (the earliest revocation time wins). Keys can expire (≤ 2 years). Deleting an environment is refused while it has active keys; revoked and expired key records are removed with it, and their history stays in the audit log.

`GET /v1/whoami` returns the caller's identity: `{tenant_id, application_id, environment_id, environment, api_key_id, api_key_prefix, scopes}`. Useful for SDK connectivity checks.

## Other REST endpoints (v1)
- `GET /v1/runs/{id}`, `GET /v1/notifications/{id}` (timeline; payload fields shown only if not purged and caller has rights), `GET /v1/runs?workflow=&status=&from=&to=`
- `POST /v1/notifications/{id}/replay` (409 `payload_expired` if purged), `POST /v1/runs/{id}/cancel`
- Control plane under `/v1/admin/...`: tenants, members, applications, environments, api-keys, workflows, actions, templates, brand, policies, **channel-credentials** (create, rotate, enable/disable, delete, resolve; secrets write-only; vendor verification arrives in Phase 3/4, ADR-013 §6), audit-events, metrics, **usage** (daily usage, daily SMS remaining).
- `POST /v1/admin/tenants/{tid}/applications/{aid}/templates/preview` — render an unsaved template with a sample payload and the application's effective brand (SMS shows encoding and segment count). Console session, developer and up. Nothing stored or logged.
- Vendor callbacks: `POST /callbacks/{provider}` (signature verified, idempotent).
- OpenAPI 3.1 spec is the source of truth: `api/openapi.yaml`. Each operation is marked `x-notifex-status: implemented | draft`. Implemented operations are contract-tested against real responses, and a drift test fails if the router and spec disagree (`internal/transport/http/contract_test.go`). `make api-lint` runs vacuum. Generate docs and SDK scaffolding from it.
- **Public ids** are `<kind>_<22 base62>` (`ten_`, `app_`, `env_`, `key_`, `run_`, `ntf_`, `usr_`, `mem_`, `inv_`, `ses_`, `evt_`, `wfl_`, `act_`, `crd_`) over the internal UUIDv7, using an ASCII-ordered alphabet so ids sort by creation time (`internal/ids`). Clients must treat them as opaque.

## gRPC (`api/proto/notifex/v1/`)
```proto
service NotifexService {
  rpc Trigger(TriggerRequest) returns (TriggerResponse);
  rpc TriggerBatch(TriggerBatchRequest) returns (TriggerBatchResponse);   // ≤ 100 triggers
  rpc GetRun(GetRunRequest) returns (GetRunResponse);
  rpc GetNotification(GetNotificationRequest) returns (GetNotificationResponse);
  // StreamNotificationEvents returns in Phase 5 with the timeline (ADR-015 §8).
}
```
- Auth via `authorization` metadata (API key). Idempotency key in request field. Error codes map to `google.rpc.ErrorInfo.reason` (domain `notifex`) with the same strings as REST; the status-code mapping is in ADR-015 §8. Deadlines are required. Rate-limited and unavailable responses carry `google.rpc.RetryInfo`.
- `payload` and `context` are `google.protobuf.Struct`, whose numbers are doubles: integers beyond 2^53 lose precision. Send large ids as strings (REST keeps every digit).
- `TriggerBatch` items share the per-key trigger rate limit; each item that is limited gets `rate_limited` in its own result.
- Draft contract: `api/proto/notifex/v1/notifex.proto`. Every RPC has its own `<Rpc>Request`/`<Rpc>Response` (buf STANDARD lint), so fields can be added later without breaking changes.
- Use `buf` for lint/breaking-change checks. Same service layer as REST; transports stay thin.

## Runs, cancel, replay and observability (ADR-016; Phase 5)
- Data plane: `GET /v1/runs` (run summaries with per-status counts, newest first), `POST /v1/runs/{id}/cancel` (pending notifications → `canceled`; idempotent), `POST /v1/notifications/{id}/replay` (a new notification with `replay_of`, from `failed`, `expired` or `sent_unconfirmed`; `409 payload_expired` after purge, `409 conflict` while a replay of it is pending, from a non-replayable status, or in a canceled run; replays are possible for 9 days after the run, and a replay's own retention keeps the run payload until it is purged). Cancel and replay need the `trigger` scope and share the per-key trigger rate limit.
- Console (`/v1/admin/tenants/{t}/applications/{a}/…`): runs, run detail, notification timeline, metrics (hourly 35 days, daily 400 days; counts and estimated latency percentiles), failures (top codes, then failing notifications), alert rules; tenant usage (`/v1/admin/tenants/{t}/usage`, admin/owner).
- gRPC `StreamNotificationEvents` streams a run's or notification's events (polling, 15-minute streams, resume with `after_event_id`, 20 streams per key).
- Retention jobs: payload purge (hourly; recipient, rendered content and vendor response cleared after the tenant's 1-7 days from `terminal_at`; the run payload when its last notification is purged) and partition drop (daily, 100 days). Both ship as dry runs.
- Tenant alerts (as built, ADR-016 slice 8 amendment): a rule's workflow runs in the application's `prod` environment (else `staging`, else `dev`) with `source = alert`, payload `{"alert": {rule_id, name, metric, status, value, threshold, window_minutes, at}}` and one address-less recipient, so use webhook or channel-style Slack/Teams actions for alerts until rules carry recipients. Windows are widened to whole hours. Off unless `ALERTS_ENABLED`.


## Console additions (ADR-017; Phase 6)
- Console cancel and replay: `POST /v1/admin/tenants/{t}/applications/{a}/runs/{id}/cancel` and `…/notifications/{id}/replay`, session with `notifications.operate` (developer, admin, owner). Same rules, responses and errors as the data-plane routes, which need an API key with the `trigger` scope.
- Tenant usage adds `platform_sms: {limit, used_today, remaining}` for today (UTC).
- The console (Next.js) never lets the browser call the API: server components read, server actions write (ADR-017).
## Vendor callbacks (ADR-015 §2, §3; Phase 4)
`POST /v1/callbacks/{provider}/{credential_id}` (provider `sendgrid`, `twilio`, `ses`, `whatsapp`) and `GET /v1/callbacks/whatsapp/{credential_id}` (Meta verification). Authenticated only by the provider's signature; the tenant is the credential's tenant. Valid requests get `204`; invalid signatures `401` with no detail. Platform SES events never use this path (SNS → SQS internally).

## Webhook channel delivery (tenant-facing contract, ADR-014 slice 6)
The webhook channel `POST`s the rendered JSON body to the `url` of the resolved `webhook/signing` credential (per environment, application or tenant). Headers, in the Standard Webhooks style:

| Header | Value |
|---|---|
| `webhook-id` | the notification id (stable across retries; also sent as `Idempotency-Key`) |
| `webhook-timestamp` | Unix seconds when this attempt was signed |
| `webhook-signature` | `v1,<base64(HMAC-SHA256(key, webhook-id + "." + webhook-timestamp + "." + body))>` |
| `Content-Type` | `application/json` |
| `User-Agent` | `Notifex-Webhook/1` |

`key` is the 32 bytes after the secret's `whsec_` prefix, base64url-decoded (no padding). Receivers should verify the signature over the raw body, reject timestamps older than 5 minutes, and dedupe on `webhook-id`. A `2xx` within 15 s is delivery. `408`, `425`, `429` and `5xx` (and timeouts) are retried with backoff, honoring `Retry-After`; other statuses fail the notification. Redirects are never followed. The endpoint must resolve to a public address at connect time.

## Queue envelope (internal contract, ADR-004)
```json
{"v":1,"tenant_id":"…","run_id":"…","notification_id":"…","channel":"sms",
 "attempt":1,"enqueued_at":"…","traceparent":"…"}
```
SQS: `MessageGroupId = tenant_id`. Never add payload or recipient fields. Bump `v` for incompatible changes; consumers must support current and previous version during rollout.

## SDK contract
Go, Node/TypeScript, Python. Thin wrappers over the generated clients:
```go
client := notifex.New(notifex.WithAPIKey(key))
run, err := client.Trigger(ctx, notifex.TriggerInput{
    Workflow:   "order_shipped",
    Recipients: []notifex.Recipient{{Email: "a@example.com"}},
    Payload:    map[string]any{"order_id": "A123"},
    IdempotencyKey: id,
})
```
Requirements (as decided in ADR-018): automatic idempotency key generation if absent (UUIDv7, reused across retries), at most 3 attempts with full-jitter backoff on `429/503/5xx` and network errors, `Retry-After` honoured up to 30 s, typed errors (per-notification rejections are part of the `202` result, not errors), context/timeout support, `Notifex-Client` header for source attribution, plain `http://` refused except localhost, the key never logged. REST only for now; a gRPC transport (Go) comes later. There is no sandbox mode: the server has none, and a trigger `dry_run` is a future contract change.

## Template language
- Handlebars subset, defined in ADR-012 (`{{payload.order_id}}`, `{{#if}}`, `{{#each}}`, `{{#with}}`, `{{brand.colors.primary}}`, `{{recipient.locale}}`). No helpers, partials or triple-stash.
- Rendering is sandboxed: no function calls, no I/O, execution time and output size limits.
- HTML email is sanitized; plain-text part auto-generated.
- Per-channel limits validated (SMS ≤ 3 segments, push payload size, Slack block schema, WhatsApp approved-template variables).

## Terraform provider
Trigger and observe only (ADR-018; all configuration lives in the portal): the data source `notifex_workflow` (exists, exposed, payload schema, channels; plans fail early) and the action `notifex_trigger_workflow` (Terraform ≥ 1.14). It authenticates with a `terraform` API key, which reaches only workflows exposed to Terraform. Configuration resources (applications, workflows, templates, brand, policy, keys) were listed here before and are not planned; credentials are never managed outside the portal.
