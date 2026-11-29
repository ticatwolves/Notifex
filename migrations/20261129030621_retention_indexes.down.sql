-- reverse: create index "runs_payload_unpurged" to table: "runs"
DROP INDEX "runs_payload_unpurged";
-- reverse: create index "run_tenant_id_snapshot_hash" to table: "runs"
DROP INDEX "run_tenant_id_snapshot_hash";
-- reverse: create index "run_created_at" to table: "runs"
DROP INDEX "run_created_at";
-- reverse: create index "configsnapshot_created_at" to table: "config_snapshots"
DROP INDEX "configsnapshot_created_at";
