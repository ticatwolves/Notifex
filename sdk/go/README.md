# Notifex Go SDK

Trigger Notifex workflows from Go and follow their runs. Standard library only; Go 1.25 or later.

> Not published yet. Until then, use it from this repository (`replace github.com/ticatwolves/notifex/sdk/go => <path>/sdk/go`).

## Quickstart

```go
import notifex "github.com/ticatwolves/notifex/sdk/go"

client, err := notifex.New(
	notifex.WithBaseURL("https://api.example.com"), // or $NOTIFEX_API_URL
	notifex.WithAPIKey(os.Getenv("NOTIFEX_API_KEY")), // or $NOTIFEX_API_KEY
)
if err != nil {
	log.Fatal(err)
}

res, err := client.Trigger(ctx, notifex.TriggerInput{
	Workflow:   "order_shipped",
	Recipients: []notifex.Recipient{{ID: "user_42", Email: "a@example.com", Phone: "+919876543210"}},
	Payload:    map[string]any{"order_id": "A123"},
})
if err != nil {
	log.Fatal(err)
}
log.Printf("run %s (idempotency key %s)", res.RunID, res.IdempotencyKey)
for _, n := range res.Rejected() {
	log.Printf("%s to %s not sent: %s", n.Channel, n.RecipientRef, n.Error.Code)
}
```

There is no default base URL yet: set `WithBaseURL` or `NOTIFEX_API_URL`.

## What a trigger returns

A valid trigger is always accepted as a run. Each notification (one per channel and recipient) is decided on its own, so a notification can be rejected while the others go out: no address for the channel (`recipient_missing`), a channel the policy doesn't allow, no template for the locale, no credential, or the daily platform SMS limit (`Error.RetryAt` says when it resets). `Rejected()` lists them.

## Errors

Every error the API returns is an `*notifex.Error`:

```go
var apiErr *notifex.Error
if errors.As(err, &apiErr) {
	switch apiErr.Code {
	case notifex.CodeWorkflowNotFound, notifex.CodeWorkflowNotActive:
		// fix the workflow key or activate it in the console
	case notifex.CodeRateLimited:
		// apiErr.RetryAfter says how long to wait
	}
	log.Printf("request id %s", apiErr.RequestID) // quote it to support
}
```

Input the client can check itself (no workflow, no recipients, an empty id) fails with `notifex.ErrInput` before any request.

## Retries and idempotency

- `Trigger` always sends an `Idempotency-Key` (a UUIDv7 unless you set `IdempotencyKey`) and reuses it on every retry, so a retried trigger never runs twice. The API keeps keys for 24 hours; reusing a key with a different request is `idempotency_conflict`.
- Retried: `429`, `503`, other `5xx` and network errors, up to 3 attempts with jittered backoff (200 ms base, 5 s cap). A `Retry-After` up to 30 s is waited out; a longer one is returned to you. Other `4xx` are never retried.
- `ReplayNotification` has no idempotency key, so it is retried only when the request provably wasn't processed (`429`, or a connection that never opened). After a timeout, check the run with `GetRun` before replaying again.
- Bound a whole call, retries included, with the context. `WithRetry` changes the policy; `WithRetry(notifex.RetryPolicy{MaxAttempts: 1})` turns retries off.

## Operations

| Method | API |
|---|---|
| `WhoAmI` | `GET /v1/whoami`: the key's tenant, application and environment |
| `Trigger` | `POST /v1/trigger` |
| `GetWorkflow` | `GET /v1/workflows/{key}`: status, payload schema, channels |
| `ListRuns` | `GET /v1/runs`: newest first; page with `After: page.NextCursor` |
| `GetRun`, `CancelRun` | `GET /v1/runs/{id}`, `POST /v1/runs/{id}/cancel` |
| `GetNotification`, `ReplayNotification` | `GET /v1/notifications/{id}`, `POST /v1/notifications/{id}/replay` |

Reads need the key's `read` scope (`WhoAmI` needs none); trigger, cancel and replay need `trigger`. A Terraform key (ADR-018) reaches only workflows exposed to Terraform and can't cancel or replay.

## Safety

- The base URL must be `https`, except `localhost`, `127.0.0.1` and `[::1]`. Redirects aren't followed (the default HTTP client stops at the first one, which comes back as an `*Error`), so the key is never sent on to another URL.
- The API key never appears in errors, logs or a printed `Client`.
- Recipients come back masked; payloads and rendered content are never returned.
- The SDK has no dependencies beyond the standard library, so its security fixes come with your Go: build with a current patch release of a supported Go version (for example, Go 1.27.5 or later fixes GO-2026-7052 in HTTP/2).

## Development

- `make sdk-go-gen` regenerates the wire types (`internal/wire`) from `api/openapi.yaml`.
- `make sdk-go-check`: drift, vet, lint, race tests, and the contract test (`contract/`, its own module so the OpenAPI validator never becomes an SDK dependency).
- `make sdk-go-integration` runs every operation against the local stack (`make dev`).
