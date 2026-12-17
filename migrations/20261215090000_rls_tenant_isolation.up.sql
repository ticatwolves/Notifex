-- Row-level security: the fourth tenant-isolation layer (ADR-010, ADR-019 §5).
-- Hand-written (ent does not model roles, functions or policies).
--
-- Roles are NOLOGIN groups; login roles are members, created outside
-- migrations (Terraform / compose init / storetest) so no password is here.
--   notifex_app    : tenant-scoped. Every tenant-owned row it touches must
--                    match app.tenant_id, set per transaction by the store.
--   notifex_system : the named cross-tenant paths (tenantscope.Bypass) and
--                    the scheduler's jobs. Sees every row.
-- The table owner (the migration role) bypasses RLS: no FORCE, so services
-- still connecting as the owner are unaffected until their DATABASE_URL
-- switches to a notifex_app login (rollout by connection string).
DO $$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'notifex_app') THEN
    CREATE ROLE notifex_app NOLOGIN;
  END IF;
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'notifex_system') THEN
    CREATE ROLE notifex_system NOLOGIN;
  END IF;
END
$$;

GRANT USAGE ON SCHEMA public TO notifex_app, notifex_system;
GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA public TO notifex_app, notifex_system;
GRANT USAGE, SELECT ON ALL SEQUENCES IN SCHEMA public TO notifex_app, notifex_system;
-- The migration tool's bookkeeping is not the services' business. Guarded:
-- schema diffing replays migrations without the tool's table.
DO $$
BEGIN
  IF to_regclass('public.schema_migrations') IS NOT NULL THEN
    REVOKE ALL ON schema_migrations FROM notifex_app, notifex_system;
  END IF;
END
$$;
-- Tables and partitions created later by this role get the same grants.
ALTER DEFAULT PRIVILEGES IN SCHEMA public GRANT SELECT, INSERT, UPDATE, DELETE ON TABLES TO notifex_app, notifex_system;
ALTER DEFAULT PRIVILEGES IN SCHEMA public GRANT USAGE, SELECT ON SEQUENCES TO notifex_app, notifex_system;

-- The tenant of the current transaction. Raises instead of returning NULL,
-- so an unscoped query on a tenant table fails loudly rather than silently
-- seeing nothing (a relay that sees no rows would look healthy).
CREATE FUNCTION notifex_current_tenant() RETURNS uuid
LANGUAGE plpgsql STABLE PARALLEL SAFE
AS $$
DECLARE
  v text := current_setting('app.tenant_id', true);
BEGIN
  IF v IS NULL OR v = '' THEN
    RAISE EXCEPTION 'notifex: no tenant scope for a tenant-owned table' USING ERRCODE = '42501';
  END IF;
  RETURN v::uuid;
END
$$;
GRANT EXECUTE ON FUNCTION notifex_current_tenant() TO notifex_app, notifex_system;

ALTER TABLE "actions" ENABLE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON "actions" TO notifex_app
  USING (tenant_id = notifex_current_tenant()) WITH CHECK (tenant_id = notifex_current_tenant());
CREATE POLICY system_all ON "actions" TO notifex_system USING (true) WITH CHECK (true);

ALTER TABLE "alert_rules" ENABLE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON "alert_rules" TO notifex_app
  USING (tenant_id = notifex_current_tenant()) WITH CHECK (tenant_id = notifex_current_tenant());
CREATE POLICY system_all ON "alert_rules" TO notifex_system USING (true) WITH CHECK (true);

ALTER TABLE "api_keys" ENABLE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON "api_keys" TO notifex_app
  USING (tenant_id = notifex_current_tenant()) WITH CHECK (tenant_id = notifex_current_tenant());
CREATE POLICY system_all ON "api_keys" TO notifex_system USING (true) WITH CHECK (true);

ALTER TABLE "applications" ENABLE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON "applications" TO notifex_app
  USING (tenant_id = notifex_current_tenant()) WITH CHECK (tenant_id = notifex_current_tenant());
CREATE POLICY system_all ON "applications" TO notifex_system USING (true) WITH CHECK (true);

ALTER TABLE "brand_profiles" ENABLE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON "brand_profiles" TO notifex_app
  USING (tenant_id = notifex_current_tenant()) WITH CHECK (tenant_id = notifex_current_tenant());
CREATE POLICY system_all ON "brand_profiles" TO notifex_system USING (true) WITH CHECK (true);

ALTER TABLE "channel_credentials" ENABLE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON "channel_credentials" TO notifex_app
  USING (tenant_id = notifex_current_tenant()) WITH CHECK (tenant_id = notifex_current_tenant());
CREATE POLICY system_all ON "channel_credentials" TO notifex_system USING (true) WITH CHECK (true);

ALTER TABLE "config_snapshots" ENABLE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON "config_snapshots" TO notifex_app
  USING (tenant_id = notifex_current_tenant()) WITH CHECK (tenant_id = notifex_current_tenant());
CREATE POLICY system_all ON "config_snapshots" TO notifex_system USING (true) WITH CHECK (true);

ALTER TABLE "dispatch_outbox" ENABLE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON "dispatch_outbox" TO notifex_app
  USING (tenant_id = notifex_current_tenant()) WITH CHECK (tenant_id = notifex_current_tenant());
CREATE POLICY system_all ON "dispatch_outbox" TO notifex_system USING (true) WITH CHECK (true);

ALTER TABLE "environments" ENABLE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON "environments" TO notifex_app
  USING (tenant_id = notifex_current_tenant()) WITH CHECK (tenant_id = notifex_current_tenant());
CREATE POLICY system_all ON "environments" TO notifex_system USING (true) WITH CHECK (true);

ALTER TABLE "error_rollups_daily" ENABLE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON "error_rollups_daily" TO notifex_app
  USING (tenant_id = notifex_current_tenant()) WITH CHECK (tenant_id = notifex_current_tenant());
CREATE POLICY system_all ON "error_rollups_daily" TO notifex_system USING (true) WITH CHECK (true);

ALTER TABLE "idempotency_records" ENABLE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON "idempotency_records" TO notifex_app
  USING (tenant_id = notifex_current_tenant()) WITH CHECK (tenant_id = notifex_current_tenant());
CREATE POLICY system_all ON "idempotency_records" TO notifex_system USING (true) WITH CHECK (true);

ALTER TABLE "invitations" ENABLE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON "invitations" TO notifex_app
  USING (tenant_id = notifex_current_tenant()) WITH CHECK (tenant_id = notifex_current_tenant());
CREATE POLICY system_all ON "invitations" TO notifex_system USING (true) WITH CHECK (true);

ALTER TABLE "memberships" ENABLE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON "memberships" TO notifex_app
  USING (tenant_id = notifex_current_tenant()) WITH CHECK (tenant_id = notifex_current_tenant());
CREATE POLICY system_all ON "memberships" TO notifex_system USING (true) WITH CHECK (true);

ALTER TABLE "notification_events" ENABLE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON "notification_events" TO notifex_app
  USING (tenant_id = notifex_current_tenant()) WITH CHECK (tenant_id = notifex_current_tenant());
CREATE POLICY system_all ON "notification_events" TO notifex_system USING (true) WITH CHECK (true);

ALTER TABLE "notification_rollups_daily" ENABLE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON "notification_rollups_daily" TO notifex_app
  USING (tenant_id = notifex_current_tenant()) WITH CHECK (tenant_id = notifex_current_tenant());
CREATE POLICY system_all ON "notification_rollups_daily" TO notifex_system USING (true) WITH CHECK (true);

ALTER TABLE "notification_rollups_hourly" ENABLE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON "notification_rollups_hourly" TO notifex_app
  USING (tenant_id = notifex_current_tenant()) WITH CHECK (tenant_id = notifex_current_tenant());
CREATE POLICY system_all ON "notification_rollups_hourly" TO notifex_system USING (true) WITH CHECK (true);

ALTER TABLE "notifications" ENABLE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON "notifications" TO notifex_app
  USING (tenant_id = notifex_current_tenant()) WITH CHECK (tenant_id = notifex_current_tenant());
CREATE POLICY system_all ON "notifications" TO notifex_system USING (true) WITH CHECK (true);

ALTER TABLE "platform_sms_usage" ENABLE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON "platform_sms_usage" TO notifex_app
  USING (tenant_id = notifex_current_tenant()) WITH CHECK (tenant_id = notifex_current_tenant());
CREATE POLICY system_all ON "platform_sms_usage" TO notifex_system USING (true) WITH CHECK (true);

ALTER TABLE "policies" ENABLE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON "policies" TO notifex_app
  USING (tenant_id = notifex_current_tenant()) WITH CHECK (tenant_id = notifex_current_tenant());
CREATE POLICY system_all ON "policies" TO notifex_system USING (true) WITH CHECK (true);

ALTER TABLE "runs" ENABLE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON "runs" TO notifex_app
  USING (tenant_id = notifex_current_tenant()) WITH CHECK (tenant_id = notifex_current_tenant());
CREATE POLICY system_all ON "runs" TO notifex_system USING (true) WITH CHECK (true);

ALTER TABLE "scheduled_dispatch" ENABLE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON "scheduled_dispatch" TO notifex_app
  USING (tenant_id = notifex_current_tenant()) WITH CHECK (tenant_id = notifex_current_tenant());
CREATE POLICY system_all ON "scheduled_dispatch" TO notifex_system USING (true) WITH CHECK (true);

ALTER TABLE "sender_reputation" ENABLE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON "sender_reputation" TO notifex_app
  USING (tenant_id = notifex_current_tenant()) WITH CHECK (tenant_id = notifex_current_tenant());
CREATE POLICY system_all ON "sender_reputation" TO notifex_system USING (true) WITH CHECK (true);

ALTER TABLE "templates" ENABLE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON "templates" TO notifex_app
  USING (tenant_id = notifex_current_tenant()) WITH CHECK (tenant_id = notifex_current_tenant());
CREATE POLICY system_all ON "templates" TO notifex_system USING (true) WITH CHECK (true);

ALTER TABLE "usage_daily" ENABLE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON "usage_daily" TO notifex_app
  USING (tenant_id = notifex_current_tenant()) WITH CHECK (tenant_id = notifex_current_tenant());
CREATE POLICY system_all ON "usage_daily" TO notifex_system USING (true) WITH CHECK (true);

ALTER TABLE "usage_records" ENABLE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON "usage_records" TO notifex_app
  USING (tenant_id = notifex_current_tenant()) WITH CHECK (tenant_id = notifex_current_tenant());
CREATE POLICY system_all ON "usage_records" TO notifex_system USING (true) WITH CHECK (true);

ALTER TABLE "vendor_events" ENABLE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON "vendor_events" TO notifex_app
  USING (tenant_id = notifex_current_tenant()) WITH CHECK (tenant_id = notifex_current_tenant());
CREATE POLICY system_all ON "vendor_events" TO notifex_system USING (true) WITH CHECK (true);

ALTER TABLE "workflows" ENABLE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON "workflows" TO notifex_app
  USING (tenant_id = notifex_current_tenant()) WITH CHECK (tenant_id = notifex_current_tenant());
CREATE POLICY system_all ON "workflows" TO notifex_system USING (true) WITH CHECK (true);

-- audit_events: tenant_id is NULL for user-level and platform events. The
-- app role reads only its tenant's rows and may append NULL-tenant events
-- (CASE fixes the evaluation order, so they need no scope).
ALTER TABLE "audit_events" ENABLE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation_read ON "audit_events" FOR SELECT TO notifex_app
  USING (tenant_id = notifex_current_tenant());
CREATE POLICY tenant_isolation_append ON "audit_events" FOR INSERT TO notifex_app
  WITH CHECK (CASE WHEN tenant_id IS NULL THEN true ELSE tenant_id = notifex_current_tenant() END);
CREATE POLICY system_all ON "audit_events" TO notifex_system USING (true) WITH CHECK (true);
