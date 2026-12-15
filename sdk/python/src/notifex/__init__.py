"""Notifex client: trigger workflows and follow their runs (ADR-018).

from notifex import Notifex, Recipient

with Notifex(base_url="https://api.example.com") as client:  # key from $NOTIFEX_API_KEY
    res = client.trigger("order_shipped", [Recipient(id="u_42", email="a@example.com")], payload={"order_id": "A123"})
    for n in res.rejected:
        print(n.channel, n.error.code if n.error else "")
"""

from ._client import AsyncNotifex, Notifex
from ._core import ENV_API_KEY, ENV_BASE_URL, VERSION, RetryPolicy
from ._errors import ErrorCode, NotifexConfigError, NotifexError, NotifexNetworkError, Problem
from ._types import (
    Counts,
    ErrorDetail,
    Notification,
    NotificationEvent,
    NotificationResult,
    Recipient,
    Run,
    RunPage,
    RunSummary,
    TriggerResult,
    WhoAmI,
    Workflow,
)

__version__ = VERSION
__all__ = [
    "ENV_API_KEY",
    "ENV_BASE_URL",
    "VERSION",
    "AsyncNotifex",
    "Counts",
    "ErrorCode",
    "ErrorDetail",
    "Notifex",
    "NotifexConfigError",
    "NotifexError",
    "NotifexNetworkError",
    "Notification",
    "NotificationEvent",
    "NotificationResult",
    "Problem",
    "Recipient",
    "RetryPolicy",
    "Run",
    "RunPage",
    "RunSummary",
    "TriggerResult",
    "WhoAmI",
    "Workflow",
]
