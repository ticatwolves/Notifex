"""Unit tests of the sync client (the async client shares _core; see test_async.py)."""

from __future__ import annotations

import pickle
import re
from collections.abc import Callable
from datetime import datetime, timezone
from typing import Any

import httpx
import pytest

from notifex import (
    VERSION,
    Notifex,
    NotifexConfigError,
    NotifexError,
    NotifexNetworkError,
    Recipient,
    RetryPolicy,
)
from notifex._uuid import uuid7

from .conftest import (
    ACCEPTED,
    KEY,
    NOTIFICATION,
    RUN,
    RUN_LIST,
    SECRET,
    UUID_V7,
    WHOAMI,
    WORKFLOW,
    Script,
    Step,
    api_error,
    resp,
)


def client(steps: list[Step], **kw: Any) -> tuple[Notifex, Script, list[float]]:
    s = Script(steps)
    c = Notifex(
        KEY, "https://api.example.com", http_client=httpx.Client(transport=httpx.MockTransport(s.handler)), **kw
    )
    slept: list[float] = []
    c._sleep = slept.append
    return c, s, slept


def recipients() -> list[Recipient]:
    return [Recipient(id="u1", email="a@example.com", phone="+919876543210")]


def conn_error() -> httpx.ConnectError:
    return httpx.ConnectError("connection refused")


def reset_error() -> httpx.ReadError:
    return httpx.ReadError("connection reset by peer")


class TestConfiguration:
    @pytest.mark.parametrize(
        ("url", "ok"),
        [
            ("https://api.example.com/", True),
            ("https://example.com/notifex", True),
            ("http://localhost:8080", True),
            ("http://127.0.0.1:8080", True),
            ("http://[::1]:8080", True),
            ("http://api.example.com", False),
            ("http://localhost.evil.test", False),
            ("ftp://api.example.com", False),
            ("api.example.com", False),
            ("https://u:p@api.example.com", False),
            ("https://api.example.com?x=1", False),
            ("https://api.example.com#x", False),
        ],
    )
    def test_base_url(self, url: str, ok: bool) -> None:
        if ok:
            Notifex("k", url)
        else:
            with pytest.raises(NotifexConfigError):
                Notifex("k", url)

    def test_key_and_url_required_and_env(self, monkeypatch: pytest.MonkeyPatch) -> None:
        monkeypatch.delenv("NOTIFEX_API_KEY", raising=False)
        monkeypatch.delenv("NOTIFEX_API_URL", raising=False)
        bad: list[Callable[[], object]] = [
            lambda: Notifex(base_url="https://api.example.com"),
            lambda: Notifex("  ", "https://api.example.com"),
            lambda: Notifex("k"),
        ]
        for make in bad:
            with pytest.raises(NotifexConfigError):
                make()
        monkeypatch.setenv("NOTIFEX_API_KEY", "from-env")
        monkeypatch.setenv("NOTIFEX_API_URL", "https://env.example.com")
        assert "env.example.com" in repr(Notifex())
        assert "opt.example.com" in repr(Notifex(base_url="https://opt.example.com"))


class TestKeyNeverShown:
    def test_string_forms(self) -> None:
        c = Notifex(KEY, "https://api.example.com")
        for s in (repr(c), str(c), f"{c}", repr(vars(c)), str(vars(c))):
            assert SECRET not in s
        with pytest.raises(TypeError):
            pickle.dumps(c)

    def test_errors(self) -> None:
        c, _, _ = client([api_error(401, "unauthenticated")])
        with pytest.raises(NotifexError) as e1:
            c.whoami()
        c, _, _ = client([reset_error()], retry=RetryPolicy(max_attempts=1))
        with pytest.raises(NotifexNetworkError) as e2:
            c.trigger("order", recipients())
        for e in (e1.value, e2.value):
            assert SECRET not in repr(e) and SECRET not in str(e) and SECRET not in repr(vars(e))


class TestTrigger:
    def test_request_and_result(self) -> None:
        c, s, _ = client([resp(202, ACCEPTED)])
        at = datetime(2026, 12, 15, 10, 0, tzinfo=timezone.utc)
        res = c.trigger(
            "order",
            [Recipient(id="u1", email="a@example.com", phone="+919876543210", push_tokens=["tok"])],
            payload={"id": "A1"},
            context={"trace": "t1"},
            channels=["email", "sms"],
            schedule_at=at,
        )
        r = s.sent[0]
        assert (r.method, str(r.url)) == ("POST", "https://api.example.com/v1/trigger")
        assert r.headers["authorization"] == f"Bearer {KEY}"
        assert r.headers["notifex-client"] == f"sdk:python/{VERSION}"
        assert r.headers["content-type"] == "application/json"
        assert re.match(UUID_V7, r.headers["idempotency-key"])
        assert r.headers["idempotency-key"] == res.idempotency_key
        assert s.body(0) == {
            "workflow": "order",
            "payload": {"id": "A1"},
            "context": {"trace": "t1"},
            "channels": ["email", "sms"],
            "schedule_at": "2026-12-15T10:00:00Z",
            "recipients": [{"id": "u1", "email": "a@example.com", "phone": "+919876543210", "push_tokens": ["tok"]}],
        }
        assert res.run_id == "run_1" and len(res.notifications) == 2
        assert [(n.recipient_ref, n.error.code if n.error else None) for n in res.rejected] == [
            ("u1", "platform_sms_daily_limit")
        ]
        assert res.rejected[0].error is not None
        assert res.rejected[0].error.retry_at == datetime(2026, 12, 15, tzinfo=timezone.utc)

    def test_caller_key_and_naive_datetime(self) -> None:
        c, s, _ = client([resp(202, ACCEPTED)])
        res = c.trigger(
            "order", recipients(), idempotency_key="order-A1-attempt", schedule_at=datetime(2026, 12, 15, 10, 0)
        )
        assert s.sent[0].headers["idempotency-key"] == "order-A1-attempt" == res.idempotency_key
        assert s.body(0)["schedule_at"] == "2026-12-15T10:00:00Z", "naive datetimes are UTC"

    def test_input_checked_before_any_request(self) -> None:
        c, s, _ = client([])
        calls: list[Callable[[], object]] = [
            lambda: c.trigger("", recipients()),
            lambda: c.trigger("order", []),
            lambda: c.get_run(""),
            lambda: c.cancel_run(""),
            lambda: c.get_notification(""),
            lambda: c.replay_notification(""),
            lambda: c.get_workflow(""),
        ]
        for call in calls:
            with pytest.raises(NotifexConfigError):
                call()
        assert s.sent == []


class TestRetries:
    def test_one_idempotency_key_and_bounded_backoff(self) -> None:
        c, s, slept = client([api_error(503, "unavailable"), api_error(502, "internal"), resp(202, ACCEPTED)])
        res = c.trigger("order", recipients())
        assert len(s.sent) == 3
        assert {r.headers["idempotency-key"] for r in s.sent} == {res.idempotency_key}
        assert len(slept) == 2
        for i, d in enumerate(slept):
            assert 0 <= d < 0.2 * 2**i

    def test_retry_after(self) -> None:
        c, _, slept = client([api_error(429, "rate_limited", {"retry-after": "2"}), resp(202, ACCEPTED)])
        c.trigger("order", recipients())
        assert slept == [2.0]

        c, s, slept = client([api_error(429, "rate_limited", {"retry-after": "60"})])
        with pytest.raises(NotifexError) as e:
            c.trigger("order", recipients())
        assert e.value.retry_after == 60.0 and slept == [] and len(s.sent) == 1

        body = {"error": {"code": "platform_sms_daily_limit", "message": "m", "retry_after": "2099-01-01T00:00:00Z"}}
        c, s, _ = client([resp(429, body)])
        with pytest.raises(NotifexError) as e:
            c.trigger("order", recipients())
        assert e.value.retry_at == datetime(2099, 1, 1, tzinfo=timezone.utc) and len(s.sent) == 1

        c, s, _ = client([api_error(503, "unavailable", {"retry-after": "10"})], retry=RetryPolicy(max_retry_after=5))
        with pytest.raises(NotifexError):
            c.whoami()
        assert len(s.sent) == 1

    @pytest.mark.parametrize(
        ("status", "code"),
        [
            (400, "validation_failed"),
            (401, "unauthenticated"),
            (403, "workflow_not_exposed"),
            (404, "workflow_not_found"),
            (409, "idempotency_conflict"),
            (409, "workflow_not_active"),
        ],
    )
    def test_no_retry_on_client_errors(self, status: int, code: str) -> None:
        c, s, _ = client([api_error(status, code)])
        with pytest.raises(NotifexError) as e:
            c.trigger("order", recipients())
        assert (e.value.status, e.value.code, e.value.request_id) == (status, code, "req_1")
        assert len(s.sent) == 1

    def test_bounded_attempts(self) -> None:
        c, s, _ = client([api_error(503, "unavailable")] * 3)
        with pytest.raises(NotifexError):
            c.trigger("order", recipients())
        assert len(s.sent) == 3
        c, s, _ = client([api_error(503, "unavailable")], retry=RetryPolicy(max_attempts=1))
        with pytest.raises(NotifexError):
            c.trigger("order", recipients())
        assert len(s.sent) == 1

    def test_network_errors_for_trigger(self) -> None:
        for err in (conn_error(), reset_error(), httpx.ReadTimeout("slow")):
            c, s, _ = client([err, resp(202, ACCEPTED)])
            c.trigger("order", recipients())
            assert len(s.sent) == 2

    def test_replay_only_when_unsent(self) -> None:
        c, s, _ = client([api_error(503, "unavailable")])
        with pytest.raises(NotifexError):
            c.replay_notification("ntf_1")
        assert len(s.sent) == 1
        c, s, _ = client([api_error(429, "rate_limited", {"retry-after": "1"}), resp(202, NOTIFICATION)])
        assert c.replay_notification("ntf_1").replay_of == "ntf_1"
        assert "idempotency-key" not in s.sent[0].headers
        for unsent in (conn_error(), httpx.ConnectTimeout("t"), httpx.PoolTimeout("p")):
            c, s, _ = client([unsent, resp(202, NOTIFICATION)])
            c.replay_notification("ntf_1")
            assert len(s.sent) == 2
        for maybe_sent in (reset_error(), httpx.ReadTimeout("slow")):
            c, s, _ = client([maybe_sent])
            with pytest.raises(NotifexNetworkError):
                c.replay_notification("ntf_1")
            assert len(s.sent) == 1

    def test_redirects_are_errors_not_followed(self) -> None:
        c, s, _ = client([httpx.Response(302, headers={"location": "https://elsewhere.test/v1/whoami"})])
        with pytest.raises(NotifexError) as e:
            c.whoami()
        assert e.value.status == 302 and len(s.sent) == 1


class TestReads:
    def test_mapping_and_queries(self) -> None:
        c, s, _ = client(
            [
                resp(200, RUN),
                resp(200, RUN_LIST),
                resp(200, WORKFLOW),
                resp(200, NOTIFICATION),
                resp(200, WHOAMI),
                resp(200, RUN),
            ]
        )
        r = c.get_run("run_1")
        assert r.counts is not None and r.counts.delivered == 1 and r.schedule_at is None
        assert r.terminal_at == datetime(2026, 12, 14, 0, 1, tzinfo=timezone.utc)
        page = c.list_runs(
            workflow="order",
            status="completed",
            since=datetime(2026, 11, 1, tzinfo=timezone.utc),
            limit=10,
            after="run_9",
        )
        assert page.next_cursor == "run_0" and page.runs[0].environment == "prod"
        assert s.sent[1].url.params == httpx.QueryParams(
            {
                "workflow": "order",
                "status": "completed",
                "from": "2026-11-01T00:00:00Z",
                "limit": "10",
                "after": "run_9",
            }
        )
        assert c.get_workflow("order").payload_schema == {"type": "object"}
        n = c.get_notification("ntf_9")
        assert n.events[0].detail == {"provider": "ses"}
        assert c.whoami().environment == "prod"
        c.cancel_run("run_1")
        assert [f"{r.method} {r.url.path}" for r in s.sent] == [
            "GET /v1/runs/run_1",
            "GET /v1/runs",
            "GET /v1/workflows/order",
            "GET /v1/notifications/ntf_9",
            "GET /v1/whoami",
            "POST /v1/runs/run_1/cancel",
        ]

    def test_ids_are_one_escaped_segment_under_a_base_path(self) -> None:
        s = Script([api_error(404, "not_found")])
        c = Notifex(
            KEY, "https://api.example.com/notifex/", http_client=httpx.Client(transport=httpx.MockTransport(s.handler))
        )
        with pytest.raises(NotifexError):
            c.get_run("../admin?x=1")
        assert s.sent[0].url.raw_path == b"/notifex/v1/runs/..%2Fadmin%3Fx%3D1"


def test_uuid7() -> None:
    ids = [uuid7() for _ in range(1000)]
    assert all(re.match(UUID_V7, u) for u in ids)
    assert len(set(ids)) == len(ids)
    assert uuid7(1000) < uuid7(2000)


def test_context_manager_closes() -> None:
    s = Script([])
    http = httpx.Client(transport=httpx.MockTransport(s.handler))
    with Notifex(KEY, "https://api.example.com", http_client=http):
        pass
    assert http.is_closed


def test_backoff_bounds() -> None:
    c = Notifex(KEY, "https://api.example.com")
    for attempt in range(1, 41):
        limit = min(5.0, 0.2 * 2 ** min(attempt - 1, 30))
        samples = [c._backoff(attempt) for _ in range(200)]
        assert all(0 <= d < limit for d in samples), attempt


def test_default_http_clients_never_follow_redirects() -> None:
    from notifex import AsyncNotifex

    assert Notifex(KEY, "https://api.example.com")._http.follow_redirects is False
    assert AsyncNotifex(KEY, "https://api.example.com")._http.follow_redirects is False
