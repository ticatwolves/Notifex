-- Run-status finalizer and console run lists (ADR-016 §3, §7). runs exists
-- already, so squawk wants CREATE INDEX CONCURRENTLY, which can't run inside
-- the transaction each migration file runs in (cmd/migrate); there is no
-- production data yet (threat model R18).
-- create index "run_tenant_id_application_id_id" to table: "runs"
-- squawk-ignore require-concurrent-index-creation
CREATE INDEX "run_tenant_id_application_id_id" ON "runs" ("tenant_id", "application_id", "id");
-- create index "runs_unsettled" to table: "runs"
-- squawk-ignore require-concurrent-index-creation
CREATE INDEX "runs_unsettled" ON "runs" ("id") WHERE ((status)::text = ANY ((ARRAY['accepted'::character varying, 'processing'::character varying])::text[]));
