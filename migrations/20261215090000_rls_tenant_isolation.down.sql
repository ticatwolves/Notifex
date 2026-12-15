-- Reverses the policies, function and grants. The roles stay: they are
-- cluster-wide and login roles may still be members of them.

DROP POLICY IF EXISTS tenant_isolation ON "actions";
DROP POLICY IF EXISTS system_all ON "actions";
ALTER TABLE "actions" DISABLE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS tenant_isolation ON "alert_rules";
DROP POLICY IF EXISTS system_all ON "alert_rules";
ALTER TABLE "alert_rules" DISABLE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS tenant_isolation ON "api_keys";
DROP POLICY IF EXISTS system_all ON "api_keys";
ALTER TABLE "api_keys" DISABLE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS tenant_isolation ON "applications";
DROP POLICY IF EXISTS system_all ON "applications";
ALTER TABLE "applications" DISABLE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS tenant_isolation ON "brand_profiles";
DROP POLICY IF EXISTS system_all ON "brand_profiles";
ALTER TABLE "brand_profiles" DISABLE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS tenant_isolation ON "channel_credentials";
DROP POLICY IF EXISTS system_all ON "channel_credentials";
ALTER TABLE "channel_credentials" DISABLE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS tenant_isolation ON "config_snapshots";
DROP POLICY IF EXISTS system_all ON "config_snapshots";
ALTER TABLE "config_snapshots" DISABLE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS tenant_isolation ON "dispatch_outbox";
DROP POLICY IF EXISTS system_all ON "dispatch_outbox";
ALTER TABLE "dispatch_outbox" DISABLE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS tenant_isolation ON "environments";
DROP POLICY IF EXISTS system_all ON "environments";
ALTER TABLE "environments" DISABLE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS tenant_isolation ON "error_rollups_daily";
DROP POLICY IF EXISTS system_all ON "error_rollups_daily";
ALTER TABLE "error_rollups_daily" DISABLE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS tenant_isolation ON "idempotency_records";
DROP POLICY IF EXISTS system_all ON "idempotency_records";
ALTER TABLE "idempotency_records" DISABLE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS tenant_isolation ON "invitations";
DROP POLICY IF EXISTS system_all ON "invitations";
ALTER TABLE "invitations" DISABLE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS tenant_isolation ON "memberships";
DROP POLICY IF EXISTS system_all ON "memberships";
ALTER TABLE "memberships" DISABLE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS tenant_isolation ON "notification_events";
DROP POLICY IF EXISTS system_all ON "notification_events";
ALTER TABLE "notification_events" DISABLE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS tenant_isolation ON "notification_rollups_daily";
DROP POLICY IF EXISTS system_all ON "notification_rollups_daily";
ALTER TABLE "notification_rollups_daily" DISABLE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS tenant_isolation ON "notification_rollups_hourly";
DROP POLICY IF EXISTS system_all ON "notification_rollups_hourly";
ALTER TABLE "notification_rollups_hourly" DISABLE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS tenant_isolation ON "notifications";
DROP POLICY IF EXISTS system_all ON "notifications";
ALTER TABLE "notifications" DISABLE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS tenant_isolation ON "platform_sms_usage";
DROP POLICY IF EXISTS system_all ON "platform_sms_usage";
ALTER TABLE "platform_sms_usage" DISABLE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS tenant_isolation ON "policies";
DROP POLICY IF EXISTS system_all ON "policies";
ALTER TABLE "policies" DISABLE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS tenant_isolation ON "runs";
DROP POLICY IF EXISTS system_all ON "runs";
ALTER TABLE "runs" DISABLE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS tenant_isolation ON "scheduled_dispatch";
DROP POLICY IF EXISTS system_all ON "scheduled_dispatch";
ALTER TABLE "scheduled_dispatch" DISABLE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS tenant_isolation ON "sender_reputation";
DROP POLICY IF EXISTS system_all ON "sender_reputation";
ALTER TABLE "sender_reputation" DISABLE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS tenant_isolation ON "templates";
DROP POLICY IF EXISTS system_all ON "templates";
ALTER TABLE "templates" DISABLE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS tenant_isolation ON "usage_daily";
DROP POLICY IF EXISTS system_all ON "usage_daily";
ALTER TABLE "usage_daily" DISABLE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS tenant_isolation ON "usage_records";
DROP POLICY IF EXISTS system_all ON "usage_records";
ALTER TABLE "usage_records" DISABLE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS tenant_isolation ON "vendor_events";
DROP POLICY IF EXISTS system_all ON "vendor_events";
ALTER TABLE "vendor_events" DISABLE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS tenant_isolation ON "workflows";
DROP POLICY IF EXISTS system_all ON "workflows";
ALTER TABLE "workflows" DISABLE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS tenant_isolation_read ON "audit_events";
DROP POLICY IF EXISTS tenant_isolation_append ON "audit_events";
DROP POLICY IF EXISTS system_all ON "audit_events";
ALTER TABLE "audit_events" DISABLE ROW LEVEL SECURITY;

DROP FUNCTION IF EXISTS notifex_current_tenant();
ALTER DEFAULT PRIVILEGES IN SCHEMA public REVOKE SELECT, INSERT, UPDATE, DELETE ON TABLES FROM notifex_app, notifex_system;
ALTER DEFAULT PRIVILEGES IN SCHEMA public REVOKE USAGE, SELECT ON SEQUENCES FROM notifex_app, notifex_system;
REVOKE ALL ON ALL SEQUENCES IN SCHEMA public FROM notifex_app, notifex_system;
REVOKE ALL ON ALL TABLES IN SCHEMA public FROM notifex_app, notifex_system;
REVOKE USAGE ON SCHEMA public FROM notifex_app, notifex_system;
