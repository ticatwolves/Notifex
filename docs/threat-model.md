# Threat Model v1 (STRIDE)

- **Status:** v1, 2026-11-27, written at the end of Phase 0 (Stage 0 exit criterion). Revised for Phase 1 (console, OAuth, RBAC, operator realm) and Phase 2 (templates and rendering, brand and policy, channel credentials), 2026-11-28, for Phase 3 (trigger intake, SQS dispatch, channel adapters), 2026-11-28, for Phase 4 (vendor callbacks and receipts, push, WhatsApp, Microsoft 365, gRPC), 2026-11-28, for Phase 6 (the Next.js console, ADR-017), 2026-11-29, for Phase 7 (SDKs and the Terraform provider, ADR-018), 2026-12-14, and for the Phase 8a plan (ADR-019), 2026-12-15.
- **Method:** STRIDE per trust boundary, following docs/06 §1. Update on every new surface: Phase 1 (console, OAuth), Phase 3 (trigger and dispatch), Phase 4 (gRPC, vendor callbacks), and the MCP, Terraform and inbound-webhook work (doc 12).
- **How to read the tables:** "Built" names the code or test that enforces a mitigation today. "Planned" names the phase that delivers it. A mitigation without one of those is a gap and appears under §6, Residual risks.

## 1. Scope

| Built (Phases 0–4) | Designed but not built (modelled from docs/02, 03, 12) |
|---|---|
| REST `/healthz`, `/readyz`, `/v1/whoami`; gRPC `NotifexService` (including timeline streaming, Phase 5) and health; ops port | |
| Vendor callbacks (`/v1/callbacks`, signed per provider) and platform SES events over SNS → SQS; receipt state machine, sweeper, reputation suspension (Phase 4) | Platform Slack and Outlook install flows (Phase 6) |
| Push (FCM, APNs), WhatsApp Cloud API, Outlook (Graph) and Teams (Workflows) adapters (Phase 4) | SNS SMS delivery-log ingestion (deferred past 8a; needs the real log format from staging, ADR-019 §1) |
| API key issue, authentication and lifecycle | Egress proxy behind `netguard` for webhooks (Phase 8a slice 6, ADR-019 §6); AWS infrastructure in Terraform (slices 5–6) |
| Trigger intake (`POST /v1/trigger`, run and notification reads), outbox relay, scheduler, SQS dispatch, dispatcher, channel adapters with the `netguard` SSRF guard (Phase 3) | Push, Outlook, WhatsApp adapters (Phase 4) |
| Console API: signup, login, sessions, OAuth, tenants, members, invitations, RBAC, audit log (Phase 1); console UI (Next.js, Phase 6, ADR-017), a BFF that alone reaches the API | |
| Platform-operator realm with TOTP (Phase 1) | MCP server, Terraform actions, inbound webhooks (doc 12) |
| Workflows, actions, templates, sandboxed renderer, preview; brand and policy; channel credentials with encrypted BYO secrets (Phase 2) | Vendor credential verification (Phase 3/4) |
| Tenant-scoped store, migrations, envelope encryption, partition jobs; CI pipeline, container image | AWS deployment (doc 10) |

## 2. Assets (ranked by impact if compromised)

1. **Tenant notification data:** payloads, raw recipients (PII) and rendered content. Encrypted per tenant (ADR-006) and purged after 1–7 days.
2. **Vendor credentials:** BYO secrets, and the platform SES/SNS identities, whose abuse burns sender reputation and money.
3. **API keys and console sessions:** whoever holds one can trigger notifications as the tenant.
4. **Tenant isolation itself:** a cross-tenant read or write is a critical incident (charter §2.1).
5. **Sender reputation:** shared SES domains and SNS origination. One abusive tenant hurts every tenant.
6. **Audit integrity:** the record of who changed what.
7. **Availability:** the accept path and dispatch throughput.
8. **Key material:** KMS CMK, per-tenant DEKs, API key pepper.

## 3. Actors

| Actor | Capability | Motivation |
|---|---|---|
| Anonymous internet | Reaches the ALB/CloudFront: REST, gRPC, later console and MCP | Credential stuffing, DoS, key enumeration |
| Malicious tenant | Valid account and keys, full control of their own templates, payloads and webhook URLs | Read other tenants' data, spam or phishing through our reputation, SMS toll fraud, SSRF into our VPC |
| Compromised tenant credential | A leaked API key or session | Same as the tenant, within that credential's scope |
| Malicious or careless insider / platform operator | Operator realm, production access | Read tenant data, tamper with audit |
| Compromised dependency or vendor | Code execution in our build or runtime, or a lying vendor callback | Exfiltration, status forgery |
| Compromised CI | Pushes images, runs Terraform | Backdoors, secret theft |

## 4. Trust boundaries and data flows

```
internet ──TLS──► ALB/CloudFront+WAF ──► api (REST/gRPC) ──► Postgres (RDS)
                                            │                 ▲
                                            └──► SQS ──► dispatcher ──► vendors (SES, SNS, Twilio, Slack, Graph, webhooks)
console (browser) ──► web (Next.js) ──► api            vendors ──callbacks──► api
operator ──separate realm──► api (operator routes)     scheduler ──► Postgres (relay, purge, partitions)
CI/CD (GitHub OIDC) ──► ECR, ECS, Terraform
```

**B1** internet → api · **B2** console → api · **B3** api/dispatcher → Postgres and SQS · **B4** dispatcher → vendors and tenant webhook URLs · **B5** vendors → callbacks · **B6** operator → tenant data · **B7** CI/CD → production · **B9** SDKs and the Terraform provider → api (Phase 7).

## 5. STRIDE by boundary

### B1: internet → api (REST, gRPC; MCP and webhooks later)

| Threat | Example | Built | Planned |
|---|---|---|---|
| **S**poofing | Forged or guessed API key | 256-bit secret, HMAC with pepper, constant-time compare (`internal/auth/apikey.go`). Prefix-binding test. One 401 for every failure, and a dummy HMAC on unknown prefixes, so neither error text nor timing reveals what failed (`authenticator.go`, `TestAuthenticateRejections`). **Per-IP limit on failed API-key attempts** (20/min, 429 + Retry-After), counting the client IP from `X-Forwarded-For` only when it arrives from a trusted proxy (`TestPerIPRateLimits`, `TestTrustedProxyForwardedFor`, mutation-tested) | WAF rate rule as a shared layer across tasks. OAuth for console and MCP (Phase 1 slice 3, doc 12) |
| **S** | Revoked or expired key still works | Checked on every request (`TestAuthenticateRejections`, the HTTP "revoked key is 401 immediately" test). No auth cache yet, so revocation is instant. A rotation grace period can always be cut short by revoking (`TestRevokeCutsGracePeriodShort`, mutation-tested). Developers can't touch prod keys (mutation-tested) | If an auth cache is added for performance (Phase 3), bound its TTL so revocation lands in ≤ 30 s (docs/05) |
| **S** | A dev key used against prod | The key text carries its environment, and it must match the stored environment record (mutation-tested). **Scopes enforced on the data plane (Phase 3):** a scoped key needs `trigger` to trigger and `read` to read runs and notifications | Workflow allowlists per key (doc 12) |
| **T**ampering | Request smuggling, oversized bodies | 1 MiB body cap on REST, also enforced while reading a streamed body; 1 MiB gRPC messages; header and read timeouts (`lifecycle.NewHTTPServer`) | WAF managed rules (doc 10) |
| **R**epudiation | Tenant denies triggering | Request ids. Correlation fields (`tenant_id`, `api_key_id`) on every authenticated log line and span. **Every run records `source` and the API key as `actor` (Phase 3)** | — |
| **I**nformation disclosure | Error details or stack traces leak | Panics return a generic 500 (test asserts the panic value isn't in the body). Public `/readyz` hides dependency detail, which lives only on the ops port (never behind the ALB). Postgres DETAIL (key values) is kept out of errors (ADR-010) | OpenAPI-driven DAST and fuzzing (docs/06 §2) |
| **I** | Secrets or PII in logs | Logger redacts `authorization`, `api_key`, `token`, `payload`, `recipient`, … at any depth. Access logs record route templates, never raw paths or queries. Tests assert the key secret never appears in logs (`whoami_test.go`) | PII-grep test over captured logs from the full E2E suite (docs/05) |
| **D**enial of service | Flood or slowloris | Server timeouts. Malformed keys rejected by checksum without a DB query. Metric labels kept low-cardinality (unknown methods map to `OTHER`). **Trigger limits (Phase 3):** per-key token bucket (per task, `TRIGGER_RATE_PER_MINUTE`, 429 + Retry-After), at most 1,000 recipients per trigger (and the 1 MiB body cap), atomic per-tenant and platform-wide daily platform-SMS caps at accept | A per-trigger payload size limit below the 1 MiB body cap (payloads are encrypted and stored per run); WAF rate limiting; shared counters if load tests show per-task limits are too loose; autoscaling (doc 10) |
| **D** | DB outage turns every client away for good | Auth returns 503 + `Retry-After`, never 401, so clients retry. Liveness stays 200, so ECS doesn't kill every task on a DB blip (verified live) | — |
| **S/D** | gRPC as a side door | **Built (Phase 4 slice 7):** the gRPC service uses the same API-key authenticator, scopes, per-key trigger limit and per-peer failed-auth limit as REST; every call needs a deadline; 1 MiB messages; reflection only outside deployed environments; health is the only unauthenticated service. A parity test pins REST and gRPC to the same outcomes and error codes | — |
| **E**levation | Key used for control-plane actions | API keys authorize only the data plane (`/v1/whoami`, `/v1/trigger`, `/v1/runs/{id}`, `/v1/notifications/{id}`); console sessions are rejected there and keys are rejected on `/v1/admin` | — |
| **T** | Replayed or concurrent duplicate triggers | Optional `Idempotency-Key` (24 h): the record is inserted inside the accept transaction, so concurrent duplicates produce one run; a different body under the same key is `409` (Phase 3 slice 3, tested) | — |
| **I** | One tenant reads another's runs or notifications by id | Run and notification reads are tenant-scoped through the store (404 across tenants, tested); the dispatcher ignores an envelope whose tenant doesn't own the notification (`TestForgedEnvelopeTenant`) | Extend `TestBOLASweep` to data-plane routes |

### B2: console → api (Phase 1, ADR-011)

| Threat | Built (Phase 1 slice 2) | Planned |
|---|---|---|
| Session theft or replay | Opaque `nfs_` tokens (256 bits), only SHA-256 stored, idle 12 h / absolute 7 d, immediate revocation (logout, revoke, reset revokes all). Tokens never logged (`TestConsoleJourney` greps logs) | **Built in the web app (Phase 6 slice 4, E2E-tested), ADR-017 §2:** `__Host-nfx_session` HttpOnly, Secure, SameSite=Lax; a new cookie on every login (no fixation); forwarded server-side only, never in JavaScript, URLs, logs or RSC payloads |
| Token confusion | Each token kind accepted by exactly one route group: sessions are rejected on the data plane and API keys on console routes (`TestSessionsNeverAuthorizeTheDataPlane`, error-mapping test) | — |
| CSRF | API is bearer-only (no cookies), so it can't be targeted by CSRF directly | **Built in the web app (Phase 6 slices 3–4; unit, mutation and E2E-tested), ADR-017 §2:** every mutation is a server action with Next's Origin/Host check, an explicit Origin allowlist and a double-submit token; each layer mutation-tested |
| Credential stuffing / brute force | argon2id (46 MiB, concurrency-bounded); per-account progressive backoff in Postgres (race-free, shared across tasks, also for unknown emails); per-IP limits on login, signup, reset and verify; uniform `invalid_credentials` with dummy-hash timing (`TestLoginFailuresAreUniformAndBackOff`, `TestThrottleCountsConcurrentFailuresExactly`) | WAF rate rules; vetted breached-password dataset before GA |
| Account enumeration | Signup and forgot-password return identical responses for existing and unknown emails; an existing owner gets a "you already have an account" email (`TestConsoleResponsesDoNotRevealAccounts`) | — |
| Token leakage via links | Emailed tokens travel in the URL fragment (never sent to servers or logged); single use, atomic consume; a new reset invalidates older links | — |
| Mail bombing | At most 3 reset emails per address per hour, applied silently | Per-IP signup mail cap (Phase 1 slice 4 with invitations) |
| Email header injection | CR/LF in To/Subject/From rejected before sending (`TestHeaderInjectionRejected`) | — |
| Login CSRF through the OAuth callback | API state single-use, PKCE, nonce (ADR-011 §3) | **Built (Phase 6 slice 4):** the console binds the state to the browser that started the flow (`__Host-nfx_oauth`, 10 min, constant-time match) before calling the API |
| Shared per-IP limits behind the console, or spoofed client IPs | — | **Built (Phase 6 slice 4):** the console forwards `X-Forwarded-For` and `User-Agent`; the API trusts only `TRUSTED_PROXIES` (web tier + ALB) and takes the rightmost untrusted address; E2E proves one browser's limit doesn't affect another. Phase 8 must set `TRUSTED_PROXIES` to exactly the ALB and web subnets |
| Open redirect after login | — | **Built (Phase 6 slice 4):** `next=` must be a same-site relative path (tested) |
| Cross-user data through framework caches | — | **Built (Phase 6, ADR-017 §3; E2E-tested in slice 10):** every API call `no-store`, every console route rendered per request and sent `Cache-Control: no-store`, CDN caches static assets only. Right after the owner renders a tenant page, another user's HTML request is a 404 and their RSC request (what client navigation fetches) carries only the not-found fallback, `no-store`, with none of the tenant's data. The client bundle is scanned on every build for server-only configuration and code (`scripts/bundle-check.mjs`) |
| XSS through tenant-written templates | API renders with escaping and sanitizes email HTML (ADR-012) | **Built (Phase 6 slice 6, E2E- and mutation-tested):** email previews are posted into an iframe with `sandbox=""` and served by a CSRF-checked route under their own script-free CSP (`default-src 'none'; …; sandbox`); the preview HTML never enters the console's document, whose CSP is unchanged; a hostile template renders without `<script>` or handlers and opens no dialog. ADR-017 §7: email preview in a sandboxed iframe (no scripts, no same-origin); CSP with per-request nonces, `frame-ancestors 'none'`, `object-src 'none'`, `base-uri 'none'` |
| Secrets exposed by the UI (API keys, credential secrets) | API returns a key's plaintext once and never returns credential secrets (ADR-013) | **API keys built (Phase 6 slice 5, E2E-tested):** the plaintext comes only from the create/rotate action's result, is absent after a reload, and survives a no-grace rotation on screen; destructive actions need a typed confirmation checked server-side, and owner promotion and tenant deletion need a fresh password. **Credential secrets built (Phase 6 slice 7, E2E- and mutation-tested):** write-only inputs; never in any page, the API list, the audit log or a server action's response (only a 4-character hint); a generated signing secret is shown once. ADR-017 §7: plaintext shown once from the action result, never stored or cached; `Cache-Control: no-store` on console responses; secret fields write-only; E2E log grep for keys and secrets |
| Audit trail tampering or leakage | Append-only store (no update/delete methods); tenant trail readable by admin/owner only (`audit.view`), keyset-paginated, public ids only; operator actions show as `notifex`, never the staff account id; every event carries the request id | Export to tamper-evident storage (S3 Object Lock) in Phase 7 |
| Mass assignment / unexpected fields | Strict JSON decoding rejects unknown fields (mutation-tested) | — |
| OAuth account takeover | PKCE S256 + single-use, provider-bound `state` (10 min) + `nonce`; exact-match redirect allowlist; ID token signature, issuer, audience, expiry and nonce verified; Microsoft keyed on `tid:oid` with per-tenant issuer check, email trusted only with `xms_edov` (nOAuth); GitHub primary *verified* email only; unverified provider emails never looked up; auto-link only when both sides are verified; linking requires the session that started it (linking CSRF). Each rule covered by a failing-on-mutation test against a fake IdP (`oauth_test.go`). **Console half E2E-tested (Phase 6 slice 10):** starting sends the browser to the provider with PKCE S256, the exact redirect URI and a fresh state bound to an HttpOnly `__Host-nfx_oauth` cookie (10 min); a callback with a state this browser didn't start, a wrong state or no code is refused and never reaches the API (counted in the API's access log), and any callback clears the binding | Real-provider smoke test in staging (the code exchange is never run against a real provider in tests) |
| XSS through tenant content | — | **Built (Phase 6):** see "XSS through tenant-written templates" above; every page renders tenant strings as React text (no `dangerouslySetInnerHTML`), charts included, under a nonce CSP |
| BOLA across tenants | Path-scoped `/v1/admin/tenants/{id}`: anything but a live membership is `404`, including malformed and nil ids (`TestTenantAdminBOLA` sweeps every tenant endpoint as a member of another tenant). Capabilities enforced in the service layer from a literal role × capability matrix test. Last-owner and tenant-cap invariants hold under concurrency (row locks, mutation-tested). Invitations are email-bound, single use and expiring, and a wrong-account accept doesn't consume the link. **Route-driven sweep (slice 7):** `TestBOLASweep` enumerates every route the router serves under `/v1/admin/tenants/:tenant_id` and calls each, as the owner of another tenant, in three shapes (foreign tenant path; own tenant path with foreign object ids; own tenant and app with foreign deeper ids and foreign ids in bodies). All must be `404` and the victim's state and audit trail must be unchanged. A route without a sweep entry fails the test, so new routes can't skip it. Mutation-checked: removing both tenant guards from one store read fails the sweep | Extend the sweep's route prefix to `/v1` data-plane routes (runs, notifications) as they ship |

### B3: services → Postgres / SQS (tenant isolation)

| Threat | Example | Built | Planned |
|---|---|---|---|
| **I/T** cross-tenant read or write | A store method forgets `tenant_id` | Explicit `TenantID` on every method. ent interceptor and hook add `tenant_id = scope` and **fail closed** with no scope (`TestScopeEnforcementFailsClosed`, mutation-tested). Isolation table covers every tenant-scoped method (`TestTenantIsolation`). Cross-tenant ids return 404 | Postgres RLS as the 4th layer (ADR-019 slice 4: the app login is confined per transaction, a missing scope raises, `TestRLSEnforcedByPostgres`); docs/06 BOLA suite against every endpoint as they ship |
| **T** cross-tenant references | Tenant B's environment pointing at tenant A's app | Composite FKs reject it at the database, even from raw SQL (`TestDatabaseRejectsCrossTenantReferences`) | — |
| **T** mass assignment | `tenant_id` in a request body | The store takes the tenant from the authenticated principal, never from input. Scoped creates for another tenant fail | Request DTOs never expose `tenant_id` (Phase 1 review checklist) |
| **I** stolen DB snapshot or backup | Read payloads | RDS encryption (planned) plus per-tenant AES-256-GCM DEKs. AAD binds tenant, row and **column**, so ciphertexts can't be moved between cells. Wrapped DEK bound to its tenant via encryption context (`internal/crypto` tests, fuzz) | **Built (Phase 8a slice 3):** KMS key provider (`internal/crypto/kms`): DEKs generated and unwrapped by the tenant-data CMK with the tenant encryption context, KMS told the exact key ARN on every decrypt (a ciphertext can't be steered to another CMK), no local-key fallback when deployed; IAM grants conditioned on the context `purpose` (docs/10 §3). DEK cache TTL is the cross-instance shred window (5 min) |
| **I** PII in queue messages | Payload ends up in SQS | Envelope carries ids only (ADR-004). **Built (Phase 3):** strict decoding rejects unknown fields, so nothing can be smuggled through the queue (`TestEnvelopeRules`); undecodable messages go to the DLQ without reaching a handler. Payloads, recipients and rendered content are encrypted per row with AADs bound to tenant, row and column | — |
| **T** duplicate or lost dispatch | Redelivery, crash mid-send, lost outbox publish | Conditional claim with a lease; a claim held under a valid lease is left for redelivery; outcomes recorded in one transaction conditional on still holding the claim; retries through the outbox; usage unique per notification. Tested: duplicate delivery, crash mid-send, lost claim, relay after API crash, concurrent relays (Phase 3 slices 4–5); `make load-smoke` verifies zero lost and zero double-billed on every run (docs/perf) | Outbox-recovery and failover drills under load (Phase 8) |
| **R** audit tampering | Erasing history | Append-only store API (no update or delete); audit written in the same tx as the mutation (`TestWithTx`) | Separate DB role with INSERT-only rights on `audit_events`; export to S3 Object Lock (Phase 8) |
| **D** runaway queries | Unbounded list | Every list is keyset-paginated with a max of 200. Partition DDL runs under `lock_timeout` | Statement timeout per role (Phase 3) |
| **E** SQL injection | Dynamic DDL | ent parameterizes queries. Partition DDL identifiers are regex-validated and quoted (`TestValidation`) | semgrep rules in CI (docs/06) |

### B4: dispatcher → vendors and tenant URLs (Phase 2–4)

| Threat | Mitigation (planned) |
|---|---|
| **SSRF** via the webhook channel or logo fetches | **Built (Phase 3 slice 6, `internal/netguard`):** webhook URLs are checked at save (https, public host by the SMTP host rule, port 443 or 1024–65535, no userinfo) and again at send; every outbound connection (webhook, SMTP, vendor APIs) goes through a dialer that checks each **resolved** address (loopback, RFC 1918, CGNAT, link-local and metadata, NAT64, IPv4-mapped forms refused; tested with names that resolve to loopback); redirects are never followed; proxy environment variables ignored; 15 s timeout, responses read to 64 KiB. Still planned: an egress allowlist proxy (defence in depth) and logo fetches (none today) |
| **Spoofing our identity** (spam or phishing through platform SES/SNS) | Sandbox tenants by default (built: new tenants are always sandboxed, and only an operator can lift it). Verified sender domains, bounce and complaint auto-suspension, per-tenant daily SMS limit enforced atomically at accept (ADR-005) |
| **SMS toll fraud / pumping** | Country allow/deny lists, per-tenant daily caps plus a platform cap below the AWS spend quota, velocity alerts |
| **Credential leakage** | BYO secrets envelope-encrypted, decrypted only in the dispatcher at send time, never logged, write-only in the API (ADR-005). **Built (slice 6):** adapters never keep vendor or transport error text (it can contain a Slack webhook URL, which is itself a secret, or a recipient address): every failure is a fixed code and message, asserted in tests. The decrypted secret map is wiped after the send |
| **Template injection (SSTI)** | Sandboxed renderer (ADR-012): Handlebars subset with no helpers, partials or I/O; JSON-only render context; step, depth and output budgets; context-dependent escaping; JSON channels render string leaves only (one shared output budget per render). **Built (Phase 2 slice 2, `internal/workflow/render`):** 5 fuzz targets (parse/execute budgets, HTML escaping round trip, sanitizer output, SMS segments, webhook JSON structure); the escaping and sanitizer properties are mutation-checked |
| SSRF or file read through payload schemas | JSON Schema compiler with a loader that refuses every external `$ref` (remote and `file://`), tested; 64 KiB cap (Phase 2 slice 4) |
| Vendor secret disclosure (API, logs, audit, backups) | Write-only secrets: accepted on create and rotate only; responses carry `has_secret` and a 4-character hint; never in audit events or logs (asserted by grep over responses, server log and audit trail); AES-256-GCM under the tenant DEK with AAD bound to the credential row (copied ciphertext fails); crypto-shred makes them unreadable (Phase 2 slice 5, ADR-013) |
| SSRF through tenant SMTP hosts and Slack URLs | SMTP host must be a public IP or a qualified public name (private, loopback, link-local, CGNAT, metadata, NAT64, numeric-trick and internal-TLD names rejected, tested); Slack webhook pinned to `https://hooks.slack.com/services/`; dialer-level check on resolved addresses in Phase 3 (DNS rebinding) |
| Push credentials pointing the dispatcher elsewhere | **Built (Phase 4 slice 4):** an FCM service account must name `https://oauth2.googleapis.com/token` as its `token_uri` (checked on save and at send); the JWT bearer exchange and FCM/APNs calls go through `netguard`; APNs device tokens must be hex (no path injection); keys are validated (RSA for FCM, P-256 for APNs) and never echoed in errors |
| Confused deputy with BYO SES | Cross-account role with a per-credential, Notifex-generated `external_id`; no static AWS keys stored. **Built (slice 6):** the dispatcher never assumes a role without the external id, and the send is signed with the assumed role's short-lived (15 min) keys, tested on the wire against a fake STS/SES |
| **Header injection** | CRLF rejection in subject, sender and recipient fields (Phase 2). **Built (slice 6):** SMTP refuses any header value with CR, LF or NUL before dialing; display names and subjects are RFC 2047-encoded for SMTP and SES |
| **Downgrade to plaintext SMTP** | TLS is mandatory: implicit TLS or STARTTLS, and a server that doesn't offer STARTTLS fails the send (`tls_unavailable`) instead of sending in the clear; certificates are verified against the configured host (slice 6, tested) |

### B8: observability, retention, replay, streaming and alerts (Phase 5; ADR-016)

| Threat | Mitigation (planned) |
|---|---|
| Purge deletes too much or too early (data loss), or too little (retention promise broken, DPDP/GDPR) | **Built (Phase 5 slice 3):** the predicate requires `terminal_at` and uses the tenant's retention clamped to 1–7 days (default 7); a run's payload goes only when none of its notifications holds data; boundary tests per retention value (just inside / just past), pending rows never touched, an end-to-end "no PII after retention" test from a real trigger; mutation-checked; dry run by default (`PURGE_ENFORCE`) |
| Partition drop removes data younger than promised | **Built (Phase 5 slice 3):** 100-day cutoff on top of `partition.Manager`'s 90-day guard; the dry run lists exactly what an enforced run drops (tested); old runs and unreferenced snapshots use the same cutoff, and a snapshot still used by a newer run stays; dry run by default (`PARTITION_DROP_ENFORCE`) |
| Replay as a spam or double-send tool | **Built (Phase 5 slice 5):** only from failed/expired/sent_unconfirmed, one open replay per original (serialized on the run's row lock; concurrent replays create exactly one, tested), within 9 days of the run, never into a canceled run, needs the `trigger` scope (or, from the console, `notifications.operate`, audited as the user, Phase 6), shares the per-key trigger rate limit, billed per notification, platform SMS reserves the daily limit again; `409 payload_expired` after purge; recipient re-encrypted under the new row id; mutation-checked |
| Cross-tenant reads through runs, timelines, metrics, failures or usage | **Runs, run detail and notification detail built (Phase 5 slice 4):** every read is tenant-scoped through the store and checked against the application (and, on the data plane, the key's environment); the three console routes are in the route-driven BOLA sweep (55 routes, all 404 across tenants); store isolation tests for list and counts; mutation-checked. **Metrics, failures and usage built (slice 6):** rollup reads filter by tenant in SQL (tested directly with another tenant's id), after the service checks the application; usage needs the new `usage.view` capability (admin, owner); the three routes are in the BOLA sweep |
| Streaming as a DoS vector | **Built (Phase 5 slice 7):** gRPC stream interceptors now enforce the same deadline and API-key checks as unary calls (before them, a streaming RPC would have skipped authentication); 20 open streams per key per API task (`rate_limited` beyond); streams end cleanly after 15 minutes; one indexed, partition-pruned query per stream per second (up to 500 events); `read` scope; the target must be in the key's environment; mutation-checked |
| Alerts used to amplify sends | **Built (Phase 5 slice 8):** alerts trigger only the tenant's own workflow in the same application (validated at create and update), at most once per transition (a conditional state update; an evaluator that loses the race doesn't notify), with a cooldown (5 min–24 h) between firings; at most 50 rules per application; billed like any run; `source = alert`, actor `system`/rule id; rules are admin/owner and audited; the evaluator's cross-tenant listing is an explicit, reviewed tenant-scope bypass (`alert_evaluation`); off unless `ALERTS_ENABLED`; mutation-checked |

### B9: SDKs and the Terraform provider → api (Phase 7; ADR-018)

| Threat | Built | Planned |
|---|---|---|
| Terraform triggers a workflow nobody meant to expose | **Built (Phase 7 slice 2):** API key `kind` (`terraform`, fixed at creation, kept on rotation) and workflow flag `exposed_to_terraform` (off by default, toggled in the console, audited), enforced in `trigger.Service` for REST and gRPC before anything is written (`403 workflow_not_exposed`, tested that no run is created); same rule on the data-plane workflow read; mutation-checked | — |
| A `terraform` key cancels runs or replays sends | **Built (Phase 7 slice 2):** refused in the service on cancel and replay (`403 forbidden`, gRPC `PERMISSION_DENIED`), state unchanged; mutation-checked | — |
| Forged `Notifex-Client` header to gain access or hide | **Built (Phase 7 slice 2):** the header only labels the run's `source` (four allowlisted names, else `rest`; internal sources like `alert` can't be claimed); authorization never reads it; tested with forged values | — |
| Retries cause duplicate sends | Idempotency keys on trigger, 24 h (ADR-014). **Built (Phase 7 slices 3–6):** the Go, Node and Python SDKs always send a key and reuse it on retries; replay (no key) is retried only when the request provably wasn't processed; ≤ 3 attempts with jitter; a long `Retry-After` is returned, not slept on; the Terraform action derives its key from the trigger, so an identical re-apply or `-invoke` within 24 h returns the original run (tested against the stack); mutation-checked in every SDK | — |
| SDK or provider leaks the API key | **Built (Phase 7 slices 3–6):** the key never appears in errors, string forms or debug output (tested and mutation-checked per SDK: `String`/`GoString`; `util.inspect`/`JSON.stringify`; `repr`/`vars()`, no pickling); redirects are refused, so it's never sent on; plain `http://` refused except loopback; the provider's `api_key` is sensitive and defaults to `NOTIFEX_API_KEY` | — |
| Plan-time checks send notifications | **Built (Phase 7 slice 6):** the action sends only in `Invoke` (apply or `-invoke`); `ModifyPlan` only reads the workflow; six plan-failure acceptance tests assert that nothing was sent | — |
| Supply chain: typosquatted or hijacked SDK packages | — | Nothing published in Phase 7; before launch: reserved names, 2FA and provenance on npm/PyPI, signed Go tags (owner's call) |

### B5: vendor callbacks → api (Phase 4)

| Threat | Mitigation (planned) |
|---|---|
| Forged delivery status (false "delivered", billing manipulation) | **Built (Phase 4 slice 3, `internal/callback`):** signature verification per provider (SendGrid ECDSA, Twilio HMAC-SHA1 over `PUBLIC_API_URL`, SNS signature v2 with the cert host pinned and the topic matched, WhatsApp HMAC-SHA256), 5-minute replay window where the vendor signs a timestamp, dedupe on vendor event ids, idempotent on `notification_id`; `usage_records` unique per notification (ADR-007, ADR-015 §3) |
| Cross-tenant receipt (tenant A's credential reporting on tenant B's notification) | The tenant comes from the callback's credential (or the platform SES `tenant_id` tag), never the body; a notification the tenant doesn't own is dropped and counted (ADR-015 §1) |
| Callback flood (DoS on a public, session-less endpoint) | 1 MiB body cap, per-credential rate limit, signature check before any database write, quick `204`; WAF later; off unless `CALLBACKS_ENABLED` |
| Microsoft 365 credentials reaching other hosts | **Built (Phase 4 slice 6):** the Entra token and Graph calls go only to `login.microsoftonline.com` / `graph.microsoft.com` (public cloud) through `netguard`; tenant and client ids must be GUIDs (no path injection), the sender is path-escaped; Teams webhook URLs must be on Microsoft workflow hosts, checked on save and at send. Tenants should restrict the app to the sender mailbox with an Exchange application access policy (documented, not enforceable by us) |
| Reflected content through the WhatsApp verification echo | **Built (Phase 4 slice 5):** the challenge is echoed only for the right verify token (constant-time compare), only if it is a plain token (`[A-Za-z0-9_-]{1,256}`), as `text/plain` with `nosniff` |
| Cross-number receipts on a shared Meta app | **Built (slice 5):** WhatsApp statuses are applied only when the webhook's `phone_number_id` is the credential's, and only to notifications the credential's tenant owns |
| SSRF through SNS `SubscribeURL` / `SigningCertURL` | Fetched only from `https://sns.<region>.amazonaws.com/` through `netguard`, and only for the credential's configured topic |
| PII in stored receipts | Only normalized fields are kept (type, code, vendor timestamp); raw bodies are never stored |
| Callback flood | Per-provider rate limit, cheap signature check before any DB work |

### B6: platform operator → tenant data (Phase 1+)

| Threat | Built (Phase 1 slice 6) | Planned |
|---|---|---|
| Insider reading payloads | Separate realm: `operators` and `operator_sessions` tables, `nfo_` tokens accepted only on `/v1/operator` (and rejected everywhere else; tested). Operators have no payload, template or credential endpoints at all | Payload decryption requires KMS permissions held only by the dispatcher role, never operators (Phase 8 IAM) |
| Operator account takeover | Password (argon2id) **and** TOTP on every login; a TOTP code is single use (atomic `totp_last_step` advance; 8 concurrent logins with one code → exactly one session, tested); uniform `401` for every failed factor; per-account backoff plus 5/min per IP; sessions idle 30 min, absolute 8 h; `disable` revokes every session at once | WAF IP allowlist or VPN for `/v1/operator` (Stage 2); WebAuthn |
| Rogue operator account | No signup endpoint: accounts are created only by `cmd/operator` from a trusted terminal. The TOTP secret is shown once and stored sealed (AES-256-GCM, platform key via `KeyProvider`, context bound to the operator id) | Two-person approval for `operator create` (Stage 2) |
| Snooping without trace | **Every** operator request is audited with actor type `operator`, reads included, and misses on unknown tenant ids too. A read whose audit write fails returns no data | Audit-log export and alert on unusual operator volume (Phase 7) |
| Silent config changes | Status, plan, sandbox, `platform_sms_daily_limit` and quota changes require a `reason`; the audit event stores before, after and reason in the same transaction. Operators cannot delete a tenant (owner-only crypto-shred) or change a deleted one | Two-person review for platform SMS cap changes |
| CLI output leaking the TOTP secret | `cmd/operator` prints it to the operator's terminal only; documented: never run it as an ECS task (CloudWatch would keep it) | — |

### B7: CI/CD → production

| Threat | Built | Planned |
|---|---|---|
| Malicious dependency | `go.sum` pinning; govulncheck; Trivy fails on HIGH/CRITICAL; base images pinned by digest; tool versions pinned in the Makefile | Pin GitHub Actions by SHA (TODO in `ci.yml`); SBOM + cosign + SLSA provenance (Stage 2) |
| Secret leak in repo | gitleaks in CI; `.env*` gitignored; dev placeholder secrets only used with `NOTIFEX_ENV=local` and rejected elsewhere (config tests) | Secret scanning push protection on GitHub |
| Long-lived cloud credentials | — | GitHub OIDC → scoped IAM roles, protected environments (doc 10) |
| Unreviewed schema change | Migrations are generated and reviewed files; `migrate-check` and squawk in CI; forward-only `migrate` refuses dirty databases | Migration dry-run on a prod-sized copy (charter §6) |

## 6. Residual risks (likelihood × impact)

| # | Risk | L | I | Status / next action |
|---|---|---|---|---|
| R1 | ~~No rate limit on failed API-key auth~~ **Mitigated (Phase 1 slice 2):** per-IP limiter on failed API-key attempts (per task); WAF rule still to add as the cross-task layer | L | M | WAF rate rule on API-key auth paths: Phase 8a slice 6 (ADR-019 §6) |
| R2 | **Shared-sender abuse once real vendors exist** (spam, phishing, SMS pumping) | H | H | Phases 2–3: verified domains, caps, suspension hooks before Stage 2 (real vendors) |
| R3 | **SSRF through the webhook channel** — resolve-then-connect guard built (slice 6) | L | H | Egress proxy as a second layer before Stage 2: Phase 8a slice 6 (own subnet; security group denies the VPC CIDR and metadata address; ADR-019 §6); keep the netguard tests mandatory for any new outbound client |
| R4 | ~~CI has never run on GitHub~~ **Mitigated:** CI (lint, race tests, migrations + squawk, vuln, contracts, gitleaks, image + Trivy) has run green on every merged PR since #4 | — | — | Keep CI required on `main` |
| R5 | **GitHub Actions pinned by tag, not SHA** | L | H | Phase 8a slice 7: pin by commit SHA, Dependabot for actions (ADR-019 §7) |
| R6 | **Crypto-shred takes up to one DEK-cache TTL (5 min) on other instances** | L | M | Accepted (ADR-006); tenant deletion also stops processing first |
| R7 | **Backups (PITR) keep payloads longer than tenant retention** | M | M | Accepted; covered by crypto-shred; disclose in the DPA (ADR-006) |
| R8 | **RLS built, not yet live:** until a deployed environment sets `DATABASE_SYSTEM_URL`, isolation relies on the app layer plus composite FKs. The scheduler stays on the owner (partition DDL) and is not RLS-confined | L | H | ADR-019 slice 4: RLS on every tenant table, the API, dispatcher and operator CLI refuse to start outside local without it, and check their login can't bypass it. Terraform creates the logins and migrate sets them (slice 5). Remaining: staging rollout (8b) |
| R9 | **Auth makes 3 DB queries per request;** caching would add a revocation lag | M | L | Measure in Phase 3 load tests; if caching, bound TTL ≤ 30 s |
| R10 | **External pen test not done** | — | — | Stage 3 gate (charter §5); out of scope for automated work. Scope must include the in-house renderer (ADR-012) and credential handling (ADR-013) |
| R11 | ~~SMTP host checked at save time only~~ **Mitigated (Phase 3 slice 6):** the SMTP adapter dials through `netguard`, which checks every resolved address before connecting | — | — | — |
| R14 | **A slow or hostile webhook endpoint ties up dispatcher handlers** (15 s each) and retries | M | M | Per-tenant webhook rate limits in the policy; the per-tenant concurrency cap per channel (Phase 8a slice 2, ADR-019 §3) bounds how many handlers one tenant's slow endpoint can hold on a task; per-endpoint circuit breaking after the 8b load tests |
| R12 | **Credentials are unverified until the dispatcher exists;** a typo surfaces on first send, not on save | M | L | Accepted (ADR-013 §6); asynchronous verification in Phase 3/4 |
| R15 | **BYO SES receipts need SNS `SignatureVersion=2`** (AWS defaults to 1); until a tenant changes it, its receipts are refused and its emails go `sent_unconfirmed` (unbilled) | M | L | Onboarding docs and a console check, not built in Phase 6 (its approved slices left receipt onboarding out); handed on to the integrations phase with the platform Slack/Outlook install flows; accepting v1 (SHA1) is a deliberate non-goal |
| R16 | **Graph `Mail.Send` (application) can send as any mailbox** in the tenant's organisation unless they add an Exchange application access policy | M | M | Documented on the credential (the `sender` field's description, shown in the console's credential form); the policy command in onboarding is handed on to the integrations phase; can't be enforced from our side |
| R17 | **Signature verifiers are security-critical code we own** (SendGrid ECDSA, Twilio HMAC, SNS RSA, Meta HMAC) | L | H | Mutation-checked (Phase 4); pen-test scope (R10); Twilio checked against its documented vector |
| R13 | **Renderer is security-critical code we own** (template injection, resource exhaustion) | L | H | Fuzzed and mutation-checked (Phase 2 slice 2); run fuzz targets in CI nightly; pen-test scope (R10) |
| R18 | **Index migrations run inside a transaction, so they can't use `CREATE INDEX CONCURRENTLY`;** on a large existing table an index build blocks writes for its duration (each such statement carries a justified `squawk-ignore`) | M (once tables are large) | M | Phase 8a slice 7: a non-transactional mode in `cmd/migrate` for `CONCURRENTLY` (per-partition builds, then attach; ADR-019 §7); until then indexes land while tables are small |
| R19 | **The CI apply role has `AdministratorAccess`** (it manages IAM and KMS); a workflow that can assume it controls the account | L | H | ADR-019 slice 5: assumable only through GitHub OIDC with the subject pinned to the repository's protected environment of the same name (plan uses a read-only role). Slice 7: environment protection with required reviewers on prod, SHA-pinned actions (R5). Later: a permissions boundary once the managed resource set is stable |

## 7. Review triggers
Update this document whenever any of these lands: a new external surface (endpoint group, protocol, callback), a new data store or queue, a new class of secret, a new tenant-supplied input that is rendered, fetched or executed, or a change to the operator realm. Every PR that adds a surface links the section it changes.
