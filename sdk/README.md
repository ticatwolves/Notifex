# Notifex clients

Trigger workflows and follow their runs from your code or your infrastructure (ADR-018). All clients use the data-plane API with an API key, and none of them configure Notifex: workflows, templates, channels, credentials and policy live in the console.

| Client | Install (not published yet) | Quickstart |
|---|---|---|
| Go | `replace github.com/ticatwolves/notifex/sdk/go => <repo>/sdk/go` | [sdk/go](go/README.md) |
| Node.js / TypeScript | `npm install <repo>/sdk/node` (after `npm run build` there) | [sdk/node](node/README.md) |
| Python (sync and async) | `uv add <repo>/sdk/python` | [sdk/python](python/README.md) |
| Terraform | build and use `dev_overrides` | [terraform-provider-notifex](../terraform-provider-notifex/README.md) |

## What every client does the same way

- **Keys and base URL.** `NOTIFEX_API_KEY` and `NOTIFEX_API_URL` by default. The base URL must be https, except localhost. There is no default URL yet.
- **A trigger is accepted as a run;** each notification (one per channel and recipient) is decided on its own, so check the rejected ones (no address, channel not allowed, no template, no credential, daily SMS limit).
- **Idempotency.** Every trigger carries an `Idempotency-Key`, generated when you give none and reused on every retry, so a retried trigger never runs twice (keys are kept 24 hours). The Terraform action derives its key from the trigger itself.
- **Retries.** `429`, `503`, other `5xx` and network errors, up to 3 attempts with jittered backoff. A `Retry-After` up to 30 s is waited out; a longer one is returned to you. Other `4xx` are never retried. Replay has no idempotency key, so it is retried only when the request provably wasn't processed.
- **Typed errors** with the HTTP status, a stable `code` and the request id to quote to support.
- **Safety.** The key never appears in logs, errors or a printed client; redirects aren't followed; recipients come back masked, and payloads and rendered content never come back.
- **Labelled runs.** Each client names itself (`Notifex-Client`), so the console shows which one triggered a run (`sdk:go`, `sdk:node`, `sdk:python`, `terraform`). The label grants nothing.

## Keys and what they reach

| Key kind (chosen when creating the key) | Reaches |
|---|---|
| Backend service (default) | every workflow of its application and environment |
| Terraform | only workflows exposed to Terraform in the console; can't cancel or replay |

Scopes narrow a key further: reads need `read`, trigger, cancel and replay need `trigger`.

## Tests

Each client has unit tests, a contract test that validates every request and response against [api/openapi.yaml](../api/openapi.yaml), and an integration test against the local stack. [`parity-test.sh`](parity-test.sh) (`make clients-parity`) sends the same trigger through plain REST, each SDK and the Terraform action and checks the runs are equivalent.
