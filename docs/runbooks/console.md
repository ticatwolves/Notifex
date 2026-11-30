# Runbook: web console

The console (`web/`, image `notifex-web`) is a stateless Next.js BFF (ADR-017). Browsers talk only to it; it calls the API server-side with the user's session as a bearer token. It holds no secrets and no data, so any task can be replaced at any time.

## Configuration

| Where | Setting | Value | If wrong |
|---|---|---|---|
| web | `NOTIFEX_API_URL` | The API's internal URL (never public) | Every page errors; the process still reports healthy |
| web | `CONSOLE_ORIGINS` | The console's public origin(s), exact, comma-separated; the first is used for OAuth redirect URIs | Every form says "This form expired" (CSRF Origin check) |
| web | `CONSOLE_OAUTH_PROVIDERS` | `google,github,microsoft` (any subset) | Buttons missing, or "That sign-in provider isn't enabled" |
| api | `TRUSTED_PROXIES` | Exactly the ALB and web task subnets | See "Everyone is rate-limited" and "Spoofed client addresses" |
| api | `OAUTH_<PROVIDER>_CLIENT_ID` / `_SECRET` | From the provider app (Secrets Manager) | Provider not offered by the API |
| api | `OAUTH_REDIRECT_URIS` | `<console origin>/oauth/callback/<provider>`, one per provider, exact | Provider refuses the redirect, or the API refuses to start (`validation_failed`, "redirect_uri is not allowed"; the login page shows the generic provider error) |
| api | `CONSOLE_BASE_URL` | The console's public origin | Links in verification, reset and invitation emails point elsewhere |

The console must be served over HTTPS (localhost excepted): its cookies are `__Host-` cookies, which browsers drop without `Secure`.

## Health and deploys
- **Health:** `GET /healthz` answers `{"status":"ok"}` while the process is up. It never calls the API, so an API outage doesn't take console tasks out of service; check the API's own health for that.
- **Deploy:** roll the image like any stateless service. Nothing to migrate.
- **Rollback:** redeploy the previous image. Sessions are API-side, so users stay signed in across deploys and rollbacks.
- **Before deploying a release** whose client bundle grew, `npm run check:bundle` must pass (the CI `web` job runs it). Raising the baseline is a deliberate change in `scripts/bundle-check.mjs`.

## Symptoms

| Symptom | Likely cause | Check, then fix |
|---|---|---|
| Every form says "This form expired. Reload the page and try again." | The request's `Origin` isn't in `CONSOLE_ORIGINS` (e.g. a new hostname), or the CSRF cookie is missing (HTTP instead of HTTPS) | Compare the browser's origin with `CONSOLE_ORIGINS`; serve over HTTPS |
| Everyone hits "Too many requests" on sign-in or reset at once | The API doesn't trust the web tier, so all users share one per-IP bucket | `TRUSTED_PROXIES` must include the web task subnets |
| Spoofed client addresses (a user picks their IP via `X-Forwarded-For`) | `TRUSTED_PROXIES` is wider than the ALB and web subnets | Narrow it to exactly those |
| Session list shows the server, not the user's browser | Same as above: forwarded headers aren't trusted | `TRUSTED_PROXIES` |
| OAuth sign-in ends with "That sign-in didn't start in this browser, or it expired" for everyone | The `__Host-nfx_oauth` cookie isn't kept: not HTTPS, or the flow took over 10 minutes | Serve over HTTPS; for one user, retrying is the fix |
| OAuth sign-in fails at the provider with a redirect error | `OAUTH_REDIRECT_URIS` (API) or the provider app doesn't list `<CONSOLE_ORIGINS[0]>/oauth/callback/<provider>` exactly | Make all three agree |
| Users are sent to sign-in unexpectedly | Sessions expire after 12 h idle or 7 days absolute, or were revoked (password reset, sign-out elsewhere) | Expected; the login page says "Your session ended. Sign in again." |
| Dashboards are empty or behind | Rollups run every 5 minutes in the scheduler; the latest hour can lag | Scheduler healthy and leader; `rollup` errors in its logs |
| Alert rules never change state | `ALERTS_ENABLED` is off, or the scheduler lacks `RECIPIENT_HASH_KEY` and the key provider | Scheduler config (Phase 8 task role and secrets) |
| An alert fires but its email or SMS action fails as `recipient_missing` | As built: alert runs have one recipient without an address | Use webhook or channel-style Slack/Teams actions for alert workflows |
| A page shows "Not found" for a tenant the user should see | The user isn't a member (the API answers 404 to non-members) | Members page, as an admin of that tenant |

## What the console never does
- Call the API from the browser, or expose the API's address to it.
- Cache tenant data: every API call is `no-store` and every response is `Cache-Control: no-store`.
- Show stored secrets: API keys and generated signing secrets appear once, in the action's result; BYO credential secrets are write-only.
- Log request bodies, tokens or recipients.
