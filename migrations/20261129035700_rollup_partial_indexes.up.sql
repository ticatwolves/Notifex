-- Hand-written (ADR-016 §1, §7): partial indexes on the partitioned tables
-- for the failure views. An index on a partitioned parent can't be built
-- CONCURRENTLY; building it on the parent creates it on every partition and
-- new partitions inherit it (same constraint as 20261128171200).
-- The daily error rollup recomputes today and yesterday from failed events:
-- this keeps that scan proportional to failures, not to all events.
-- squawk-ignore require-concurrent-index-creation
CREATE INDEX "notification_events_failed" ON "notification_events" ("created_at") WHERE "type" IN ('failed', 'rejected');
-- The failure drill-down lists an application's failed notifications with
-- one code, newest first.
-- squawk-ignore require-concurrent-index-creation
CREATE INDEX "notifications_failed_code" ON "notifications" ("tenant_id", "application_id", "last_error_code", "id") WHERE "status" = 'failed';
