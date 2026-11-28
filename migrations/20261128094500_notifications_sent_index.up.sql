-- Hand-written (ADR-015 §4): the sent_unconfirmed sweeper's work list.
-- Notifications billed on delivery that are still `sent`, by last update.
-- An index on a partitioned parent can't be built CONCURRENTLY (Postgres
-- limitation); building it on the parent creates it on every partition, and
-- new daily partitions inherit it. The table is append-only by day and holds
-- no production data yet; once it does, build per partition with
-- CREATE INDEX CONCURRENTLY + ALTER INDEX ... ATTACH PARTITION instead.
-- squawk-ignore require-concurrent-index-creation
CREATE INDEX "notifications_sent_unconfirmed" ON "notifications" ("updated_at") WHERE "status" = 'sent' AND "billing_basis" = 'delivered';
