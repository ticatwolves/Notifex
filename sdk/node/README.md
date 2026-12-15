# Notifex Node.js SDK

Trigger Notifex workflows from Node.js and follow their runs. No runtime dependencies; Node 22 or later; ESM and CommonJS; types included.

> Not published yet (`"private": true`; the package name `@notifex/sdk` is a placeholder). Until then, install it from this repository: `npm install <path>/sdk/node` after `npm run build` there.

## Quickstart

```ts
import { Notifex } from "@notifex/sdk"; // or: const { Notifex } = require("@notifex/sdk");

const notifex = new Notifex({
  baseUrl: "https://api.example.com", // or NOTIFEX_API_URL
  apiKey: process.env.NOTIFEX_API_KEY, // or NOTIFEX_API_KEY
});

const res = await notifex.trigger({
  workflow: "order_shipped",
  recipients: [{ id: "user_42", email: "a@example.com", phone: "+919876543210" }],
  payload: { order_id: "A123" },
});
console.log(`run ${res.runId} (idempotency key ${res.idempotencyKey})`);
for (const n of res.rejected()) console.log(`${n.channel} to ${n.recipientRef} not sent: ${n.error?.code}`);
```

There is no default base URL yet: set `baseUrl` or `NOTIFEX_API_URL`.

## What a trigger returns

A valid trigger is always accepted as a run. Each notification (one per channel and recipient) is decided on its own, so one can be rejected while the others go out: no address for the channel (`recipient_missing`), a channel the policy doesn't allow, no template for the locale, no credential, or the daily platform SMS limit (`error.retryAt` says when it resets). `rejected()` lists them.

## Errors

```ts
import { ErrorCodes, NotifexError } from "@notifex/sdk";

try {
  await notifex.trigger(input);
} catch (e) {
  if (e instanceof NotifexError) {
    if (e.code === ErrorCodes.workflowNotActive) { /* activate it in the console */ }
    console.log(e.status, e.code, e.requestId, e.retryAfterMs); // quote requestId to support
  }
  throw e;
}
```

- `NotifexError`: an error answer from the API (`status`, `code`, `message`, `requestId`, `retryAfterMs`, `retryAt`, `details`).
- `NotifexNetworkError`: no answer (network failure, timeout, or your `signal` aborted); `cause` holds the original error.
- `NotifexConfigError`: a missing or unsafe setting, or input caught before any request (no workflow, no recipients, an empty id).

## Retries and idempotency

- `trigger` always sends an `Idempotency-Key` (a UUIDv7 unless you pass `idempotencyKey`) and reuses it on every retry, so a retried trigger never runs twice. The API keeps keys for 24 hours; reusing one with a different request is `idempotency_conflict`.
- Retried: `429`, `503`, other `5xx` and network errors, up to 3 attempts with jittered backoff (200 ms base, 5 s cap). A `Retry-After` up to 30 s is waited out; a longer one is thrown. Other `4xx` are never retried.
- `replayNotification` has no idempotency key, so it is retried only when the request provably wasn't processed (`429`, or a connection that never opened). After a timeout, check the run with `getRun` before replaying again.
- Each attempt times out after `timeoutMs` (default 30 s). Pass `{ signal }` to bound or cancel a whole call, retries included. `retry: { maxAttempts: 1 }` turns retries off.

## Operations

| Method | API |
|---|---|
| `whoami()` | `GET /v1/whoami`: the key's tenant, application and environment |
| `trigger(input)` | `POST /v1/trigger` |
| `getWorkflow(key)` | `GET /v1/workflows/{key}`: status, payload schema, channels |
| `listRuns(params)` | `GET /v1/runs`: newest first; page with `after: page.nextCursor` |
| `getRun(id)`, `cancelRun(id)` | `GET /v1/runs/{id}`, `POST /v1/runs/{id}/cancel` |
| `getNotification(id)`, `replayNotification(id)` | `GET /v1/notifications/{id}`, `POST /v1/notifications/{id}/replay` |

Reads need the key's `read` scope (`whoami` needs none); trigger, cancel and replay need `trigger`. A Terraform key reaches only workflows exposed to Terraform and can't cancel or replay.

## Safety

- The base URL must be `https`, except `localhost`, `127.0.0.1` and `[::1]`. Redirects are refused, so the key is never sent on to another URL.
- The API key never appears in errors, `console.log`, `util.inspect` or `JSON.stringify` of the client.
- Recipients come back masked; payloads and rendered content are never returned.

## Development

- `npm run gen` regenerates `src/generated/schema.d.ts` from `api/openapi.yaml`; `make sdk-node-check` checks it is current, typechecks, tests (unit and contract), builds both formats and runs `npm audit`.
- `make sdk-node-integration` runs every operation against the local stack (`make dev`).
