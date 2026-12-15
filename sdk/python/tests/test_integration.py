"""Every operation against a running API with mock vendors: `make sdk-python-integration` (needs `make dev`).
Uses the seeded "order_shipped" workflow. Skipped unless NOTIFEX_API_URL and NOTIFEX_API_KEY are set."""

from __future__ import annotations

import os
import time
from datetime import datetime, timedelta, timezone

import pytest

from notifex import AsyncNotifex, ErrorCode, Notifex, NotifexError, Recipient

pytestmark = pytest.mark.skipif(
    not (os.environ.get("NOTIFEX_API_KEY") and os.environ.get("NOTIFEX_API_URL")),
    reason="set NOTIFEX_API_URL and NOTIFEX_API_KEY (make sdk-python-integration)",
)

PAYLOAD = {"order_id": "SDK-PY-1", "tracking_url": "https://example.test/t"}


def test_every_operation_sync() -> None:
    with Notifex() as c:
        assert len(c.whoami().api_key_prefix) == 12
        assert c.get_workflow("order_shipped").status == "active"
        with pytest.raises(NotifexError) as e:
            c.get_workflow("no_such_workflow")
        assert e.value.code == ErrorCode.WORKFLOW_NOT_FOUND

        recipients = [Recipient(id="with-email", email="sdk-py@example.test"), Recipient(id="no-address")]
        res = c.trigger("order_shipped", recipients, payload=PAYLOAD, channels=["email"])
        assert [(n.recipient_ref, n.error.code if n.error else None) for n in res.rejected] == [
            ("no-address", "recipient_missing")
        ]
        again = c.trigger(
            "order_shipped", recipients, payload=PAYLOAD, channels=["email"], idempotency_key=res.idempotency_key
        )
        assert again.run_id == res.run_id

        sent_id = None
        # Longer than the queue's 60 s visibility timeout: right after a dispatcher restart,
        # a message handed to the dead consumer's long poll reappears only then.
        for _ in range(120):
            run = c.get_run(res.run_id)
            assert run.source == "sdk:python"
            sent_id = next(
                (
                    n.id
                    for n in run.notifications
                    if n.recipient_ref == "with-email" and n.status in ("sent", "delivered")
                ),
                None,
            )
            if sent_id:
                break
            time.sleep(1)
        assert sent_id, "sent within 120 s"
        n = c.get_notification(sent_id)
        assert n.recipient_masked and n.events

        assert any(r.id == res.run_id for r in c.list_runs(workflow="order_shipped", limit=50).runs)

        later = datetime.now(timezone.utc) + timedelta(hours=1)
        sched = c.trigger(
            "order_shipped",
            [Recipient(email="later@example.test")],
            payload=PAYLOAD,
            channels=["email"],
            schedule_at=later,
        )
        for _ in range(2):
            assert c.cancel_run(sched.run_id).status == "canceled"

        failed = next(x for x in res.notifications if x.error)
        assert c.replay_notification(failed.id).replay_of == failed.id


async def test_async_trigger_and_read() -> None:
    async with AsyncNotifex() as c:
        res = await c.trigger(
            "order_shipped", [Recipient(email="sdk-py-async@example.test")], payload=PAYLOAD, channels=["email"]
        )
        run = await c.get_run(res.run_id)
        assert run.source == "sdk:python"
        assert run.id == res.run_id
