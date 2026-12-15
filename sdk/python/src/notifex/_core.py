"""What the sync and async clients share: settings, guardrails, request building and retry decisions."""

from __future__ import annotations

import os
import random
from dataclasses import dataclass
from datetime import datetime, timezone
from email.utils import parsedate_to_datetime
from typing import Any
from urllib.parse import quote, urlsplit

import httpx

from ._errors import NotifexConfigError, NotifexError, NotifexNetworkError, Problem

VERSION = "0.1.0"
ENV_API_KEY = "NOTIFEX_API_KEY"
ENV_BASE_URL = "NOTIFEX_API_URL"
_LOOPBACK = {"localhost", "127.0.0.1", "::1"}
_MAX_ERROR_BYTES = 64 * 1024


@dataclass(frozen=True)
class RetryPolicy:
    """Retries (ADR-018 section 5). Delays are in seconds."""

    max_attempts: int = 3  #: counts the first try; 1 disables retries
    base_delay: float = 0.2  #: full-jitter exponential backoff from here ...
    max_delay: float = 5.0  #: ... up to here
    max_retry_after: float = 30.0  #: the longest Retry-After waited out; a longer one is raised


class _Secret:
    """Holds the API key so no repr, str or vars() of the client shows it."""

    __slots__ = ("value",)

    def __init__(self, value: str) -> None:
        self.value = value

    def __repr__(self) -> str:
        return "<redacted>"

    __str__ = __repr__

    def __reduce__(self) -> Any:
        raise TypeError("the API key can't be pickled")


@dataclass(frozen=True)
class Request:
    method: str
    path: str  # already escaped
    params: dict[str, str] | None = None
    json: Any = None
    idempotency_key: str | None = None
    # Replay has no idempotency key: retry only failures that prove it wasn't processed.
    unsent_only: bool = False


def check_base_url(raw: str | None) -> str:
    if not raw or not raw.strip():
        raise NotifexConfigError(f"notifex: no base URL (base_url or ${ENV_BASE_URL})")
    u = urlsplit(raw.strip())
    if not u.scheme or not u.netloc:
        raise NotifexConfigError("notifex: base URL must be absolute, like https://api.example.com")
    if u.scheme == "http":
        if u.hostname not in _LOOPBACK:
            raise NotifexConfigError("notifex: base URL must use https (plain http only for localhost)")
    elif u.scheme != "https":
        raise NotifexConfigError("notifex: base URL must use https")
    if u.username or u.password or u.query or u.fragment:
        raise NotifexConfigError("notifex: base URL must not carry credentials, a query or a fragment")
    return f"{u.scheme}://{u.netloc}{u.path.rstrip('/')}"


def segment(name: str, value: str) -> str:
    """One escaped path segment; refuses an empty id before any request."""
    if not value:
        raise NotifexConfigError(f"notifex: {name} is required")
    return quote(value, safe="")


def _retry_after(v: str | None, now: datetime) -> float | None:
    if not v:
        return None
    if v.isdigit():
        return float(v)
    try:
        t = parsedate_to_datetime(v)
    except (TypeError, ValueError):
        return None
    d = (t - now).total_seconds()
    return d if d > 0 else None


def _never_sent(exc: httpx.TransportError) -> bool:
    # Failures before the request left: connecting, DNS, TLS, or no free connection.
    return isinstance(exc, (httpx.ConnectError, httpx.ConnectTimeout, httpx.PoolTimeout))


class Base:
    """Settings, guardrails and retry decisions; the clients add the send loop."""

    def __init__(self, api_key: str | None, base_url: str | None, retry: RetryPolicy | None) -> None:
        key = (api_key if api_key is not None else os.environ.get(ENV_API_KEY, "")).strip()
        if not key:
            raise NotifexConfigError(f"notifex: no API key (api_key or ${ENV_API_KEY})")
        self._key = _Secret(key)
        self._base = check_base_url(base_url if base_url is not None else os.environ.get(ENV_BASE_URL))
        r = retry or RetryPolicy()
        default = RetryPolicy()
        self._retry = RetryPolicy(
            max_attempts=r.max_attempts if r.max_attempts > 0 else default.max_attempts,
            base_delay=r.base_delay if r.base_delay > 0 else default.base_delay,
            max_delay=r.max_delay if r.max_delay > 0 else default.max_delay,
            max_retry_after=r.max_retry_after if r.max_retry_after > 0 else default.max_retry_after,
        )

    def __repr__(self) -> str:
        return f"{type(self).__name__}({self._base!r}, key redacted)"

    __str__ = __repr__

    def __reduce__(self) -> Any:
        raise TypeError("a Notifex client can't be pickled")

    def _url(self, req: Request) -> str:
        return self._base + req.path

    def _headers(self, req: Request, client: str) -> dict[str, str]:
        h = {
            "Authorization": f"Bearer {self._key.value}",
            "Notifex-Client": f"{client}/{VERSION}",
            "User-Agent": f"notifex-python/{VERSION}",
            "Accept": "application/json",
        }
        if req.idempotency_key:
            h["Idempotency-Key"] = req.idempotency_key
        return h

    def _backoff(self, attempt: int) -> float:
        ceiling = min(self._retry.max_delay, self._retry.base_delay * 2 ** min(attempt - 1, 30))
        return random.uniform(0, ceiling)  # noqa: S311 - jitter, not security

    def _after_exception(self, exc: httpx.TransportError, attempt: int, req: Request) -> float:
        """The wait before retrying, or raises NotifexNetworkError."""
        if attempt >= self._retry.max_attempts or (req.unsent_only and not _never_sent(exc)):
            raise NotifexNetworkError(f"notifex: {req.method} {req.path}: {type(exc).__name__}: {exc}") from exc
        return self._backoff(attempt)

    def _after_response(self, resp: httpx.Response, attempt: int, req: Request) -> float:
        """For an error response: the wait before retrying, or raises NotifexError."""
        err = _parse_error(resp)
        retryable = resp.status_code == 429 or (not req.unsent_only and resp.status_code >= 500)
        if attempt >= self._retry.max_attempts or not retryable:
            raise err
        if err.retry_after is not None:
            if err.retry_after > self._retry.max_retry_after:
                raise err
            return err.retry_after
        if err.retry_at is not None:
            d = (err.retry_at - datetime.now(timezone.utc)).total_seconds()
            if d > self._retry.max_retry_after:
                raise err
            if d > 0:
                return d
        return self._backoff(attempt)


def _parse_error(resp: httpx.Response) -> NotifexError:
    code, message = f"http_{resp.status_code}", resp.reason_phrase or "error"
    request_id = resp.headers.get("x-request-id")
    retry_at: datetime | None = None
    details: list[Problem] = []
    try:
        body = resp.json() if len(resp.content) <= _MAX_ERROR_BYTES else None
    except ValueError:
        body = None
    e = body.get("error") if isinstance(body, dict) else None
    if isinstance(e, dict) and e.get("code"):
        code, message = str(e["code"]), str(e.get("message", ""))
        request_id = e.get("request_id") or request_id
        if e.get("retry_after"):
            retry_at = datetime.fromisoformat(str(e["retry_after"]).replace("Z", "+00:00"))
        details = [
            Problem(field=d.get("field", ""), message=d.get("message", ""), line=d.get("line"), column=d.get("column"))
            for d in e.get("details") or []
        ]
    return NotifexError(
        status=resp.status_code,
        code=code,
        message=message,
        request_id=request_id,
        retry_after=_retry_after(resp.headers.get("retry-after"), datetime.now(timezone.utc)),
        retry_at=retry_at,
        details=details,
    )
