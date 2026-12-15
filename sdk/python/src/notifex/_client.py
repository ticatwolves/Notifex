"""The sync and async clients. Both share _core; only the send loop differs."""

from __future__ import annotations

import asyncio
import itertools
import time
from collections.abc import Callable, Sequence
from datetime import datetime
from typing import Any, TypeVar

import httpx

from . import _types as t
from ._core import Base, Request, RetryPolicy, segment
from ._errors import NotifexConfigError
from ._uuid import uuid7

T = TypeVar("T")


def _trigger_request(
    workflow: str,
    recipients: Sequence[t.Recipient],
    payload: dict[str, Any] | None,
    context: dict[str, Any] | None,
    channels: Sequence[str] | None,
    schedule_at: datetime | None,
    idempotency_key: str | None,
) -> Request:
    if not workflow:
        raise NotifexConfigError("notifex: workflow is required")
    if not recipients:
        raise NotifexConfigError("notifex: at least one recipient is required")
    body: dict[str, Any] = {"workflow": workflow, "recipients": [r.to_wire() for r in recipients]}
    if payload is not None:
        body["payload"] = payload
    if context is not None:
        body["context"] = context
    if channels:
        body["channels"] = list(channels)
    if schedule_at is not None:
        body["schedule_at"] = t.rfc3339(schedule_at)
    return Request("POST", "/v1/trigger", json=body, idempotency_key=idempotency_key or uuid7())


def _trigger_result(req: Request) -> Callable[[Any], t.TriggerResult]:
    key = req.idempotency_key or ""
    return lambda d: t.TriggerResult(
        run_id=d["run_id"],
        status=d["status"],
        notifications=t.notification_refs(d["notifications"]),
        idempotency_key=key,
    )


def _list_runs_request(
    workflow: str | None,
    status: str | None,
    since: datetime | None,
    until: datetime | None,
    limit: int | None,
    after: str | None,
) -> Request:
    params = {
        k: v
        for k, v in {
            "workflow": workflow,
            "status": status,
            "from": t.rfc3339(since) if since else None,
            "to": t.rfc3339(until) if until else None,
            "limit": str(limit) if limit else None,
            "after": after,
        }.items()
        if v
    }
    return Request("GET", "/v1/runs", params=params)


def _run_page(d: Any) -> t.RunPage:
    return t.RunPage(runs=[t.run_summary(r) for r in d["data"]], next_cursor=d.get("next_cursor"))


class Notifex(Base):
    """Client for the Notifex data plane (ADR-018). Thread-safe; use as a context manager or call close()."""

    def __init__(
        self,
        api_key: str | None = None,
        base_url: str | None = None,
        *,
        timeout: float = 30.0,
        retry: RetryPolicy | None = None,
        http_client: httpx.Client | None = None,
    ) -> None:
        """api_key and base_url default to $NOTIFEX_API_KEY and $NOTIFEX_API_URL. timeout bounds each attempt."""
        super().__init__(api_key, base_url, retry)
        self._http = http_client or httpx.Client(timeout=timeout, follow_redirects=False)
        self._sleep: Callable[[float], None] = time.sleep

    def __enter__(self) -> Notifex:
        return self

    def __exit__(self, *_: object) -> None:
        self.close()

    def close(self) -> None:
        self._http.close()

    def _send(self, req: Request, parse: Callable[[Any], T]) -> T:
        for attempt in itertools.count(1):
            try:
                resp = self._http.request(
                    req.method,
                    self._url(req),
                    headers=self._headers(req, "sdk:python"),
                    params=req.params,
                    json=req.json,
                )
            except httpx.TransportError as exc:
                self._sleep(self._after_exception(exc, attempt, req))
                continue
            if resp.is_success:
                return parse(resp.json())
            self._sleep(self._after_response(resp, attempt, req))
        raise AssertionError("unreachable")  # pragma: no cover

    def whoami(self) -> t.WhoAmI:
        """Identifies the API key: a connectivity and credential check."""
        return self._send(Request("GET", "/v1/whoami"), t.whoami)

    def trigger(
        self,
        workflow: str,
        recipients: Sequence[t.Recipient],
        *,
        payload: dict[str, Any] | None = None,
        context: dict[str, Any] | None = None,
        channels: Sequence[str] | None = None,
        schedule_at: datetime | None = None,
        idempotency_key: str | None = None,
    ) -> t.TriggerResult:
        """Triggers a workflow. Always sends an idempotency key (generated when absent) and reuses it on every
        retry, so a retried trigger never runs twice. Check ``result.rejected``."""
        req = _trigger_request(workflow, recipients, payload, context, channels, schedule_at, idempotency_key)
        return self._send(req, _trigger_result(req))

    def get_workflow(self, key: str) -> t.Workflow:
        """Describes a workflow of the key's application: status, payload schema, channels."""
        return self._send(Request("GET", f"/v1/workflows/{segment('workflow key', key)}"), t.workflow)

    def list_runs(
        self,
        *,
        workflow: str | None = None,
        status: str | None = None,
        since: datetime | None = None,
        until: datetime | None = None,
        limit: int | None = None,
        after: str | None = None,
    ) -> t.RunPage:
        """The key's environment's runs, newest first. Page with ``after=page.next_cursor``."""
        return self._send(_list_runs_request(workflow, status, since, until, limit, after), _run_page)

    def get_run(self, run_id: str) -> t.Run:
        return self._send(Request("GET", f"/v1/runs/{segment('run id', run_id)}"), t.run)

    def cancel_run(self, run_id: str) -> t.Run:
        """Cancels a run's pending notifications. Idempotent. Terraform keys can't cancel."""
        return self._send(Request("POST", f"/v1/runs/{segment('run id', run_id)}/cancel"), t.run)

    def get_notification(self, notification_id: str) -> t.Notification:
        return self._send(
            Request("GET", f"/v1/notifications/{segment('notification id', notification_id)}"), t.notification
        )

    def replay_notification(self, notification_id: str) -> t.Notification:
        """Re-sends a failed, expired or sent_unconfirmed notification as a new one. No idempotency key, so it is
        retried only when the request provably wasn't processed; after a timeout, check get_run first."""
        req = Request(
            "POST", f"/v1/notifications/{segment('notification id', notification_id)}/replay", unsent_only=True
        )
        return self._send(req, t.notification)


class AsyncNotifex(Base):
    """Async client for the Notifex data plane. Use ``async with`` or call ``aclose()``."""

    def __init__(
        self,
        api_key: str | None = None,
        base_url: str | None = None,
        *,
        timeout: float = 30.0,
        retry: RetryPolicy | None = None,
        http_client: httpx.AsyncClient | None = None,
    ) -> None:
        super().__init__(api_key, base_url, retry)
        self._http = http_client or httpx.AsyncClient(timeout=timeout, follow_redirects=False)
        self._sleep: Callable[[float], Any] = asyncio.sleep

    async def __aenter__(self) -> AsyncNotifex:
        return self

    async def __aexit__(self, *_: object) -> None:
        await self.aclose()

    async def aclose(self) -> None:
        await self._http.aclose()

    async def _send(self, req: Request, parse: Callable[[Any], T]) -> T:
        for attempt in itertools.count(1):
            try:
                resp = await self._http.request(
                    req.method,
                    self._url(req),
                    headers=self._headers(req, "sdk:python"),
                    params=req.params,
                    json=req.json,
                )
            except httpx.TransportError as exc:
                await self._sleep(self._after_exception(exc, attempt, req))
                continue
            if resp.is_success:
                return parse(resp.json())
            await self._sleep(self._after_response(resp, attempt, req))
        raise AssertionError("unreachable")  # pragma: no cover

    async def whoami(self) -> t.WhoAmI:
        return await self._send(Request("GET", "/v1/whoami"), t.whoami)

    async def trigger(
        self,
        workflow: str,
        recipients: Sequence[t.Recipient],
        *,
        payload: dict[str, Any] | None = None,
        context: dict[str, Any] | None = None,
        channels: Sequence[str] | None = None,
        schedule_at: datetime | None = None,
        idempotency_key: str | None = None,
    ) -> t.TriggerResult:
        req = _trigger_request(workflow, recipients, payload, context, channels, schedule_at, idempotency_key)
        return await self._send(req, _trigger_result(req))

    async def get_workflow(self, key: str) -> t.Workflow:
        return await self._send(Request("GET", f"/v1/workflows/{segment('workflow key', key)}"), t.workflow)

    async def list_runs(
        self,
        *,
        workflow: str | None = None,
        status: str | None = None,
        since: datetime | None = None,
        until: datetime | None = None,
        limit: int | None = None,
        after: str | None = None,
    ) -> t.RunPage:
        return await self._send(_list_runs_request(workflow, status, since, until, limit, after), _run_page)

    async def get_run(self, run_id: str) -> t.Run:
        return await self._send(Request("GET", f"/v1/runs/{segment('run id', run_id)}"), t.run)

    async def cancel_run(self, run_id: str) -> t.Run:
        return await self._send(Request("POST", f"/v1/runs/{segment('run id', run_id)}/cancel"), t.run)

    async def get_notification(self, notification_id: str) -> t.Notification:
        return await self._send(
            Request("GET", f"/v1/notifications/{segment('notification id', notification_id)}"), t.notification
        )

    async def replay_notification(self, notification_id: str) -> t.Notification:
        req = Request(
            "POST", f"/v1/notifications/{segment('notification id', notification_id)}/replay", unsent_only=True
        )
        return await self._send(req, t.notification)
