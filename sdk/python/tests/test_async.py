"""The async client: its send loop, retries and cancellation (decisions are shared with the sync client)."""

from __future__ import annotations

import asyncio

import httpx
import pytest

from notifex import AsyncNotifex, NotifexError, NotifexNetworkError, Recipient

from .conftest import ACCEPTED, KEY, NOTIFICATION, RUN, SECRET, WHOAMI, Script, Step, api_error, resp


def client(steps: list[Step]) -> tuple[AsyncNotifex, Script, list[float]]:
    s = Script(steps)
    c = AsyncNotifex(
        KEY, "https://api.example.com", http_client=httpx.AsyncClient(transport=httpx.MockTransport(s.handler))
    )
    slept: list[float] = []

    async def sleep(d: float) -> None:
        slept.append(d)

    c._sleep = sleep
    return c, s, slept


async def test_trigger_retries_with_one_key() -> None:
    c, s, slept = client([api_error(503, "unavailable"), httpx.ReadError("reset"), resp(202, ACCEPTED)])
    res = await c.trigger("order", [Recipient(email="a@example.com")], payload={"id": "A1"})
    assert len(s.sent) == 3 and len(slept) == 2
    assert {r.headers["idempotency-key"] for r in s.sent} == {res.idempotency_key}
    assert s.sent[0].headers["notifex-client"].startswith("sdk:python/")


async def test_replay_and_errors() -> None:
    c, s, _ = client([httpx.ReadError("reset")])
    with pytest.raises(NotifexNetworkError):
        await c.replay_notification("ntf_1")
    assert len(s.sent) == 1
    c, s, _ = client([httpx.ConnectError("refused"), resp(202, NOTIFICATION)])
    assert (await c.replay_notification("ntf_1")).replay_of == "ntf_1"
    c, s, _ = client([api_error(409, "idempotency_conflict")])
    with pytest.raises(NotifexError) as e:
        await c.trigger("order", [Recipient(email="a@example.com")])
    assert e.value.code == "idempotency_conflict" and SECRET not in str(e.value)


async def test_reads() -> None:
    c, s, _ = client([resp(200, WHOAMI), resp(200, RUN), resp(200, RUN)])
    assert (await c.whoami()).environment == "prod"
    assert (await c.get_run("run_1")).source == "sdk:python"
    assert (await c.cancel_run("run_1")).status == "completed"
    assert [r.method for r in s.sent] == ["GET", "GET", "POST"]


async def test_cancellation_stops_retries() -> None:
    s = Script([api_error(503, "unavailable")] * 3)
    c = AsyncNotifex(
        KEY, "https://api.example.com", http_client=httpx.AsyncClient(transport=httpx.MockTransport(s.handler))
    )
    waiting = asyncio.Event()

    async def backoff(_: float) -> None:
        # The first wait signals that the client is between attempts and
        # holds until cancelled, so the test doesn't depend on the jittered
        # delay (full jitter can be under any fixed sleep). Later waits
        # return at once: a client that swallowed the cancellation would
        # retry immediately and fail the assertion instead of hanging.
        if waiting.is_set():
            return
        waiting.set()
        await asyncio.Event().wait()

    c._sleep = backoff
    task = asyncio.create_task(c.trigger("order", [Recipient(email="a@example.com")]))
    await asyncio.wait_for(waiting.wait(), timeout=5)  # first attempt failed; the client waits to retry
    task.cancel()
    with pytest.raises(asyncio.CancelledError):
        await asyncio.wait_for(task, timeout=5)
    assert len(s.sent) == 1


async def test_async_context_manager_closes() -> None:
    http = httpx.AsyncClient(transport=httpx.MockTransport(Script([]).handler))
    async with AsyncNotifex(KEY, "https://api.example.com", http_client=http):
        pass
    assert http.is_closed
