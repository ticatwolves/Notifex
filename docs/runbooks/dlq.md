# DLQ not empty

**Alarm:** `notifex-<env>-<channel>-dlq-not-empty` (page). A message reached
a channel's dead-letter queue: it was received 5 times without being
deleted (`maxReceiveCount = 5`). Deferrals republish and never count
(ADR-019 §3), so this means the dispatcher repeatedly failed to finish
handling the message, or crashed while holding it.

**What's at risk:** the one notification the message names. Messages carry
IDs only (tenant, run, notification, channel, attempt), never content, so
reading them is safe and leaks nothing.

## Diagnose

1. Peek at the messages without consuming them for long:
   ```bash
   aws sqs receive-message --queue-url <dlq url> --max-number-of-messages 10 --visibility-timeout 30 --attribute-names All
   ```
2. For each, look up the notification in the dispatcher logs
   (`notification_id`) and its timeline in the console (operator view).
   Common causes:
   - the dispatcher crashed or was killed mid-send, five times (look for
     restarts of the dispatcher service at those times);
   - a database error on recording the outcome (the message is left for
     redelivery on purpose);
   - a poison message: unparseable, so the dispatcher drops it at once
     (`dispatch-poison` ticket); one in a DLQ means it was published by
     something other than Notifex.
3. Check the notification's status: if it is already `sent` or `delivered`,
   the DLQ copy is a duplicate and can be deleted.

## Fix and redrive

Fix the cause first (roll back, restore the database, scale). Then move the
messages back to the source queue. Redelivery is safe: the dispatcher's
claim is a conditional status update with a lease, so a notification
already sent is never sent again (ADR-004).

```bash
aws sqs start-message-move-task --source-arn <dlq arn> --destination-arn <dispatch queue arn>
aws sqs list-message-move-tasks --source-arn <dlq arn>
```

Delete a message only when its notification is already terminal, or after
recording why it can't be sent. The alarm clears when the DLQ is empty.
