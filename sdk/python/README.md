# Notifex Python SDK

Trigger Notifex workflows from Python and follow their runs. Sync and async clients; typed (`py.typed`); Python 3.10 or later; one dependency (`httpx`).

> Not published yet (the `Private :: Do Not Upload` classifier makes PyPI refuse it; the name `notifex` is a placeholder). Until then, install it from this repository: `uv add <path>/sdk/python` or `pip install <path>/sdk/python`.

## Quickstart

```python
from notifex import Notifex, Recipient

with Notifex(base_url="https://api.example.com") as client:  # key from $NOTIFEX_API_KEY, or api_key=...
    res = client.trigger(
        "order_shipped",
        [Recipient(id="user_42", email="a@example.com", phone="+919876543210")],
        payload={"order_id": "A123"},
    )
    print(f"run {res.run_id} (idempotency key {res.idempotency_key})")
    for n in res.rejected:
        print(f"{n.channel} to {n.recipient_ref} not sent: {n.error.code if n.error else ''}")
```

Async:

```python
from notifex import AsyncNotifex, Recipient

async with AsyncNotifex(base_url="https://api.example.com") as client:
    res = await client.trigger("order_shipped", [Recipient(email="a@example.com")], payload={"order_id": "A123"})
```

There is no default base URL yet: pass `base_url` or set `NOTIFEX_API_URL`.

## What a trigger returns

A valid trigger is always accepted as a run. Each notification (one per channel and recipient) is decided on its own, so one can be rejected while the others go out: no address for the channel (`recipient_missing`), a channel the policy doesn't allow, no template for the locale, no credential, or the daily platform SMS limit (`error.retry_at` says when it resets). `res.rejected` lists them.

## Errors

```python
from notifex import ErrorCode, NotifexError

try:
    client.trigger("order_shipped", recipients, payload=payload)
except NotifexError as e:
    if e.code == ErrorCode.WORKFLOW_NOT_ACTIVE:
        ...  # activate it in the console
    print(e.status, e.code, e.request_id, e.retry_after)  # quote request_id to support
    raise
```

- `NotifexError`: an error answer from the API (`status`, `code`, `message`, `request_id`, `retry_after` in seconds, `retry_at`, `details`).
- `NotifexNetworkError`: no answer (network failure or timeout); the original exception is its `__cause__`.
- `NotifexConfigError` (a `ValueError`): a missing or unsafe setting, or input caught before any request.

## Retries and idempotency

- `trigger` always sends an `Idempotency-Key` (a UUIDv7 unless you pass `idempotency_key`) and reuses it on every retry, so a retried trigger never runs twice. The API keeps keys for 24 hours; reusing one with a different request is `idempotency_conflict`.
- Retried: `429`, `503`, other `5xx` and network errors, up to 3 attempts with jittered backoff (0.2 s base, 5 s cap). A `Retry-After` up to 30 s is waited out; a longer one is raised. Other `4xx` are never retried.
- `replay_notification` has no idempotency key, so it is retried only when the request provably wasn't processed (`429`, or a connection that never opened). After a timeout, check the run with `get_run` before replaying again.
- `timeout` (default 30 s) bounds each attempt. With the async client, cancelling the task stops it, retries included. `retry=RetryPolicy(max_attempts=1)` turns retries off.

## Operations

| Method | API |
|---|---|
| `whoami()` | `GET /v1/whoami`: the key's tenant, application and environment |
| `trigger(workflow, recipients, ...)` | `POST /v1/trigger` |
| `get_workflow(key)` | `GET /v1/workflows/{key}`: status, payload schema, channels |
| `list_runs(...)` | `GET /v1/runs`: newest first; page with `after=page.next_cursor` |
| `get_run(id)`, `cancel_run(id)` | `GET /v1/runs/{id}`, `POST /v1/runs/{id}/cancel` |
| `get_notification(id)`, `replay_notification(id)` | `GET /v1/notifications/{id}`, `POST /v1/notifications/{id}/replay` |

Reads need the key's `read` scope (`whoami` needs none); trigger, cancel and replay need `trigger`. A Terraform key reaches only workflows exposed to Terraform and can't cancel or replay.

## Safety

- The base URL must be `https`, except `localhost`, `127.0.0.1` and `[::1]`. Redirects are never followed, so the key is never sent on to another URL.
- The API key never appears in `repr`, `str`, `vars()` or errors, and a client can't be pickled.
- Recipients come back masked; payloads and rendered content are never returned.

## Development

- `make sdk-python-check`: lock current, ruff, formatting, mypy strict, unit and contract tests, build.
- `make sdk-python-integration` runs every operation against the local stack (`make dev`).
