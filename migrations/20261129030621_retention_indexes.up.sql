-- Retention indexes (ADR-016 §6). These tables exist already, so squawk wants
-- CREATE INDEX CONCURRENTLY, which can't run inside the transaction each
-- migration file runs in (cmd/migrate). There is no production data yet; before
-- production, migrations that index large tables need a non-transactional mode
-- (threat model R18).
-- create index "configsnapshot_created_at" to table: "config_snapshots"
-- squawk-ignore require-concurrent-index-creation
CREATE INDEX "configsnapshot_created_at" ON "config_snapshots" ("created_at");
-- create index "run_created_at" to table: "runs"
-- squawk-ignore require-concurrent-index-creation
CREATE INDEX "run_created_at" ON "runs" ("created_at");
-- create index "run_tenant_id_snapshot_hash" to table: "runs"
-- squawk-ignore require-concurrent-index-creation
CREATE INDEX "run_tenant_id_snapshot_hash" ON "runs" ("tenant_id", "snapshot_hash");
-- create index "runs_payload_unpurged" to table: "runs"
-- squawk-ignore require-concurrent-index-creation
CREATE INDEX "runs_payload_unpurged" ON "runs" ("created_at") WHERE ((purged_at IS NULL) AND (payload IS NOT NULL));
