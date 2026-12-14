"""The contract test (ADR-018 section 4): every request the SDK sends, and every fixture it parses, conforms to
api/openapi.yaml. OpenAPI 3.1 schemas are JSON Schema 2020-12, so jsonschema validates them against the spec."""

from __future__ import annotations

import json
import re
from datetime import datetime, timedelta, timezone
from pathlib import Path
from typing import Any
from urllib.parse import unquote

import httpx
import yaml
from jsonschema import Draft202012Validator
from referencing import Registry, Resource
from referencing.jsonschema import DRAFT202012

from notifex import Notifex, Recipient, RetryPolicy

SPEC: dict[str, Any] = yaml.safe_load((Path(__file__).parents[3] / "api" / "openapi.yaml").read_text())
REGISTRY: Registry[Any] = Registry().with_resource(
    "urn:spec", Resource.from_contents(SPEC, default_specification=DRAFT202012)
)

RUN = {
    "id": "run_0000000000000000000001",
    "workflow": "order",
    "status": "completed",
    "source": "sdk:python",
    "created_at": "2026-12-14T00:00:00Z",
    "schedule_at": None,
    "terminal_at": "2026-12-14T00:01:00Z",
    "counts": {"total": 1, "pending": 0, "sent": 0, "delivered": 1, "failed": 0, "canceled": 0, "other": 0},
    "notifications": [
        {"id": "ntf_0000000000000000000001", "channel": "email", "recipient_ref": "u1", "status": "delivered"}
    ],
}
NOTIFICATION = {
    "id": "ntf_0000000000000000000001",
    "run_id": "run_0000000000000000000001",
    "channel": "email",
    "status": "delivered",
    "recipient_masked": "a***@e***.com",
    "recipient_ref": "u1",
    "attempt": 1,
    "payload_expired": False,
    "replay_of": None,
    "terminal_at": "2026-12-14T00:01:00Z",
    "created_at": "2026-12-14T00:00:00Z",
    "events": [{"type": "accepted", "at": "2026-12-14T00:00:00Z"}],
}
FIXTURES: dict[str, tuple[int, Any]] = {
    "GET /v1/whoami": (
        200,
        {
            "tenant_id": "ten_0000000000000000000001",
            "application_id": "app_0000000000000000000001",
            "environment_id": "env_0000000000000000000001",
            "environment": "prod",
            "api_key_id": "key_0000000000000000000001",
            "api_key_prefix": "a" * 12,
            "scopes": [],
        },
    ),
    "POST /v1/trigger": (
        202,
        {
            "run_id": "run_0000000000000000000001",
            "status": "accepted",
            "notifications": [
                {"id": "ntf_0000000000000000000001", "channel": "email", "recipient_ref": "u1", "status": "queued"},
                {
                    "id": "ntf_0000000000000000000002",
                    "channel": "sms",
                    "recipient_ref": "u1",
                    "status": "failed",
                    "error": {
                        "code": "platform_sms_daily_limit",
                        "message": "limit",
                        "retry_after": "2026-12-15T00:00:00Z",
                    },
                },
            ],
        },
    ),
    "GET /v1/workflows/order": (
        200,
        {
            "key": "order",
            "name": "Order",
            "status": "active",
            "payload_schema": {"type": "object"},
            "channels": ["email", "sms"],
            "exposed_to_terraform": False,
        },
    ),
    "GET /v1/runs": (
        200,
        {
            "data": [{**{k: v for k, v in RUN.items() if k != "notifications"}, "environment": "prod"}],
            "next_cursor": None,
        },
    ),
    "GET /v1/runs/run_0000000000000000000001": (200, RUN),
    "POST /v1/runs/run_0000000000000000000001/cancel": (200, RUN),
    "GET /v1/notifications/ntf_0000000000000000000001": (200, NOTIFICATION),
    "POST /v1/notifications/ntf_0000000000000000000001/replay": (202, NOTIFICATION),
}


def _deref(x: dict[str, Any]) -> dict[str, Any]:
    ref = x.get("$ref")
    if not ref:
        return x
    _, kind, name = ref.rsplit("/", 2)
    return dict(SPEC["components"][kind][name])


def _check(schema: dict[str, Any], value: Any, what: str, problems: list[str]) -> None:
    rooted = json.loads(json.dumps(schema).replace('"#/components/', '"urn:spec#/components/'))
    for err in Draft202012Validator(rooted, registry=REGISTRY).iter_errors(value):
        problems.append(f"{what}: {err.message} at {list(err.absolute_path)}")


def _operation(method: str, path: str) -> tuple[dict[str, Any], dict[str, Any], dict[str, str]]:
    for tmpl, item in SPEC["paths"].items():
        names: list[str] = []

        def group(m: re.Match[str], names: list[str] = names) -> str:
            names.append(m.group(1))
            return "([^/]+)"

        m = re.fullmatch(re.sub(r"\{(\w+)\}", group, tmpl), path)
        op = item.get(method.lower())
        if m and op:
            return op, item, {n: unquote(m.group(i + 1)) for i, n in enumerate(names)}
    raise AssertionError(f"no spec operation for {method} {path}")


def test_requests_and_fixtures_conform_to_the_spec() -> None:
    problems: list[str] = []
    seen: set[str] = set()

    def handler(request: httpx.Request) -> httpx.Response:
        path = request.url.raw_path.split(b"?")[0].decode()
        route = f"{request.method} {path}"
        seen.add(route)
        op, item, params = _operation(request.method, path)
        for raw in [*item.get("parameters", []), *op.get("parameters", [])]:
            p = _deref(raw)
            loc, name = p["in"], p["name"]
            value: Any = (
                params.get(name)
                if loc == "path"
                else request.url.params.get(name)
                if loc == "query"
                else (request.headers.get(name) if loc == "header" else None)
            )
            if value is None:
                if p.get("required"):
                    problems.append(f"{route}: missing {loc} {name}")
                continue
            if _deref(p["schema"]).get("type") == "integer":
                value = int(value)
            _check(p["schema"], value, f"{route} {loc} {name}", problems)
        if "requestBody" in op:
            _check(
                op["requestBody"]["content"]["application/json"]["schema"],
                json.loads(request.content),
                f"{route} body",
                problems,
            )
        status, body = FIXTURES.get(route, (500, None))
        r = _deref(op["responses"][str(status)])
        if "content" in r:
            _check(r["content"]["application/json"]["schema"], body, f"{route} fixture {status}", problems)
        return httpx.Response(status, json=body)

    c = Notifex(
        "nfx_dev_" + "a" * 12 + "_" + "b" * 49,
        "https://api.example.com",
        retry=RetryPolicy(max_attempts=1),
        http_client=httpx.Client(transport=httpx.MockTransport(handler)),
    )
    now = datetime.now(timezone.utc)
    c.whoami()
    c.trigger(
        "order",
        [
            Recipient(
                id="u1",
                email="a@example.com",
                phone="+919876543210",
                whatsapp="+919876543210",
                push_tokens=["tok"],
                slack_user="U123",
                locale="en-IN",
                timezone="Asia/Kolkata",
            )
        ],
        payload={"id": "A1"},
        context={"k": "v"},
        channels=["email", "sms"],
        schedule_at=now + timedelta(hours=1),
    )
    c.get_workflow("order")
    c.list_runs(
        workflow="order",
        status="completed",
        since=now - timedelta(days=1),
        limit=10,
        after="run_0000000000000000000009",
    )
    c.get_run("run_0000000000000000000001")
    c.cancel_run("run_0000000000000000000001")
    c.get_notification("ntf_0000000000000000000001")
    c.replay_notification("ntf_0000000000000000000001")

    assert problems == []
    assert seen == set(FIXTURES)
