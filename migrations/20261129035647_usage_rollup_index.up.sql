-- Usage rollup (ADR-016 §7). usage_records exists, so squawk wants
-- CREATE INDEX CONCURRENTLY, which can't run inside the transaction each
-- migration runs in (threat model R18).
-- create index "usagerecord_billable_at" to table: "usage_records"
-- squawk-ignore require-concurrent-index-creation
CREATE INDEX "usagerecord_billable_at" ON "usage_records" ("billable_at");
