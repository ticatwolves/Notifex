"""Shared fixtures: a scripted transport, canned API bodies and a key that is never key-shaped."""

from __future__ import annotations

import json
from collections.abc import Callable
from dataclasses import dataclass, field
from typing import Any

import httpx

KEY = "nfx_dev_" + "a" * 12 + "_" + "b" * 49  # built from repeats, never key-shaped
SECRET = "b" * 49
UUID_V7 = r"^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$"

Step = httpx.Response | Exception | Callable[[httpx.Request], httpx.Response]


@dataclass
class Script:
    """Answers each request with the next step and records what was sent."""

    steps: list[Step]
    sent: list[httpx.Request] = field(default_factory=list)

    def handler(self, request: httpx.Request) -> httpx.Response:
        self.sent.append(request)
        if len(self.sent) > len(self.steps):
            raise AssertionError(f"unexpected request {len(self.sent)}: {request.method} {request.url}")
        step = self.steps[len(self.sent) - 1]
        if isinstance(step, Exception):
            raise step
        if callable(step) and not isinstance(step, httpx.Response):
            return step(request)
        return step

    def body(self, i: int) -> Any:
        return json.loads(self.sent[i].content)


def resp(status: int, body: Any, headers: dict[str, str] | None = None) -> httpx.Response:
    return httpx.Response(status, json=body, headers=headers or {})


def api_error(status: int, code: str, headers: dict[str, str] | None = None) -> httpx.Response:
    return resp(status, {"error": {"code": code, "message": "m", "request_id": "req_1"}}, headers)


ACCEPTED = {
    "run_id": "run_1",
    "status": "accepted",
    "notifications": [
        {"id": "ntf_1", "channel": "email", "recipient_ref": "u1", "status": "queued"},
        {
            "id": "ntf_2",
            "channel": "sms",
            "recipient_ref": "u1",
            "status": "failed",
            "error": {"code": "platform_sms_daily_limit", "message": "limit", "retry_after": "2026-12-15T00:00:00Z"},
        },
    ],
}
RUN = {
    "id": "run_1",
    "workflow": "order",
    "status": "completed",
    "source": "sdk:python",
    "created_at": "2026-12-14T00:00:00Z",
    "schedule_at": None,
    "terminal_at": "2026-12-14T00:01:00Z",
    "counts": {"total": 1, "pending": 0, "sent": 0, "delivered": 1, "failed": 0, "canceled": 0, "other": 0},
    "notifications": [{"id": "ntf_1", "channel": "email", "recipient_ref": "u1", "status": "delivered"}],
}
NOTIFICATION = {
    "id": "ntf_9",
    "run_id": "run_1",
    "channel": "email",
    "status": "queued",
    "recipient_masked": "a***@e***.com",
    "recipient_ref": "u1",
    "attempt": 0,
    "payload_expired": False,
    "replay_of": "ntf_1",
    "terminal_at": None,
    "created_at": "2026-12-14T00:00:00Z",
    "events": [{"type": "accepted", "at": "2026-12-14T00:00:00Z", "detail": {"provider": "ses"}}],
}
WORKFLOW = {
    "key": "order",
    "name": "Order",
    "status": "active",
    "payload_schema": {"type": "object"},
    "channels": ["email"],
    "exposed_to_terraform": False,
}
WHOAMI = {
    "tenant_id": "ten_1",
    "application_id": "app_1",
    "environment_id": "env_1",
    "environment": "prod",
    "api_key_id": "key_1",
    "api_key_prefix": "a" * 12,
    "scopes": [],
}
RUN_LIST = {
    "data": [{**{k: v for k, v in RUN.items() if k != "notifications"}, "environment": "prod"}],
    "next_cursor": "run_0",
}
