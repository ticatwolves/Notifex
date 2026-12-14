"""Typed inputs and results, and their mapping to and from the API's JSON."""

from __future__ import annotations

from dataclasses import dataclass, field
from datetime import datetime, timezone
from typing import Any


@dataclass(frozen=True)
class Recipient:
    """One addressee. Give the fields the workflow's channels need."""

    id: str | None = None  #: your reference, echoed back
    email: str | None = None  #: email and Outlook
    phone: str | None = None  #: SMS, E.164
    whatsapp: str | None = None  #: WhatsApp, E.164
    push_tokens: list[str] = field(default_factory=list)  #: push, up to 10
    slack_user: str | None = None  #: Slack user id
    locale: str | None = None  #: template locale, e.g. "en-IN"
    timezone: str | None = None  #: IANA zone for quiet hours

    def to_wire(self) -> dict[str, Any]:
        out: dict[str, Any] = {
            k: v
            for k, v in {
                "id": self.id,
                "email": self.email,
                "phone": self.phone,
                "whatsapp": self.whatsapp,
                "slack_user": self.slack_user,
                "locale": self.locale,
                "timezone": self.timezone,
            }.items()
            if v is not None
        }
        if self.push_tokens:
            out["push_tokens"] = list(self.push_tokens)
        return out


@dataclass(frozen=True)
class ErrorDetail:
    """Why one notification was rejected at accept, or failed."""

    code: str
    message: str
    retry_at: datetime | None = None  #: when a limit resets (platform_sms_daily_limit)


@dataclass(frozen=True)
class NotificationResult:
    id: str
    channel: str
    status: str
    recipient_ref: str | None = None
    error: ErrorDetail | None = None  #: set when it was rejected at accept or failed


@dataclass(frozen=True)
class TriggerResult:
    """The accepted run. Each notification is decided on its own: check ``rejected``."""

    run_id: str
    status: str
    notifications: list[NotificationResult]
    idempotency_key: str  #: the key sent, generated if you gave none

    @property
    def rejected(self) -> list[NotificationResult]:
        """Notifications refused at accept; the others go out."""
        return [n for n in self.notifications if n.error is not None]


@dataclass(frozen=True)
class Counts:
    total: int
    pending: int
    sent: int
    delivered: int
    failed: int
    canceled: int
    other: int


@dataclass(frozen=True)
class Run:
    id: str
    workflow: str
    status: str
    source: str
    created_at: datetime
    notifications: list[NotificationResult]
    schedule_at: datetime | None = None
    terminal_at: datetime | None = None
    counts: Counts | None = None


@dataclass(frozen=True)
class RunSummary:
    id: str
    workflow: str
    status: str
    source: str
    created_at: datetime
    counts: Counts
    environment: str | None = None
    schedule_at: datetime | None = None
    terminal_at: datetime | None = None


@dataclass(frozen=True)
class RunPage:
    runs: list[RunSummary]
    next_cursor: str | None = None  #: None on the last page


@dataclass(frozen=True)
class NotificationEvent:
    type: str
    at: datetime
    detail: dict[str, Any] | None = None  #: redacted; never recipient data


@dataclass(frozen=True)
class Notification:
    """A notification with its timeline. The recipient is masked; payload and content are never returned."""

    id: str
    run_id: str
    channel: str
    status: str
    recipient_masked: str
    attempt: int
    payload_expired: bool  #: the payload was purged; replay is no longer possible
    created_at: datetime
    events: list[NotificationEvent]
    recipient_ref: str | None = None
    replay_of: str | None = None
    last_error: ErrorDetail | None = None
    terminal_at: datetime | None = None


@dataclass(frozen=True)
class Workflow:
    """A workflow as callers see it: no ids, no template content."""

    key: str
    name: str
    status: str
    channels: list[str]  #: of enabled actions
    exposed_to_terraform: bool
    description: str | None = None
    payload_schema: dict[str, Any] | None = None


@dataclass(frozen=True)
class WhoAmI:
    tenant_id: str
    application_id: str
    environment_id: str
    environment: str
    api_key_id: str
    api_key_prefix: str
    scopes: list[str]


# ---- parsing the API's JSON (internal)


def _dt(v: Any) -> datetime | None:
    if not v:
        return None
    # Python 3.10's fromisoformat doesn't accept "Z".
    return datetime.fromisoformat(str(v).replace("Z", "+00:00"))


def _req_dt(v: Any) -> datetime:
    d = _dt(v)
    if d is None:
        raise ValueError("missing timestamp")
    return d


def error_detail(d: dict[str, Any] | None) -> ErrorDetail | None:
    if not d:
        return None
    return ErrorDetail(code=d["code"], message=d["message"], retry_at=_dt(d.get("retry_after")))


def notification_refs(items: list[dict[str, Any]]) -> list[NotificationResult]:
    return [
        NotificationResult(
            id=n["id"],
            channel=n["channel"],
            status=n["status"],
            recipient_ref=n.get("recipient_ref"),
            error=error_detail(n.get("error")),
        )
        for n in items
    ]


def counts(d: dict[str, Any]) -> Counts:
    return Counts(
        total=d["total"],
        pending=d["pending"],
        sent=d["sent"],
        delivered=d["delivered"],
        failed=d["failed"],
        canceled=d["canceled"],
        other=d["other"],
    )


def run(d: dict[str, Any]) -> Run:
    return Run(
        id=d["id"],
        workflow=d["workflow"],
        status=d["status"],
        source=d["source"],
        created_at=_req_dt(d["created_at"]),
        notifications=notification_refs(d["notifications"]),
        schedule_at=_dt(d.get("schedule_at")),
        terminal_at=_dt(d.get("terminal_at")),
        counts=counts(d["counts"]) if d.get("counts") else None,
    )


def run_summary(d: dict[str, Any]) -> RunSummary:
    return RunSummary(
        id=d["id"],
        workflow=d["workflow"],
        status=d["status"],
        source=d["source"],
        created_at=_req_dt(d["created_at"]),
        counts=counts(d["counts"]),
        environment=d.get("environment"),
        schedule_at=_dt(d.get("schedule_at")),
        terminal_at=_dt(d.get("terminal_at")),
    )


def notification(d: dict[str, Any]) -> Notification:
    return Notification(
        id=d["id"],
        run_id=d["run_id"],
        channel=d["channel"],
        status=d["status"],
        recipient_masked=d["recipient_masked"],
        attempt=d["attempt"],
        payload_expired=d["payload_expired"],
        created_at=_req_dt(d["created_at"]),
        events=[NotificationEvent(type=e["type"], at=_req_dt(e["at"]), detail=e.get("detail")) for e in d["events"]],
        recipient_ref=d.get("recipient_ref"),
        replay_of=d.get("replay_of"),
        last_error=error_detail(d.get("last_error")),
        terminal_at=_dt(d.get("terminal_at")),
    )


def workflow(d: dict[str, Any]) -> Workflow:
    return Workflow(
        key=d["key"],
        name=d["name"],
        status=d["status"],
        channels=list(d["channels"]),
        exposed_to_terraform=d["exposed_to_terraform"],
        description=d.get("description"),
        payload_schema=d.get("payload_schema"),
    )


def whoami(d: dict[str, Any]) -> WhoAmI:
    return WhoAmI(
        tenant_id=d["tenant_id"],
        application_id=d["application_id"],
        environment_id=d["environment_id"],
        environment=d["environment"],
        api_key_id=d["api_key_id"],
        api_key_prefix=d["api_key_prefix"],
        scopes=list(d["scopes"]),
    )


def rfc3339(d: datetime) -> str:
    """UTC with a Z suffix; naive datetimes are taken as UTC."""
    if d.tzinfo is None:
        d = d.replace(tzinfo=timezone.utc)
    return d.astimezone(timezone.utc).isoformat().replace("+00:00", "Z")
