# ADR-015 — Delivery receipts, push / WhatsApp / Microsoft 365 channels, gRPC

- **Status:** Accepted (2026-11-28): Phase 4 plan and contract approved; built in slices 2-8 (amendments below record what was built)
- **Decider:** Shobhit
- **Builds on:** ADR-004 (dispatch), ADR-005 (credentials), ADR-006 (retention), ADR-007 (billing), ADR-012 (templates), ADR-013 (credential model), ADR-014 (trigger and dispatch as built)

## Context
Phase 3 stops email and SMS at `sent`: there are no delivery receipts, so BYO email and SMS are never billed (ADR-014 §6) and `sent_unconfirmed` is never set. Push, WhatsApp and Outlook have no adapters, and the gRPC contract is a draft nothing serves. Receipts are billing-critical and arrive over the internet, so they're the riskiest new surface in this phase.

## Decisions

### 1. Receipt model
Every vendor signal is normalized to one **receipt event** and applied by one function, `receipt.Apply(ctx, tenant, notification_id, event)`, inside one transaction, the same way the dispatcher records outcomes (ADR-014 slice 5).

| Normalized event | Sources | Effect |
|---|---|---|
| `delivered` | SES `Delivery`, SendGrid `delivered`, Twilio `delivered`, WhatsApp `delivered` | `sending`, `sent` or `sent_unconfirmed` → **`delivered`** (terminal). Writes the usage record when the billing basis is `delivered` (same transaction, unique per notification). |
| `bounced` | SES `Bounce` (Permanent), SendGrid `bounce`/`dropped`, Twilio `undelivered`/`failed`, WhatsApp `failed` | `sending`, `sent` or `sent_unconfirmed` → **`failed`** with the vendor's normalized code (`bounced`, `recipient_rejected`, `carrier_rejected`, …). Never moves a `delivered` notification. A usage record already written on a `sent` basis (platform SMS) stays: we paid the vendor. |
| `complained` | SES `Complaint`, SendGrid `spamreport` | Event only (the status stays). Counts towards sender reputation (§6). |
| `soft_bounced`, `deferred`, `sent`, `opened`, `read` | SES transient bounce, SendGrid `deferred`/`open`, Twilio `sent`, WhatsApp `sent`/`read` | Event only. |

- **Precedence makes it monotonic:** late, duplicate or out-of-order events never move a notification backwards (`delivered` beats everything; a `sent` after `delivered` is ignored). Table-driven tests cover every (status, event) pair.
- **Late receipts:** `sent_unconfirmed → delivered` is allowed and billed. The receipt is evidence of delivery, and `sent_unconfirmed` is "we don't know", not "it failed".
- **Receipt before the dispatcher commits `sent`** (a vendor can call back within milliseconds): an event for a notification still in `sending` is **parked** in `vendor_events`. A scheduler job re-applies parked events every minute for up to 1 hour, then marks them dropped and counts them. The dispatcher's own transaction is unchanged.
- **Tenant check:** the tenant comes from the ingestion path, never from the event body (§2). An event naming a notification that the tenant doesn't own is dropped and counted (`notifex_receipts_dropped_total{reason="foreign_notification"}`). Lookups are by notification id only, because every vendor echoes our id back (SES tags, SendGrid `custom_args`, the Twilio callback URL, WhatsApp `biz_opaque_callback_data`), so the partitioned table needs no vendor-message-id index.
- **Dedupe:** `vendor_events` is unique on `(tenant_id, provider, vendor_event_id)`; a repeat is acknowledged and ignored. Only normalized fields are stored (type, code, vendor timestamp, state). **No raw callback bodies are kept**: they can hold addresses and content.

### 2. Ingestion paths
- **Platform SES:** configuration set `notifex-<env>-events` → SNS topic → SQS queue `notifex-<env>-receipts-ses` (+ DLQ). A receipts consumer in the dispatcher service reads it. There is no public endpoint and IAM is the trust boundary; the tenant comes from the `tenant_id` email tag that the dispatcher set.
- **BYO vendors:** `POST /v1/callbacks/{provider}/{credential_id}` (provider ∈ `sendgrid`, `twilio`, `ses`, `whatsapp`), plus `GET /v1/callbacks/whatsapp/{credential_id}` for Meta's verification handshake. The credential id is a public id; **the signature is the authentication** and the tenant is the credential's tenant. Order of work: body cap (1 MiB) → per-credential rate limit → load credential → verify signature → parse → dedupe → apply. Every failure before "apply" is a fixed `401`/`404`/`413`/`429` with no detail. Valid signatures always get a quick `2xx`, even for unknown notifications, so vendors don't retry-storm.
- Off unless `CALLBACKS_ENABLED=true`. Callback URLs are built from `PUBLIC_API_URL`, never from the request's Host header (Twilio signs the URL).

### 3. Signature verification
| Provider | Scheme | Stored where | Replay protection |
|---|---|---|---|
| SendGrid | ECDSA P-256 over `timestamp + body` (`X-Twilio-Email-Event-Webhook-Signature`, `…-Timestamp`) | `event_webhook_public_key` in the `sendgrid` credential config (public key, not secret) | timestamp within 5 min + event `sg_event_id` dedupe |
| Twilio | HMAC-SHA1 over the full callback URL + sorted form params (`X-Twilio-Signature`), keyed by the auth token | existing `twilio` secret | `MessageSid` + status dedupe |
| BYO SES | SNS message signature v2 (SHA256withRSA); signing cert fetched only from `https://sns.<region>.amazonaws.com/…` through `netguard`, cached; `TopicArn` must equal the credential's `events_topic_arn` | `events_topic_arn` in the `ses` credential config | SNS `Timestamp` within 5 min (except replays SNS itself retries) + `MessageId` dedupe. `SubscriptionConfirmation` is confirmed only for the configured topic, with the URL host pinned the same way |
| WhatsApp | HMAC-SHA256 of the raw body (`X-Hub-Signature-256`), keyed by the Meta app secret; GET handshake compares `hub.verify_token` | `app_secret` and generated `verify_token` in the `cloud_api` secret | status id + status dedupe |

All comparisons are constant-time. Each verifier is mutation-checked (wrong key, altered body, altered URL, stale timestamp, wrong topic all fail).

### 4. `sent_unconfirmed` sweeper
A scheduler job (hourly) moves `sent → sent_unconfirmed` for notifications whose **billing basis is `delivered`** and that have had no receipt for **72 h** (ADR-007). Notifications billed on `sent` (platform SMS, push) are exempt, because they will never get a receipt. The query is partition-pruned (a notification is sent within 48 h of creation, so candidates were created between 120 h and 72 h ago) and uses a partial index on `status = 'sent'`. It ships with `SWEEPER_ENFORCE=false`: it counts and logs what it would change until enabled.

### 5. Platform SMS receipts
SNS writes SMS delivery status only to CloudWatch Logs. Platform SMS already bills on `sent`, so in Phase 4 it **stays `sent`** (exempt from the sweeper). Log ingestion comes in Phase 8.

### 6. Sender reputation (platform email)
`sender_reputation` keeps hourly per-tenant counters for platform email: sends, bounces (permanent only), complaints. An hourly job sums the last 24 buckets for rolling 24 h rates and **suspends a tenant's platform email** when there are at least 100 sends and bounces exceed **5 %** or complaints exceed **0.1 %** (half of the AWS account-review thresholds). A suspended tenant's platform email is refused at accept with the per-notification code `platform_email_suspended`; BYO email is unaffected. Operators lift a suspension through the operator API (audited). It ships with `SUSPENSION_ENFORCE=false`.

### 7. Channels
- **Push** (BYO only, ADR-005):
  - Providers: `fcm` (config `project_id`; secret `service_account_json`, whose `token_uri` must be `https://oauth2.googleapis.com/token`) and `apns` (config `team_id`, `key_id`, `bundle_id`, `environment` `production|sandbox`; secret `private_key`, a PKCS#8 P-256 PEM).
  - **One notification per recipient covers all of its tokens** (1–10; the contract's earlier limit of 20 is lowered to 10). It is `sent` if at least one token is accepted; per-token results go in the event detail, and invalid tokens are reported (`token_invalid`) so tenants can clean up. If every token fails retryably, the whole notification retries; otherwise failed tokens are not retried, to avoid duplicate pushes.
  - Status and billing: `sent`, billing basis `sent`, exempt from the sweeper (ADR-007 already bills push on acceptance; no device receipt exists).
- **WhatsApp** (BYO only): provider `cloud_api` (Meta Cloud API; config `phone_number_id`, `waba_id`; secret `access_token`, `app_secret`, generated `verify_token`). **Template messages only**: the template names an approved template, a language and rendered parameters (ADR-012 rows). Billing basis `delivered`. BSPs and free-form session messages are out of scope.
- **Microsoft 365, channel `outlook`:**
  - Provider `graph_app`: Outlook mail via Graph `sendMail` with a BYO Entra app using client credentials. Config `entra_tenant_id`, `client_id`, `sender` (a mailbox); secret `client_secret`. Graph's `202` is success and therefore `delivered` (ADR-007: API success).
  - Provider `teams_workflow`: a Teams post through a BYO Power Automate Workflows webhook URL, a secret pinned to Microsoft's Workflows hosts like the Slack URL rule. `2xx` is delivered.
  - Templates are subject + html/text (Teams shows the subject as the card title).
  - **Platform Outlook and platform Slack (OAuth admin-consent install flows) move to Phase 6**, where the console exists to host the redirect UX. This changes ADR-013's "Phase 4".
- Every new adapter's HTTP client is built from `netguard` (a test asserts it), including the OAuth token endpoints (Google, Entra), which are pinned hosts.

### 8. gRPC
- `NotifexService` serves `Trigger`, `TriggerBatch` (at most 100 triggers, each succeeding or failing alone, per-item idempotency key), `GetRun` and `GetNotification`.
- **`StreamNotificationEvents` is removed from v1 for now** and returns with the Phase 5 timeline (adding an RPC isn't breaking). Connect/gRPC-Web stays P1.
- `Trigger` matches REST exactly: always OK for a valid request, with per-notification outcomes; a run with nothing accepted is `RUN_STATUS_FAILED` (ADR-014 §3). The draft comment saying the call fails is corrected.
- Interceptors: API-key auth from `authorization` metadata (same authenticator and scopes as REST); the same per-key trigger rate limit; tracing; panic recovery; **required deadlines** (no deadline → `InvalidArgument`); max message 1 MiB; reflection only outside deployed environments.
- **Error mapping:** `google.rpc.ErrorInfo.reason` carries the REST code, with domain `notifex`.

  | REST code | gRPC status |
  |---|---|
  | `validation_failed` | `InvalidArgument` |
  | `unauthenticated` | `Unauthenticated` |
  | `forbidden` | `PermissionDenied` |
  | `not_found`, `workflow_not_found` | `NotFound` |
  | `idempotency_conflict` | `AlreadyExists` |
  | `workflow_not_active` | `FailedPrecondition` |
  | `rate_limited` | `ResourceExhausted` + `RetryInfo` |
  | `unavailable` | `Unavailable` |
  | `internal` | `Internal` |

- **Codegen:** `buf generate` with locally installed, version-pinned `protoc-gen-go` and `protoc-gen-go-grpc` (no remote BSR plugins); generated code committed under `api/gen/`; CI fails if regeneration changes it. `buf breaking` against `main` is enforced from this release.
- Every run records `source = grpc`. A parity test sends the same trigger via REST and gRPC and compares runs, notifications, audit events and errors.

### 9. Configuration
`CALLBACKS_ENABLED` (default false), `PUBLIC_API_URL` (required when callbacks are enabled), `RECEIPTS_QUEUE` (platform SES events queue name; empty disables the consumer), `SWEEPER_ENFORCE` and `SUSPENSION_ENFORCE` (default false).

## Consequences
- BYO email and SMS, WhatsApp, Outlook and Teams become billable on real signals; BYO email and SMS are no longer free.
- A public, unauthenticated-by-session surface (`/v1/callbacks`) joins the threat model (B5) with per-provider signatures as its only authentication; each verifier is security-critical code and is mutation-checked.
- Two new tables (`vendor_events`, `sender_reputation`), one tenant column for the suspension, and a partial index on the partitioned `notifications` table (hand-written, like ADR-014 §1).
- New dependencies: `google.golang.org/protobuf` (the gRPC runtime is already present) and `golang.org/x/oauth2/google` (FCM service-account tokens). APNs JWTs use the standard library's ECDSA; WhatsApp, Graph and Teams are plain HTTP.

## Alternatives considered
- **Public HTTPS callbacks for platform SES too** (SNS → HTTPS): one path, but it puts a billing-critical signal on the internet when SQS gives it to us privately. Rejected.
- **Dispatcher-side "wait for receipt" or polling vendor status APIs:** costs API quota, adds latency and doesn't scale. Rejected.
- **One notification per push token:** exact per-token status, but multiplies billing units and timeline rows for one logical message. Rejected (§7).
- **Keeping raw callback bodies for debugging:** useful, but PII-heavy and long-lived. Rejected; normalized fields only.
- **Storing receipts and applying them asynchronously through a queue for BYO callbacks too:** smoother bursts, but another moving part before we've measured a need. Rejected for now; `vendor_events` makes it a later change.

## Amendment (2026-11-28, Phase 4 slice 2): receipt core as built
- **Insert and apply are one transaction.** A new receipt row is inserted inside the same transaction that applies it, so the replay job never sees it as `parked` while it is being applied; replays lock each parked row with `FOR UPDATE SKIP LOCKED` (`vendor_events.LockParked`) before applying. The first version inserted first and applied in a second transaction: a concurrent replay could apply the same receipt twice (a complaint was counted twice in testing). `TestIngestRacesReplay` pins this, and it fails within its deadline (a lock-up) if the insert moves back out of the transaction.
- **Migrations:** `20261128094430_receipts` (generated: `vendor_events`, `sender_reputation`, `tenants.platform_email_suspended_at`) and `20261128094500_notifications_sent_index` (hand-written partial index `(updated_at) WHERE status = 'sent' AND billing_basis = 'delivered'`). An index on a partitioned parent can't be built `CONCURRENTLY`, so that one statement carries a `squawk-ignore require-concurrent-index-creation` with the reason; once the table holds production data, such indexes are built per partition concurrently and attached.
- **Sender reputation** uses hourly buckets (§6 above was corrected from "daily"), so the 24 h window is exact. Platform-email sends are counted in the dispatcher's outcome transaction; bounces and complaints in the receipt transaction.
- **SES event mapping** (`receipt.ParseSES`, raw or SNS-wrapped): `Delivery` → delivered; `Bounce` Permanent → bounced (`bounced`, or `suppressed_address` for suppression-list bounces); Transient/Undetermined → soft_bounced; `Complaint` → complained; `Reject` / `Rendering Failure` → bounced (`rejected`); `DeliveryDelay` → deferred; `Send` → sent; `Open` → opened; clicks and subscriptions are ignored. Dedupe keys are `messageId:eventType[:feedbackId|timestamp]`. Events without our `tenant_id` and `notification_id` tags are acknowledged and counted (`not_ours`); malformed bodies are left for the queue's DLQ.
- **Receipts consumer** runs in the dispatcher service when `RECEIPTS_QUEUE` is set, independent of `DISPATCH_ENABLED`, through a generic `sqsqueue.RawConsumer` (the SQS seam stays in `sqsqueue`). The scheduler runs replay (every minute), the sweeper and the reputation check (hourly, dry run unless `SWEEPER_ENFORCE` / `SUSPENSION_ENFORCE`), and deletes receipts after 90 days and reputation buckets after 7 days.
- **Operators** lift a suspension with `PATCH /v1/operator/tenants/{id}` `{"platform_email_suspended": false, "reason": …}` (audited); `true` is refused.
- **Tested** (real Postgres, ElasticMQ): every (status, receipt) pair; billing once under concurrent receipts; late receipts after `sent_unconfirmed`; park then replay, and drop after an hour; foreign-tenant receipts dropped; platform SMS never double-billed; the SES consumer applying one delivery from duplicated messages, ignoring a tag that names another tenant's notification, and sending malformed bodies to the DLQ; the sweeper's exemptions and dry run; suspension thresholds at and around the limits, audited, idempotent; accept refusing suspended platform email; isolation rows for every new store method. Mutation checks (bounce overriding delivered, applying instead of parking, sweeper ignoring billing basis, threshold off by one, no dedupe, billing without delivery, suspended email still accepted) each fail a test.

## Amendment (2026-11-28, Phase 4 slice 3): signed callbacks as built
- **`internal/callback`** serves `POST /v1/callbacks/{provider}/{credential_id}` for `sendgrid`, `twilio` and `ses` (WhatsApp in slice 5). Order of work: per-credential rate limit (6,000/min) → body (1 MiB cap) → `CredentialStore.Lookup` (the only cross-tenant credential read; the tenant is resolved first, then the scoped read) → provider, channel, BYO mode and enabled status must match → signature → parse → `receipt.Service.Ingest` under the credential's tenant. `401`/`404` carry no detail; a database or SNS-certificate failure is `503` with `Retry-After: 30`, so vendors retry. Signed but malformed bodies are acknowledged (`204`) and counted, since retrying can't fix them.
- **Credential fields:** `sendgrid.event_webhook_public_key` (validated as a base64 DER ECDSA P-256 key) and `ses.events_topic_arn` (`arn:aws:sns:…`). Without them that credential's receipts are `404`.
- **Twilio:** with `CALLBACKS_ENABLED`, the adapter sets `StatusCallback` to `PUBLIC_API_URL/v1/callbacks/twilio/<credential>?n=<notification>`; the notification id is in the URL, which Twilio signs, so it can't be swapped. `SignTwilio` matches Twilio's documented example vector.
- **SNS (BYO SES):** only signature version 2 is accepted (tenants set `SignatureVersion=2` on the topic); the signing cert and the `SubscribeURL` must be `https://sns.<region>.amazonaws.com/…` (no port, no userinfo; the cert path ends `.pem`) and are fetched through `netguard`; certificates are cached until expiry. `SubscriptionConfirmation` is only confirmed for the credential's topic. The SES event's `tenant_id` tag must equal the credential's tenant: a mismatch is never applied, even when the notification belongs to the credential's tenant.
- **Event mapping:** SendGrid `delivered` → delivered, `bounce` → bounced (`blocked` → soft_bounced), `dropped` → bounced (`dropped`), `deferred`, `spamreport` → complained, `open`, `processed` → sent; Twilio `delivered`, `undelivered` → bounced (`undelivered`), `failed` → bounced (`carrier_rejected`), `sent`.
- **Config:** `CALLBACKS_ENABLED` (default false) and `PUBLIC_API_URL` (a bare base URL; https outside local) are validated together.
- **Tested** with keys generated per test (no key-shaped literals): valid batches applied once across vendor retries; tampered bodies, stale and future timestamps, other keys, missing signatures, provider/credential mismatches, unknown and disabled credentials, and missing configuration refused; Twilio URL spoofing, a swapped notification id and tampered params refused; SNS wrong topic, signature version 1, off-SNS / http / lookalike cert hosts, stale messages, another signer, an off-SNS `SubscribeURL` (the metadata address) and tampered messages refused; cross-tenant receipts never applied. The HTTP route maps verdicts to fixed statuses, enforces the body cap and rate limit, and doesn't exist unless enabled. Mutation checks on every verifier step (replay window, each signature, topic, cert and subscribe URL pinning, tag tenant, credential match) each fail a test (compile-safe mutations; one gap found and closed: the tag-tenant check needed its own case).

## Amendment (2026-11-28, Phase 4 slice 4): push as built
- **No new dependency.** The plan allowed `golang.org/x/oauth2/google` for FCM tokens; the JWT bearer grant (RS256 assertion → access token) is ~40 lines, so it is hand-rolled instead. That keeps the token request on the `netguard` client and the host pinned to `https://oauth2.googleapis.com/token` (the service account's `token_uri` must equal it). Access tokens are cached per key (by hash, so a rotation gets a new one) until 5 minutes before expiry.
- **APNs:** ES256 provider tokens (JOSE `r||s` signatures) cached for 50 minutes per team/key; `ExpiredProviderToken` drops the cache and retries. Requests use HTTP/2 (the `netguard` transport forces it with TLS; tested) to `api.push.apple.com` or `api.sandbox.push.apple.com` by the credential's `environment`; `apns-id` is the notification id. Device tokens must be 32-200 hex characters.
- **Per-token results** (`channel.Result.Detail`): `tokens`, `accepted`, and `failed` with masked tokens (`***` + last 4) and codes go into the timeline event. Classification: FCM `UNREGISTERED` / `NOT_FOUND` / `SENDER_ID_MISMATCH` and APNs `BadDeviceToken` / `Unregistered` / `DeviceTokenNotForTopic` → `token_invalid`; auth problems → `auth_failed`; `QUOTA_EXCEEDED`, `429` and `5xx` → retryable.
- **Push template** (`render.Push`): `title` and/or `text`, plus `data` whose string leaves are templates; non-string data values are JSON-encoded (FCM data is a string map). Keys `aps`, `from`, `notification`, `message_type`, `collapse_key`, `google.*`, `gcm.*` are reserved. The whole payload is at most 4 KiB.
- **Accept:** `push_tokens` 1-10 per recipient (no commas, at most 4,096 characters each); a recipient without tokens gets `recipient_missing`; push notifications bill on `sent`; the masked recipient is `***` + the first token's last 4 + `(+n)`.
- **Tested** against fakes only: a Google token endpoint that checks the RS256 assertion (issuer, scope, audience) with the service account's public key; an HTTP/2 TLS APNs server checking headers, payload and the ES256 token with the tenant's public key; mixed per-token outcomes, all-invalid, all-unavailable, quota, revoked keys, path-traversal tokens, expired provider tokens; credential validation (token host, key types, ids); end to end through accept and the dispatcher with billing on `sent`. Mutation checks (any-accepted → all-accepted, token host pin, APNs token format, expired-token cache drop, push billed on delivered, reserved data keys, the 10-token limit) each fail a test.

## Amendment (2026-11-28, Phase 4 slice 5): WhatsApp as built
- **Adapter:** Meta Graph API pinned to `v23.0` (`vendor.GraphVersion`; Meta retires versions about two years after release, so bumping it is a deliberate change with the tests re-run). Template messages only: `name`, `language.code` and one `body` component with text parameters; the number is sent without `+`; `biz_opaque_callback_data` carries the notification id, which webhooks echo. Meta error codes are mapped: `132000`/`132005`/`132012` → `template_mismatch`, `132001` → `template_not_found`, `131026` → `recipient_unreachable`, `131030` → `recipient_not_allowed`, `190`/`10`/`200` → `auth_failed`, `130429`/`131048`/`131056`/`80007`/`4` and `131000`/`131016` → retryable (at least 30 s).
- **Template** (`render.WhatsApp`): `template_name` (`^[a-z0-9_]{1,512}$`), `language` (`en`, `en_US`), up to 20 parameters; each is rendered as plain text, then newlines, tabs and control characters become spaces and runs of more than four spaces are cut to four (Meta's rules); empty or over-1,024-byte parameters fail the render. Whether the count matches the approved template is Meta's to check (`template_mismatch`).
- **Credential:** `whatsapp/cloud_api` with config `phone_number_id`, `waba_id` and secret `access_token`, `app_secret` (32 hex), plus a **generated** `verify_token` (`nfxv_…`): a new `Provider.GenerateField` generates one secret field next to the caller's, shown once in `generated_secret`, refused if the caller sends it, and regenerated on rotation (the tenant updates it in Meta's console).
- **Receipts:** `GET /v1/callbacks/whatsapp/{credential_id}` answers the handshake (constant-time token compare; echoes only a plain-token challenge, `text/plain`, `nosniff`); `POST` verifies `X-Hub-Signature-256` with the app secret, applies only statuses whose `phone_number_id` is the credential's, and maps `delivered` → delivered (billed: BYO WhatsApp bills on delivery), `failed` → bounced (`recipient_unreachable` for 131026, else `whatsapp_<code>`), `read` and `sent` → timeline events. Meta signs no timestamp, so replays are stopped by dedupe on `wamid:status`.
- **Tested:** request shape and error mapping against a fake Graph API; the handshake (right/wrong token, wrong mode, HTML challenge, unknown credential); signed batches applied once across retries; failed statuses with codes; another phone number ignored; foreign notifications dropped; another app secret, tampered bodies and missing signatures refused; rotation invalidating the old verify token; callers unable to choose it; end to end through accept and the dispatcher (sent, unbilled until the receipt). Mutation checks (webhook signature, verify token, challenge filter, phone-number match, generated token, parameter cleaning, notification id in the send) each fail a test.

## Amendment (2026-11-28, Phase 4 slice 6): Microsoft 365 as built
- **Channel `outlook`** uses the email template (subject, html, text, brand layout, same sanitizer). At accept the recipient's email is optional (a Teams post needs none); the Graph adapter refuses a missing address (`recipient_missing`). All seven channels can now have actions.
- **`outlook/graph_app`:** client-credentials token from `https://login.microsoftonline.com/{entra_tenant_id}/oauth2/v2.0/token` (scope `https://graph.microsoft.com/.default`), cached per tenant/client/secret hash until 5 minutes before expiry and dropped on a `401`; `POST https://graph.microsoft.com/v1.0/users/{sender}/sendMail` with `saveToSentItems: false`, an `x-notifex-notification-id` internet message header, HTML body when present (else text) and reply-to. `202` is delivery and bills (ADR-007). Error mapping: `ErrorInvalidRecipients` → `invalid_recipient`; `ErrorInvalidUser` / `MailboxNotEnabledForRESTAPI` → `sender_not_found`; `ErrorAccessDenied` → `auth_failed`; `429`/`5xx` retryable. Public cloud only; sovereign clouds aren't supported. Tenants should scope the app's `Mail.Send` to the sender mailbox with an application access policy.
- **`outlook/teams_workflow`:** posts an Adaptive Card (1.4; subject as a bold title, text as the body) to the Workflows webhook; `2xx` is delivery; `404`/`410` → `destination_gone`. The URL is re-checked at send.
- **Tested** against a fake Entra/Graph server (token form, caching, request path and body, error codes, a refused secret, missing recipient, header injection, a non-GUID tenant id) and a fake workflow endpoint (card shape, gone workflow, host rule); credential rules for both providers; end to end through accept and the dispatcher (delivered and billed on `202`). Mutation checks (Teams host rule on save and send, tenant-id validation, token caching, header injection, delivery on `202`) each fail a test.

## Amendment (2026-11-28, Phase 4 slice 7): gRPC as built
- **Codegen:** `make proto` runs `buf generate` (`api/proto/buf.gen.yaml`) with locally installed `protoc-gen-go` v1.36.12 (matching the protobuf runtime) and `protoc-gen-go-grpc` v1.6.2 (`require_unimplemented_servers`), pinned in the Makefile; output is committed under `api/gen/notifex/v1` and is byte-for-byte reproducible. CI fails if regenerating changes it. `make buf-breaking` exists; it joins CI once Phase 4 is on `main`, because this phase deliberately removes the never-served draft `StreamNotificationEvents` from the contract on `main`.
- **Server:** `grpctransport.NewDataServer` registers `NotifexService` behind panic recovery, a required deadline, and API-key auth (the same authenticator instance as REST, the per-key trigger limiter and the per-peer failed-auth limiter); health and reflection are exempt; reflection is registered only outside deployed environments. Runs record `source = grpc`.
- **Errors** carry `google.rpc.ErrorInfo{reason: <REST code>, domain: "notifex"}`, plus `RetryInfo` for `rate_limited` and `unavailable`, using the §8 mapping.
- **TriggerBatch:** 1-100 items; each is accepted or fails alone (its error code, message and retry time in the item); the batch fails as a whole only for bad shape, a missing scope or a cancelled context.
- **Payloads** arrive as `Struct`, so numbers are doubles (precision beyond 2^53 is lost; documented in docs/03).
- **Tested** over a real listener: REST/gRPC parity (same outcomes for the same trigger, cross-transport reads, idempotent replay, identical error codes for unknown workflow, validation and idempotency conflicts), missing deadlines, missing/wrong/bare keys, health without a key, scopes (read-only can't trigger, trigger-only can't read), batches with a failing item, the shared rate limit with `RetryInfo`, batch size limits. Mutation checks (deadline, auth exemption, scopes, rate limit, error mapping, batch limit, source) each fail a test.
- Triggers are data plane and write no audit events, so the parity test compares runs, notifications and errors (ADR-015 §8 said audit events too; there are none to compare).
