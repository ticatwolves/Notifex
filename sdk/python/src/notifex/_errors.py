"""Errors raised by the client."""

from __future__ import annotations

from dataclasses import dataclass
from datetime import datetime


class ErrorCode:
    """Error codes callers commonly branch on (docs/03 Error codes)."""

    VALIDATION_FAILED = "validation_failed"
    UNAUTHENTICATED = "unauthenticated"
    FORBIDDEN = "forbidden"
    WORKFLOW_NOT_FOUND = "workflow_not_found"
    WORKFLOW_NOT_ACTIVE = "workflow_not_active"
    WORKFLOW_NOT_EXPOSED = "workflow_not_exposed"
    IDEMPOTENCY_CONFLICT = "idempotency_conflict"
    SCHEDULE_HORIZON_EXCEEDED = "schedule_horizon_exceeded"
    NOT_FOUND = "not_found"
    CONFLICT = "conflict"
    PAYLOAD_EXPIRED = "payload_expired"
    RATE_LIMITED = "rate_limited"
    PLATFORM_SMS_DAILY_LIMIT = "platform_sms_daily_limit"
    UNAVAILABLE = "unavailable"


@dataclass(frozen=True)
class Problem:
    """One issue located in a template (template_invalid)."""

    field: str
    message: str
    line: int | None = None
    column: int | None = None


class NotifexError(Exception):
    """An error answer from the API."""

    def __init__(
        self,
        *,
        status: int,
        code: str,
        message: str,
        request_id: str | None = None,
        retry_after: float | None = None,
        retry_at: datetime | None = None,
        details: list[Problem] | None = None,
    ) -> None:
        suffix = f" (request {request_id})" if request_id else ""
        super().__init__(f"notifex: {status} {code}: {message}{suffix}")
        self.status = status
        self.code = code
        self.message = message
        self.request_id = request_id
        #: The wait the API asked for (Retry-After), in seconds.
        self.retry_after = retry_after
        #: When a per-notification limit resets (retry_after in the body).
        self.retry_at = retry_at
        self.details = details or []


class NotifexNetworkError(Exception):
    """No answer from the API: a network failure or a timeout. ``__cause__`` holds the original."""


class NotifexConfigError(ValueError):
    """A missing or unsafe setting, or input caught before any request."""


__all__ = ["ErrorCode", "NotifexConfigError", "NotifexError", "NotifexNetworkError", "Problem"]
