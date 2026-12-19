# ADR-017 — Console architecture (Next.js)

- **Status:** Proposed (2026-11-29). Phase 6 plan approved as proposed.
- **Decider:** Shobhit
- **Builds on:** ADR-003 (separate deployable), ADR-011 (sessions, cookie and CSRF contract), ADR-012 (templates), ADR-013 (credentials), ADR-016 (observability read model)

## Context
Every console capability already exists in the Go API: auth, tenants, members, apps, keys, workflows, templates and preview, credentials, runs, metrics, usage and alerts. Phase 6 builds the console on top of it. The console is a new internet-facing deployable that holds session tokens, shows API keys once, takes credential secrets and renders tenant-written HTML, so its architecture is security-relevant, not only a UI choice.

## Decisions

### 1. Backend for frontend: the browser never calls the Go API
- **Reads:** server components call the API.
- **Writes:** every mutation is a server action, whose server side calls the API.
- **No direct browser access:** the browser talks only to the Next.js app, so the API needs no CORS and no session token ever reaches browser JavaScript.
- **Network:** the web app reaches the API on an internal URL (`NOTIFEX_API_URL`, `http://api:8080` in compose). It is not exposed to the browser: no `NEXT_PUBLIC_*` API URL.

### 2. Sessions and CSRF (implements ADR-011 §1)
- **Cookie:** the session token lives in `__Host-nfx_session` (HttpOnly, Secure, SameSite=Lax, Path=/, no Domain). It is set by the login, signup-verify and OAuth-callback actions, and cleared and revoked on logout. A login always sets a new cookie (no session fixation).
- **Forwarding:** server code forwards the cookie as `Authorization: Bearer nfs_…`. It is never logged, never put in a URL and never serialized into a React Server Component payload.
- **CSRF, three layers on every server action:**
  1. Next's built-in Origin/Host comparison;
  2. an explicit Origin allowlist (`CONSOLE_ORIGINS`);
  3. a double-submit token: a random value in a non-HttpOnly `__Host-nfx_csrf` cookie, echoed in a hidden form field and compared in constant time.
  Each layer is mutation-tested.
- **Responses:** a `401` from the API clears the cookie and redirects to login. `403 reauth_required` opens the re-authentication step (`POST /v1/auth/reauth`) and retries the action once.
- **Route guard:** the Next 16 request proxy (formerly middleware) redirects unauthenticated requests for console routes to login. It is a convenience: the API still decides every authorization.

### 3. No shared caching of tenant data
- **Every request to the API** goes through one server-only wrapper that sets `cache: "no-store"`.
- **Every console route renders per request.** Nothing tenant-specific goes in the Next data cache, the full-route cache or a CDN.
- **CloudFront** (Phase 8) caches only `/_next/static/*` and public assets.
- **Test:** an E2E test logs in as two users of different tenants and checks that neither ever receives the other's page, data or RSC payload.

### 4. Typed API client
- **Generation:** `openapi-typescript` generates types from `api/openapi.yaml`, and `openapi-fetch` (a small runtime) makes the calls.
- **Drift check:** the generated file is committed (`web/src/api/schema.d.ts`), and CI fails when regenerating it changes it, like `api/gen` for protobuf.
- **Server-only:** the wrapper is marked `server-only`, so importing it from a client component fails the build.

### 5. Tooling
- **Package manager and runtime:** npm, with one `package-lock.json`. Node is the current LTS, pinned in `.nvmrc` and the Dockerfile. Next 16, React 19, Tailwind v4 and TypeScript (strict) are pinned to exact versions at scaffold time.
- **Checks:** ESLint, `tsc --noEmit`, Vitest, Playwright (with axe), `npm audit --audit-level=high`, a bundle-size budget and Lighthouse CI (docs/05, docs/11).
- **Image:** `output: "standalone"`, a multi-stage Dockerfile, a non-root user and linux/arm64, scanned by Trivy in CI like the Go image.

### 6. UI
- **Components:** Tailwind v4 and Radix primitives (focus management, ARIA and keyboard behaviour), plus a small set of our own components. No full UI kit.
- **Charts:** hand-rolled SVG with an accessible table alternative. A chart library only if that proves insufficient.
- **Template editing:** a plain textarea, the server-side preview endpoint (ADR-012) and an SMS segment counter (GSM-7: 160/153 characters; UCS-2: 70/67). No code-editor dependency yet.
- **Live updates:** polling. An open run or notification refreshes every 5 seconds until it settles. Server-sent events wait until polling is measured as insufficient.
- **Dates:** shown in UTC, with local time on hover. English only.
- **Accessibility target:** WCAG 2.2 AA on core flows. Every view has loading, empty and error states.

### 7. Tenant-written content and secrets
- **Email HTML preview:** rendered in a sandboxed iframe (`srcdoc`, `sandbox` without `allow-scripts` or `allow-same-origin`). Other channels' previews are shown as text.
- **Security headers:**
  - a CSP with per-request nonces (`script-src 'nonce-…' 'strict-dynamic'`, no inline scripts, `frame-ancestors 'none'`, `object-src 'none'`, `base-uri 'none'`);
  - HSTS, `Referrer-Policy: strict-origin-when-cross-origin`, `X-Content-Type-Options: nosniff`;
  - `Cache-Control: no-store` on every console response.
- **API key plaintext:** shown once, from the result of the create or rotate action. It is never stored, cached, logged or present after a reload.
- **Credential secrets:** write-only. Forms send them to the API and never render them back; the API returns only hints (ADR-013).

### 8. API additions for the console (contract)
- **Console cancel and replay:** `POST /v1/admin/tenants/{t}/applications/{a}/runs/{run_id}/cancel` and `…/notifications/{notification_id}/replay`. They need a session with `notifications.operate` (developer and up, per the docs/03 matrix) and reuse the data-plane cancel and replay services with the same rules, responses and errors (ADR-016 §4, §5). The data-plane routes need an API key with the `trigger` scope, which the console never holds.
- **SMS remaining:** `GET /v1/admin/tenants/{t}/usage` adds `platform_sms: {limit, used_today, remaining}` for today (UTC), for the same audience as usage (admin and owner).

### 9. Out of scope for Phase 6
- **Platform Slack and Outlook install flows:** their own phase (backend credential work).
- **Operator console:** the CLI and `/v1/operator` cover it.
- **Server-sent events:** deferred (§6).
- **Languages:** English only.

## Consequences
- **Deployables:** a third one (`web`), with its own image, CI job, compose service and (Phase 8) ECS service behind CloudFront.
- **Threat model:** B2 gains the web app's rows: cookie, CSRF, cache isolation, CSP and preview sandbox.
- **CI time:** the per-PR Playwright smoke adds about 5–8 minutes. The full suite runs nightly.

## Alternatives considered
- **Browser calls the API with a bearer token in JavaScript:** exposes the token to XSS and needs CORS. Rejected.
- **API sets the session cookie itself:** makes the API cookie-authenticated and therefore a CSRF target. Rejected (ADR-011).
- **orval or hey-api clients:** larger runtime and more generator lock-in than types plus a fetch wrapper.
- **A full component kit:** speed now, but bundle size and a styling system we'd fight later.
- **A chart library:** for small datasets, the bundle and accessibility cost outweighs the benefit.
- **Server-sent events now:** a long-lived connection per viewer and new API surface, before polling has been shown to be insufficient.

## Amendment (2026-11-29, Phase 6 slice 2): API additions as built
- **Console cancel and replay** (`internal/runs`): the service checks `notifications.operate`, confirms the run or notification belongs to the application, and calls the trigger service in the target's **own environment**, so the console works across an application's environments. The trigger service's new `CancelRunAs` / `ReplayAs` run the same code as the data-plane routes and add an audit event in the same transaction: `run.cancel` (number canceled) or `notification.replay` (replay id and status), with the user as actor. Data-plane cancel and replay stay unaudited, as before. Errors are mapped exactly as on the data plane (`409 payload_expired` / `conflict`).
- **`platform_sms` in tenant usage:** today's (UTC) reservations from the platform-SMS counter against the tenant's limit; `remaining` never goes below 0.
- **Local OAuth redirect:** no change needed. `.env.example` already lists `http://localhost:3000/oauth/callback`, and no provider is configured locally.
- **Tested:** viewers refused, developers allowed, a dev-environment run canceled from the console, the replay conflict and `payload_expired`, another application's path not found, idempotent cancel, both audit events attributed to the developer, `platform_sms` values and tenant isolation, response validation against the spec, and the two routes in the BOLA sweep (tenant A's run neither canceled nor replayed into). Mutation checks: six fail a test. Removing the console's own application check on cancel does not, because the trigger service's cancel also scopes by application; it is kept as a cheap early check.

## Amendment (2026-11-29, Phase 6 slice 3): web scaffold as built
- **Versions:**
  - Next 16.4.6, React 19.3.1, Tailwind 4.3.5, openapi-typescript 7.13.0, openapi-fetch 0.17.0, Vitest 5.1.2, Playwright 1.65.1, Node 26 LTS (`.nvmrc`; `node:26-alpine` pinned by digest).
  - **TypeScript 5.9.3, not 7.0:** openapi-typescript requires TypeScript 5.x.
  - **ESLint 9.39.5, not 10:** some plugins in `eslint-config-next` don't declare ESLint 10 support yet.
  - All versions are pinned exactly in `web/package.json`.
- **`src/proxy.ts`** (Next 16's proxy runs on Node) does four things on every page request:
  - generates the CSP nonce (production policy: no `unsafe-inline`, no `unsafe-eval`; development adds both for fast refresh only);
  - sets `Cache-Control: no-store`;
  - issues the `__Host-nfx_csrf` cookie when absent and forwards the token to rendering in a request header (overriding anything the client sent), because rendering can't set cookies;
  - redirects to `/login?next=…` without a session cookie. Public pages are an explicit list matched exactly or by path prefix, so `/loginx` is not public.
- **Static headers** come from `next.config.ts`: HSTS, `nosniff`, `X-Frame-Options: DENY`, Referrer-Policy, Permissions-Policy, COOP, and no `X-Powered-By`.
- **`src/server/`** is server-only:
  - `api.ts` is the API client: the bearer token from the cookie, `no-store` fetch, and `unwrap` (a 401 redirects to `/login?expired=1`; other failures throw `ApiError` with the API's code and `Retry-After`);
  - `csrf.ts` holds the Origin allowlist and the constant-time double-submit check;
  - `action.ts`'s `guarded()` runs both checks before every server action body.
- **The root layout reads request headers, so every route renders per request.** The build confirms every route is dynamic (`ƒ`) and nothing is prerendered.
- **Typed client:** `web/src/api/schema.d.ts` is generated from `api/openapi.yaml` and committed; `npm run check:api` fails on drift.
- **Image:** `deploy/docker/web.Dockerfile`, multi-stage, standalone server only, running as the `node` user, with a `HEALTHCHECK` on `/healthz`. That route never calls the API, so an API outage doesn't mark console tasks unhealthy. About 300 MiB, mostly the Node base image. The final image has no busybox, so no shell or `wget` (2026-12-19, CVE-2026-124747): health checks here and in the ECS task run `node` directly, and debugging goes through logs, not a shell.
- **Compose and Makefile:** compose's `web` service listens on :3000 with `NOTIFEX_API_URL=http://api:8080` and `CONSOLE_ORIGINS=http://localhost:3000`. New targets: `web-install`, `web-gen`, `web-check`, `web-e2e`, `web-image`.
- **CI:**
  - a `web` job: client drift, ESLint, `tsc`, Vitest, build, `npm audit --audit-level=high`;
  - a `web-e2e` job: the Playwright smoke;
  - the `image` job also builds and Trivy-scans the console image.
- **Tested:**
  - **Vitest (30 tests):** Origin rules (missing, lookalike, scheme, port, `null`, empty allowlist), token rules, the guard (redirect with `next`, public pages, lookalike paths), per-request CSP and its production policy, forwarded headers overriding client values, CSRF cookie attributes and reuse, the API client's bearer token, internal URL and `no-store`, and `unwrap`'s error and 401 handling.
  - **Playwright, against the production build and against the compose container:** security headers, CSRF cookie attributes, every emitted script carrying the response's nonce with no CSP violations, the guard redirect, axe (WCAG 2.2 AA) on the login page, health.
  - **Manual:** an invalid session cookie on `/` reaches the API, gets 401 and lands on `/login?expired=1`.
  - **Mutation checks:** thirteen, each failing a Vitest test: the Origin allowlist, missing Origin, token comparison and missing token, public-path matching, the guard, CSRF token reuse, overriding client headers, `no-store` (proxy and its precedence in the fetch), `frame-ancestors`, the bearer token and the 401 redirect.
- **Open:**
  - **Inline style attributes** (some Radix components set `style`) need `style-src-attr` handling when those components arrive. They will be checked against the CSP then, not loosened ahead of time.

## Amendment (2026-11-29, Phase 6 slice 4): auth as built
- **Pages:** sign in, sign up, verify email, forgot and reset password, the OAuth callback, invitation accept, the tenant list, new tenant, the tenant shell (switcher and section nav), and the account page (profile, sessions with sign-out, linked providers with link and unlink). A tenant the user doesn't belong to renders the console's own 404, as the API does.
- **Client identity is forwarded (new; §1 had missed it).** Because the browser never reaches the API, every API request arrives from the web tier. The API's per-IP limits (login 20/min, credential endpoints 10/min) would then throttle all users together, and sessions would record the server's user agent.
  - **Web side:** the API client forwards the incoming `X-Forwarded-For` chain and `User-Agent` (cut to 256 characters).
  - **API side:** it must trust the web tier as a proxy (`TRUSTED_PROXIES`). Compose trusts its network (`172.16.0.0/12`); in AWS (Phase 8) it is the ALB and web task subnets. gin takes the rightmost address that isn't a trusted proxy, so a client-supplied `X-Forwarded-For` value can't stand in for the real address once the ALB appends it.
  - **Risk if misconfigured:** without the web tier in `TRUSTED_PROXIES`, all users share one limiter bucket. With an overly broad range that includes the internet-facing edge, clients could pick their own address.
- **OAuth state is bound to the browser (new).** The API's `state` is single-use and server-side but not tied to a browser, so a crafted callback link could log a victim into an attacker's account (login CSRF). `startOAuth` stores the state in `__Host-nfx_oauth` (HttpOnly, Secure, SameSite=Lax, 10 minutes), and the callback requires the query's state to match it in constant time before calling the API. Redirect URIs are per provider: `/oauth/callback/<provider>` (`.env.example` updated). `form-action` allows the three providers' sign-in hosts, which matters when JavaScript is off and the browser follows the post-submit redirect.
- **Emailed tokens** are read from the URL fragment in the browser and then removed from the address bar and history. An invitation token waits in the tab's `sessionStorage` while the user signs in or signs up, and is removed when the accept form is submitted.
- **Credential checks:** `unwrap(…, { credentials: true })` makes a 401 from login or re-auth a "wrong password" error instead of the session-expired redirect.
- **`next=`:** accepted only as a same-site relative path (not `//…`, `/\…` or a scheme).
- **Failed forms keep their non-secret fields.** React resets a form after its action, so after an error the email, name and slug come back in the form state and are restored. Passwords and tokens never are.
- **Corrections found while building:**
  - **Sandbox notice:** a first draft said a sandboxed tenant only sends to test recipients. Nothing in trigger or dispatch enforces that, so the notice now says only that the tenant is in sandbox mode.
  - **In-text links are underlined** (axe `link-in-text-block`).
- **CI runs the journeys against the full stack.** The `web-e2e` job starts compose (`docker compose up --build --wait`) and runs the smoke tests and the journeys with `WEB_URL`, dumping the API and web logs on failure. Locally, `make web-e2e` runs the smoke tests (journeys skip without the stack), and `make web-e2e-stack` runs everything against `make dev`.
- **Not yet built: the re-auth prompt.** The `reauth` server action exists; the prompt ships in slice 5 with the first action that needs it (tenant deletion, owner transfer).
- **Tested:**
  - **Playwright, 13 tests against the compose stack with Mailpit:**
    - sign up, verify, create a tenant, sign out (session cookie attributes; the token never in the page; the old token revoked at the API);
    - wrong password stays an error and `next=//evil.test` is ignored;
    - a tampered CSRF token is refused;
    - a password reset signs out another browser;
    - the sessions page shows the other browser's own user agent and can sign it out;
    - an invitee signs up and joins with the invited role;
    - another tenant's page is a 404 and never listed;
    - per-IP limits apply per browser: one browser's 11th forgot-password request is limited while another's goes through, which proves forwarding end to end;
    - axe (WCAG 2.2 AA) on every page above;
    - plus the slice 3 smoke tests.
  - **Vitest (48 tests):** `next=` rules, OAuth state comparison, forwarded headers and the user-agent bound, credential 401s, error mapping (expired form, re-auth, 429 with Retry-After, no leaks of unknown errors, redirects passing through), field echo.
  - **Mutation checks:** ten, each failing a test.
  - **Not covered by tests:** the OAuth round trip against a real or fake identity provider. The callback's state check is covered by unit tests, and a fake-provider journey is left for the sweep (slice 10).

## Amendment (2026-11-29, Phase 6 slice 5): tenant administration as built
- **Pages under `/t/{tenant}`:**
  - **applications:** list and create; detail with rename, environments (add, delete), API keys (create, rotate with a chosen grace period, revoke) and delete;
  - **members:** role changes, removal, leaving the tenant, invitations (send, revoke);
  - **settings:** rename, brand, policy with the 1–7-day retention slider, quiet hours, allowed channels and per-channel rates, and tenant deletion;
  - **audit log:** keyset pages, with before and after shown on demand.
  Controls are hidden by role as a convenience (`atLeast`); the API decides.
- **Not in this slice:** per-application brand and policy overrides, which belong on the application pages with workflows (slice 6).
- **`ActionForm`, one form component for every admin action:**
  - **Submission:** in a transition instead of as a form action, so React doesn't reset the fields.
  - **Re-auth:** when the API answers `reauth_required`, it asks for the password (`POST /v1/auth/reauth`) and re-runs the **same `FormData`**. Re-submitting the reset DOM form would have sent defaults; for a role change, the old role.
  - **Typed confirmation:** destructive actions need it, and the button is genuinely `disabled` until it matches. The server action checks the confirmation again, because a disabled attribute can be removed.
  - **Shown-once secrets:** rendered from the action's own result.
- **Shown-once key after a rotation.** Rotating with no grace revokes the old key at once. Its row then re-renders as revoked, which used to unmount the form holding the replacement key, so the user never saw it. A revoked row now keeps that form mounted with its controls hidden (`resultOnly`).
- **Copy matches the API's rules:**
  - an environment can be deleted once its keys are revoked (revoked keys go with it);
  - an application can be deleted once it has no environments;
  - tenant deletion destroys the encryption key and stops every API key.
  The first draft wrongly said deleting an application also removes its environments and keys.
- **Field ids are unique per instance** (`useId`). Two forms on one page both had `f-name`, so a label pointed at the wrong input, which also broke it for screen readers.
- **Tested:**
  - **Playwright, 18 tests against the compose stack:**
    - **keys:** a key shown once and used against the API, gone after a reload and absent from the page; rotate with no grace (old key 401, new key 200); environment delete refused while a key is active, then allowed after revoking; application delete waiting for the typed key, with the server refusing a wrong value when the button is re-enabled in the page;
    - **members:** an invitation sent from the console and accepted; a viewer seeing no controls and no audit log; promotion to owner asking for the password, then succeeding (the session's re-auth time is aged in Postgres to trigger it); the new owner leaving;
    - **settings:** brand and policy saved and still there after a reload, the API's error shown for an unknown time zone, both changes in the audit log;
    - **tenant deletion:** the typed slug and a fresh password required, then the tenant's API key stops working and its pages are 404;
    - **accessibility:** axe on every admin page;
    - plus the slice 3–4 tests.
  - **Mutation checks, each failing a journey:** the server-side confirmation check, re-running after re-auth, the rotate result surviving the revoke, unique field ids.
  - **A lesson from the mutation run:** a mutation that doesn't compile leaves Docker serving the previous image. The first run of one mutation "survived" for that reason. The script now stops when the build fails.

## Amendment (2026-11-29, Phase 6 slice 6): workflows, templates and previews as built
- **Pages:**
  - per application, Overview, Workflows and Settings tabs;
  - **workflows:** list and create; detail with status (draft → active → archived), channels (add, enable or disable, remove, per-locale templates), payload schema editor (JSON; empty removes it), details and delete;
  - **template editor:** one per channel and locale;
  - **application settings:** the brand and policy overrides deferred from slice 5, with the effective values shown.
- **Template editor:**
  - **Fields per channel** (ADR-012 §3): email and Outlook subject, HTML and text (email also "no layout"); SMS text; Slack text and blocks; webhook body; push title, body and data; WhatsApp template name, language and parameters.
  - **Live preview:** debounced (400 ms) through the API's preview endpoint, with warnings (for example paths the payload schema doesn't define), the rendered SMS encoding and segments, and JSON outputs. The sample payload starts from the payload schema's properties.
  - **Stale previews:** previews can finish out of order, so each carries a sequence number and only the latest result is shown. An end-to-end test had intermittently caught an older render replacing a newer one.
- **SMS counter:** a port of the API's `render.SMSSegments` (GSM-7 160/153, UCS-2 70/67, escape sequences and surrogate pairs never split), unit-tested against the same cases as the Go tests. It counts the template as typed; the preview's count, on rendered text, is authoritative.
- **Email preview, changed from §7.** A `srcdoc` iframe inherits the console's CSP, which blocks the inline styles and remote logos real emails use, and loosening the console's CSP for everything would weaken it. Instead:
  - the editor posts its fields through a hidden form into an iframe with `sandbox=""` (no scripts, opaque origin);
  - `POST /preview/email` runs the same CSRF checks as every mutation, asks the API to render, and returns the sanitized HTML under its own policy: `default-src 'none'; style-src 'unsafe-inline'; img-src https: data:; font-src https: data:; base-uri 'none'; form-action 'none'; frame-ancestors 'self'; sandbox`, with `X-Frame-Options: SAMEORIGIN` for this path only;
  - the preview HTML never enters the console's document, and the console's CSP is unchanged.
- **Form patterns:** browsers compile `pattern` attributes in Unicode-sets (`v`) mode, where an unescaped trailing `-` in a character class is invalid. The pattern is then silently ignored and validates nothing. The tenant slug and application key patterns were invalid; they now escape it, and a unit test compiles every `pattern` in the source in `v` mode.
- **Contract details met while building:**
  - in `PolicyOverrideInput`, null and omitted both mean "inherit", so an application can override quiet hours with its own window but can't switch them off;
  - the generated types type free-form JSON (payload schema, Slack blocks, push data, sample payload) as `Record<string, never>`, so those values are passed with a cast;
  - `ActionCreate.enabled` is sent explicitly, because a field with a default is generated as required.
- **Copy matches behaviour:**
  - only active workflows accept triggers (`workflow_not_active`);
  - a deleted workflow's triggers fail with `workflow_not_found`;
  - a deleted locale falls back to the base language, then the brand default, then `template_missing`.
- **Tested:**
  - **Playwright, 22 tests against the compose stack, stable over three runs:**
    - a workflow built entirely in the console: invalid schema refused, schema saved, SMS template with the live counter (UCS-2 because of ₹) and the rendered preview, an undefined-path warning, save; a trigger refused while draft (`409 workflow_not_active`) and accepted after activating (202, SMS notification);
    - the email preview's frame response has its own CSP with no script source and `sandbox`, the rendered HTML has the content but no `<script>` or `onerror`, no dialog ever opens, the iframe is sandboxed, and a forged POST to the frame route is refused;
    - application brand and policy overrides saved, shown as effective, and removed;
    - axe on the workflow pages and the template editor (the sandboxed frame is excluded: nothing, not even Playwright, can run scripts in it);
    - plus the slice 3–5 tests.
  - **Vitest (74 tests):** the SMS counter's parity cases, and every form pattern compiled in `v` mode.
  - **Mutation checks:** seven, each failing a test: extension characters, multipart sizes, surrogate-pair width and segment splitting in the counter; the frame CSP's `sandbox`, the frame route's CSRF check and the iframe's sandbox attribute.

## Amendment (2026-11-29, Phase 6 slice 7): channel credentials as built
- **Pages:**
  - **list:** channel, provider and mode, scope by name, secret hint, status; developers and up see it (`credentials.view_metadata`);
  - **add credential** (admin, owner): choose a provider from the catalog grouped by channel, then a form generated from `/channel-providers`;
  - **detail:** settings, enable or disable, rotate, and delete with a typed name;
  - **resolution view:** which credential a channel would use in an application environment, and at what level.
- **Forms come from the catalog.** Config fields are typed inputs: `string` → text, `integer` → number, `enum` → select. Secret fields are write-only: password inputs, or a multi-line box for service-account JSON and PEM keys, never given a value. Server actions re-read the catalog to type and check each field instead of trusting the form.
- **Scope:** "One environment" carries its application (`app|env`) so the pair can't mismatch. The resolution view derives the application from the chosen environment.
- **Secrets never come back.** On a failed submit only the name and config fields are echoed; secrets are not, in the page or in the server action's response (tested on the network response, because echoed values don't always reach the DOM). A generated webhook signing secret is shown once, via the shown-once panel, whose value is now labelled "Secret value" for both API keys and signing secrets.
- **Copy matches ADR-013 and the code:**
  - a disabled credential is skipped by resolution;
  - deleting one makes already-accepted notifications that reference it fail at dispatch, so disabling is the reversible option (ADR-013 §7);
  - credentials scoped to an application or environment block deleting it, now stated on the application page too, correcting slice 5's copy;
  - webhook deliveries are signed in a `webhook-signature` header over `webhook-id`, `webhook-timestamp` and the body. A first draft named a non-existent header.
- **Tested:**
  - **Playwright, 27 tests against the compose stack, stable over two runs:**
    - **write-only BYO secret:** a Slack webhook secret appears in no page (detail, list, after a reload, audit log) and not in the API's list, only its last 4 characters; rotation updates the hint and clears the field; disable, enable, delete;
    - **generated secret:** a webhook signing secret is shown once and is absent afterwards;
    - **resolution:** a tenant-level credential, then an environment-level one winning, then "no usable credential" for push;
    - **failed submit:** the name is kept and the secret is in neither the page nor the action response;
    - **accessibility:** axe on the list, the provider picker, the SMTP and FCM forms and a detail page;
    - plus the slice 3–6 tests.
  - **Mutation checks:** three, each failing a journey: echoing secrets on error, environment-scope parsing, and the resolution view's application lookup.

## Amendment (2026-11-29, Phase 6 slice 8): runs and timelines as built
- **Pages, under each application's new Runs tab:**
  - **runs explorer:** filters for environment, workflow, status and a UTC time range; keyset pages; each run's notification counts;
  - **run detail:** status, schedule, settle time, counts, notifications with their errors, and Cancel for developers and up while the run is unsettled;
  - **notification page:** the masked recipient and reference, attempts, last error, the replay link either way, whether the payload is retained or erased, the event timeline with its redacted detail, and Replay for developers and up when the status allows it (failed, expired, sent_unconfirmed; the last carries the "may be delivered twice" warning).
  The payload and rendered content are never shown (ADR-016 §7).
- **Live updates by polling (§6):** `AutoRefresh` calls `router.refresh()` every 5 seconds while a run is unsettled or a notification is still in flight, only while the tab is visible, and stops once it settles.
- **Cancel and replay** use the slice 2 console endpoints. Replay goes to the new notification, which links back to the original. Cancelling settles the run, so the page re-renders with the outcome (the canceled counts) instead of a message.
- **Tested:**
  - **Playwright, 31 tests against the compose stack, stable over three runs:**
    - **mixed trigger, against real dispatch (mock vendors):** found with the filters (and absent under another status); the run page polling until the good notification is sent; the failed one showing `recipient_missing` and its rejection in the timeline; the raw address and payload absent from the page; no Replay on a sent notification; replay from the console creating a linked notification; the run-status job settling the run as partially failed, after which polling stops;
    - a scheduled run canceled from the console;
    - a viewer seeing runs without Cancel or Replay;
    - axe on the three pages;
    - plus the slice 3–7 tests.
  - **Mutation checks:** turning auto-refresh off and showing Replay for any status each fail the run journey.
  - **One race fixed in the test:** navigating right after "Accept invitation" could interrupt the accept action; the test now waits for it to land.

## Amendment (2026-11-29, Phase 6 slice 9): dashboards as built
- **Pages:**
  - **Metrics** (application tab): one measure at a time on one axis (accepted, sent or delivered, failed, failure rate, dispatch p95), optionally split by workflow, channel or environment, over 24 hours or 7 days (hourly) or 30 or 90 days (daily), with environment, workflow and channel filters in one row above the chart. Stat tiles give the window's totals, its failure rate and the worst bucket's p95.
  - **Failures** (application tab): the top error codes from the daily error rollup as a bar list; a code lists its failed notifications (keyset pages) linking to each notification page.
  - **Alerts** (application tab): rules with their state, last value and last firing; create, edit and delete for admins and owners (delete needs the rule's name typed).
  - **Usage** (tenant nav, admin and owner only; the API answers 403 to others): billable notifications per day, a breakdown by channel, credential mode and billing basis, and today's platform SMS against the daily limit.
- **Charts (§6):** hand-rolled SVG in `components/charts.tsx`, no library.
  - Palette: eight categorical slots validated against the panel surface (`#121821`) for lightness band, chroma, colour-blind separation and contrast, as `--series-1..8` in `globals.css`. Series take slots in a fixed order; a ninth group folds into "Other" for counts, and for rates and latency (which can't be added) the smallest groups are dropped and the page says how many.
  - Marks: 2px lines, 8px end-dots ringed with the surface, hairline grid, columns at most 24px wide with 4px rounded tops. A legend for two or more series and direct end labels when four or fewer fit.
  - Interaction: a crosshair tooltip listing every series, driven by the pointer or by the arrow keys on the focused chart and announced through a live region; every chart has a table view (a focusable scroll region).
  - The viewBox follows the measured width so text stays at 11px. Colours come from literal Tailwind classes, since the CSP blocks inline style attributes; the tooltip is positioned through the CSSOM, which the CSP allows.
- **Data handling:** the API returns only buckets with data, so the page builds the bucket list itself and fills gaps: zero for counts, a gap for the failure rate and latency (no samples). The failure rate is failed ÷ accepted, the same formula the alert evaluator uses; accept-time rejections count in both.
- **Alert rules:** the form takes a failure-rate threshold in percent and sends a fraction; the metric can't be changed after creation (the contract has no field for it). The form states the limitations as built in Phase 5: the rule's workflow runs in prod (else staging, else dev) with one address-less recipient, so webhook or channel-style Slack/Teams actions deliver and email or SMS actions fail as `recipient_missing`; windows widen to whole hours.
- **Copy checked against the backend:** rollups and alert evaluation run every 5 minutes in the same scheduler tick; error codes count whole UTC days (the notification list uses the exact window); dispatch latency runs from accept to the vendor taking the message, so scheduled and quiet-hours delays count; past the platform SMS limit only platform SMS notifications are refused (`platform_sms_daily_limit`), and BYO SMS isn't limited.
- **Tested:**
  - **Playwright, 33 tests against the compose stack:**
    - **empty dashboards and rule CRUD:** empty states on metrics and failures; owners reach usage from the tenant nav; a 0% threshold is refused with the percent message; the threshold unit follows the metric; create, edit (threshold and channel filter) and typed-confirmation delete;
    - **real traffic:** three runs, each with one good and one address-less recipient, waited through a rollup tick. Then: the tiles read 6 accepted, 3 failed and 50%; the chart's tooltip reads the bucket from the keyboard; the table view holds the values; the split-by-channel failure-rate view; the `recipient_missing` drill-down down to a notification page; the rule firing at 50% and its run appearing with source `alert`. The alert's own run fails as `recipient_missing` too, which shows the address-less limitation as built;
    - axe on all four pages (it caught the table view's scroll region not being focusable, now fixed);
    - plus the slice 3–8 tests.
  - **Vitest:** bucket filling, measures, folding into "Other", number formatting, windows and labels, and threshold conversion (125 tests in all).
  - **Mutation checks:** ten unit mutations (gap versus zero, rate denominator, the "Other" slot, bucket bounds, percent conversion, prototype keys in the range lookup, among others) and five E2E mutations (usage nav for the wrong roles, unconverted threshold on create, channel filter dropped on edit, the failure-rate tile formula, arrow keys not moving the crosshair). All fifteen fail a test.

## Amendment (2026-11-29, Phase 6 slice 10): sweep as built
- **Golden path** (`e2e/golden.spec.ts`), all in the console except the trigger, which is a backend's call by design: sign up, verify, tenant, application, prod environment, API key shown once, workflow with an email template, activate, trigger with that key, the run and the delivered notification (masked recipient, no payload in the page), and every setup step in the audit log (`application.create`, `environment.create`, `api_key.create`, `workflow.create`, `action.create`, `template.put`, `workflow.update`).
- **Role journeys** (`e2e/roles.spec.ts`): a viewer, a developer and an admin in one tenant, each checked against the docs/03 matrix. Viewers get no usage, credentials or setting changes, no new applications, keys, workflows or alert rules, but do read metrics and failures. Developers get credential metadata without adding credentials, non-prod keys, workflows, and no usage or alert forms. Admins get usage, alert rules, credentials and invitations. Hiding controls stays cosmetic: the API authorizes every call and is tested per capability.
- **OAuth, the console's half** (`e2e/oauth.spec.ts`). Compose enables GitHub with a placeholder client (`${OAUTH_GITHUB_CLIENT_ID:-e2e-placeholder}`, so a real client in `.env` wins). Starting a flow only builds the provider URL in the API, so it is network-free; the test intercepts the redirect and answers it locally. Checked:
  - the URL carries the client id, the exact redirect URI, PKCE S256 and a state matching the `__Host-nfx_oauth` cookie (HttpOnly, Secure, Lax, ≤ 10 minutes), fresh on every start;
  - a callback with a state this browser didn't start (login CSRF), a wrong state or no code is refused, sets no session and never reaches the API (counted in the API's access log); any callback clears the binding; a provider decline and a disabled provider show their own messages (`state_mismatch` and `denied` now have specific copy).
  - **Not covered:** the code exchange, which would call the real provider; it is covered by the API's fake-IdP tests and left for a staging smoke test. For the same reason the callback's state check isn't mutation-tested end to end (a mutant would reach GitHub); its unit tests cover it.
- **Cross-user caching:** the cross-tenant test also requests the page as client navigation does (`RSC: 1`) right after the owner rendered it. Next streams a not-found to client navigation as a 200 carrying `NEXT_HTTP_ERROR_FALLBACK;404`; the test checks that payload is `no-store` and holds none of the tenant's data (it echoes only the requested path).
- **Lighthouse** (`e2e/lighthouse.spec.ts`, `lighthouse` 13.6.0 pinned as a dev dependency). The desktop preset runs on the login page and, through a browser profile holding the test user's session cookie, on the runs and metrics pages. Floors are performance 0.9, accessibility 0.95 and best practices 0.9; every page scored 1.00 in all three. It runs as its own Playwright project after the journeys: run in parallel, its Chrome starved the journeys enough to fail two template-editor tests, and that load would also skew its own scores.
- **Client bundle gate** (`npm run check:bundle`, in `make web-check` and the CI `web` job, after the build):
  - **Budget:** gzipped client JS may grow at most about 10% over the recorded baseline (214 KB total, 71 KB largest chunk; charter §6). Raising the baseline is a deliberate edit.
  - **Leak scan:** fails if a client chunk contains server configuration names, the API's address, the `Authorization`/`Bearer` header or the HttpOnly cookie names.
- **Docs:** a console runbook (`docs/runbooks/console.md`: configuration, health, deploy and rollback, symptoms); the threat model's B2 rows marked built; the roadmap's Phase 6 status and hand-offs.
- **Not done, handed on:** receipt onboarding in the console (SNS `SignatureVersion=2`, the Graph application access policy command; threat model R15, R16) wasn't among the approved slices and moves to the integrations phase with the platform Slack/Outlook install flows.
- **Tested:** Playwright, 38 tests against the compose stack (smoke, journeys, axe and Lighthouse), all passing in one run. Six mutation checks, each failing a test: start not binding the state, the callback keeping the binding, "Add credential" offered to developers, alert forms offered to developers, console pages made cacheable, and a server-only string planted in a client component (caught by the leak scan).

## Amendment (2026-12-17): visual redesign, "neon arcade"
Replaces the "dark ops-console aesthetic" in CLAUDE.md's locked decisions. Approved by Shobhit, who picked direction A of three mockups (A neon arcade, B sticker quest, C calm pop).

### Context
The Phase 6 console worked but read as a dense, grey ops tool. The goal is a simpler, friendlier, lightly gamified console that newer developers enjoy, without giving up what an ops tool owes its users: true numbers and failures in plain sight.

### Decision
- **Look:** dark first, deep violet surfaces with lime as the primary accent and pink as the secondary. Rounded, chunky cards and pill badges, icons beside nav labels, friendlier copy. A light theme ships too.
- **Themes:** light and dark from one set of CSS variables. The default follows the OS (`prefers-color-scheme`). A toggle stores `nfx_theme` (`light`, `dark` or `system`; not HttpOnly, holds no secret) and the root layout reads it, so there's no flash and no inline script (the CSP is unchanged).
- **Gamification, honest by rule:**
  - **Setup quests** on the tenant overview, each derived from real API state: an application, an environment, an API key, an active workflow, a delivered notification, a second member. Nothing is stored, granted or invented by the console.
  - **Level and XP bar:** the share of quests done. No points that mean nothing.
  - **Delivery streak:** consecutive UTC days, ending today or yesterday, with at least one sent or delivered notification, from the metrics rollups.
  - **Unknowns stay unknown:** a quest the caller's role can't check (for example API keys for a viewer) shows as "can't check with your role", never as done or not done.
  - **Failures stay loud:** failed counts sit next to delivered ones in the danger colour and link to the failures page. Failures, DLQ, errors and alerts are never softened, hidden or turned into a game.
- **Unchanged:** the API contract and generated types, the BFF boundary (§1), sessions and CSRF (§2), the permissions matrix, chart method (§6, with a light-mode series palette added), WCAG 2.2 AA, and loading, empty and error states on every view. Status is shown by text and icon, never colour alone.

### Consequences
- Every page restyles through the shared tokens and components; accessible names and copy stay stable, so e2e selectors change only where markup did.
- The tenant overview makes a few more API reads (applications, and per application its environments, keys, workflows and 30-day metrics), capped at the first 10 applications (four reads each). With more, a fact not found in those 10 shows as "not found in the applications checked", and the page says the numbers cover the first 10.

### Alternatives considered
- **B, sticker quest:** light-first, thick outlines. Distinctive, but its dark mode would be a second design.
- **C, calm pop:** minimal, one action per screen. Simplest, but too little of the playful feel asked for.

## Amendment (2026-12-19): guided setup and plain words
Approved by Shobhit after testing the redesign: it was still too complex and didn't explain itself.

### Context
Customers come to Notifex so their own code can send notifications through one endpoint. The console never showed that endpoint. Reaching a first message took seven objects over several pages, named in our vocabulary, with rare options beside essential ones.

### Decision
- **Guided setup:** until a first message is delivered, the home page for developers and above is three steps: choose what to send, write the message, send it from your code. Each step's state is read from the API; nothing is stored. The first step makes the app, its `dev` environment, the notification and its first channel with the existing API calls, each authorized and audited as usual. A failure part way keeps what was made, and the guide continues from there. A channel with no usable provider says so. A failed request is shown as failed and links to its reason.
- **Send from your code:** the guide and every notification page show curl, Node.js, Python and Go requests for that notification: its key, an address for each enabled channel, and the values its messages use (or its schema asks for). They use plain HTTP until the SDKs are published. They read the API key from the environment; a key is never put into an example.
- **Public API address:** examples need the address customers call. `CONSOLE_PUBLIC_API_URL` holds it, separate from `NOTIFEX_API_URL`, which stays private (§1). Unset, the examples show a placeholder and say so.
- **Words on screen:** tenant → workspace, workflow → notification, run → request (under Activity), one notification of a run → message, channel credential → provider, application → app, locale → language. The API, URLs, SDKs, error codes and audit actions keep their names.
- **Advanced:** payload schema, Terraform access, key scopes, rename and delete sit behind a disclosure. Failures, errors and alerts never do.
- **Optional keys:** app and notification keys and the workspace slug are made from the name when left blank. Creating an app also adds `dev`.

### Consequences
- Error messages written by the API still say "tenant" and "workflow".
- The guide adds up to seven API reads to the home page while setup is unfinished, and checks for the first request every 5 seconds.
- There is no "send test" button: the console has no trigger endpoint, and adding one changes the dispatch path. It needs its own decision.
