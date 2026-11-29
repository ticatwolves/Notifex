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
- **Image:** `deploy/docker/web.Dockerfile`, multi-stage, standalone server only, running as the `node` user, with a `HEALTHCHECK` on `/healthz`. That route never calls the API, so an API outage doesn't mark console tasks unhealthy. About 300 MiB, mostly the Node base image.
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
