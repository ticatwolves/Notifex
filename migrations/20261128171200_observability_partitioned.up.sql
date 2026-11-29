-- Hand-written (ADR-016 §2): rollup dimensions on notification_events and
-- workflow_key / replay_of on notifications. ADD COLUMN with no default (or a
-- constant default) is metadata-only on Postgres 11+: no table rewrite, and it
-- applies to every partition through the parent.
ALTER TABLE "notification_events"
  ADD COLUMN "application_id" uuid NULL,
  ADD COLUMN "environment_id" uuid NULL,
  ADD COLUMN "workflow_key" character varying NULL,
  ADD COLUMN "channel" character varying NULL;
ALTER TABLE "notifications"
  ADD COLUMN "workflow_key" character varying NOT NULL DEFAULT '',
  ADD COLUMN "replay_of" uuid NULL;
-- The rollup job scans recent hours of events (ADR-016 §1). BRIN suits
-- append-only, time-ordered partitions and stays tiny. An index on a
-- partitioned parent can't be built CONCURRENTLY; building it on the parent
-- creates it on every partition and new partitions inherit it (see the
-- 20261128094500 migration for the same constraint).
-- squawk-ignore require-concurrent-index-creation
CREATE INDEX "notification_events_created_brin" ON "notification_events" USING brin ("created_at");
