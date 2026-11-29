-- create "alert_rules" table
CREATE TABLE "alert_rules" ("id" uuid NOT NULL, "tenant_id" uuid NOT NULL, "created_at" timestamptz NOT NULL, "updated_at" timestamptz NOT NULL, "application_id" uuid NOT NULL, "name" character varying NOT NULL, "metric" character varying NOT NULL, "threshold" double precision NOT NULL, "window_minutes" bigint NOT NULL, "cooldown_minutes" bigint NOT NULL DEFAULT 60, "filter_workflow" character varying NULL, "filter_channel" character varying NULL, "workflow" character varying NOT NULL, "enabled" boolean NOT NULL DEFAULT true, "state" character varying NOT NULL DEFAULT 'ok', "last_fired_at" timestamptz NULL, "last_evaluated_at" timestamptz NULL, "last_value" double precision NULL, PRIMARY KEY ("id"), CONSTRAINT "alert_rules_tenant_fk" FOREIGN KEY ("tenant_id") REFERENCES "tenants" ("id") ON UPDATE NO ACTION ON DELETE RESTRICT, CONSTRAINT "alert_rules_application_fk" FOREIGN KEY ("tenant_id", "application_id") REFERENCES "applications" ("tenant_id", "id") ON UPDATE NO ACTION ON DELETE CASCADE);
-- create index "alertrule_enabled" to table: "alert_rules"
CREATE INDEX "alertrule_enabled" ON "alert_rules" ("enabled");
-- create index "alertrule_tenant_id_application_id" to table: "alert_rules"
CREATE INDEX "alertrule_tenant_id_application_id" ON "alert_rules" ("tenant_id", "application_id");
-- create "error_rollups_daily" table
CREATE TABLE "error_rollups_daily" ("id" uuid NOT NULL, "tenant_id" uuid NOT NULL, "application_id" uuid NOT NULL, "environment_id" uuid NOT NULL, "workflow_key" character varying NOT NULL, "channel" character varying NOT NULL, "day" timestamptz NOT NULL, "code" character varying NOT NULL, "count" bigint NOT NULL DEFAULT 0, "computed_at" timestamptz NOT NULL, PRIMARY KEY ("id"), CONSTRAINT "error_rollups_daily_tenant_fk" FOREIGN KEY ("tenant_id") REFERENCES "tenants" ("id") ON UPDATE NO ACTION ON DELETE RESTRICT);
-- create index "error_rollups_daily_key" to table: "error_rollups_daily"
CREATE UNIQUE INDEX "error_rollups_daily_key" ON "error_rollups_daily" ("tenant_id", "application_id", "environment_id", "workflow_key", "channel", "day", "code");
-- create index "errorrollupdaily_day" to table: "error_rollups_daily"
CREATE INDEX "errorrollupdaily_day" ON "error_rollups_daily" ("day");
-- create index "errorrollupdaily_tenant_id_application_id_day" to table: "error_rollups_daily"
CREATE INDEX "errorrollupdaily_tenant_id_application_id_day" ON "error_rollups_daily" ("tenant_id", "application_id", "day");
-- create "notification_rollups_daily" table
CREATE TABLE "notification_rollups_daily" ("id" uuid NOT NULL, "tenant_id" uuid NOT NULL, "application_id" uuid NOT NULL, "environment_id" uuid NOT NULL, "workflow_key" character varying NOT NULL, "channel" character varying NOT NULL, "day" timestamptz NOT NULL, "accepted" bigint NOT NULL DEFAULT 0, "sent" bigint NOT NULL DEFAULT 0, "delivered" bigint NOT NULL DEFAULT 0, "failed" bigint NOT NULL DEFAULT 0, "sent_unconfirmed" bigint NOT NULL DEFAULT 0, "expired" bigint NOT NULL DEFAULT 0, "canceled" bigint NOT NULL DEFAULT 0, "deferred" bigint NOT NULL DEFAULT 0, "retrying" bigint NOT NULL DEFAULT 0, "dispatch_latency" jsonb NULL, "delivery_latency" jsonb NULL, "computed_at" timestamptz NOT NULL, PRIMARY KEY ("id"), CONSTRAINT "notification_rollups_daily_tenant_fk" FOREIGN KEY ("tenant_id") REFERENCES "tenants" ("id") ON UPDATE NO ACTION ON DELETE RESTRICT);
-- create index "notification_rollups_daily_key" to table: "notification_rollups_daily"
CREATE UNIQUE INDEX "notification_rollups_daily_key" ON "notification_rollups_daily" ("tenant_id", "application_id", "environment_id", "workflow_key", "channel", "day");
-- create index "notificationrollupdaily_day" to table: "notification_rollups_daily"
CREATE INDEX "notificationrollupdaily_day" ON "notification_rollups_daily" ("day");
-- create index "notificationrollupdaily_tenant_id_application_id_day" to table: "notification_rollups_daily"
CREATE INDEX "notificationrollupdaily_tenant_id_application_id_day" ON "notification_rollups_daily" ("tenant_id", "application_id", "day");
-- create "notification_rollups_hourly" table
CREATE TABLE "notification_rollups_hourly" ("id" uuid NOT NULL, "tenant_id" uuid NOT NULL, "application_id" uuid NOT NULL, "environment_id" uuid NOT NULL, "workflow_key" character varying NOT NULL, "channel" character varying NOT NULL, "hour" timestamptz NOT NULL, "accepted" bigint NOT NULL DEFAULT 0, "sent" bigint NOT NULL DEFAULT 0, "delivered" bigint NOT NULL DEFAULT 0, "failed" bigint NOT NULL DEFAULT 0, "sent_unconfirmed" bigint NOT NULL DEFAULT 0, "expired" bigint NOT NULL DEFAULT 0, "canceled" bigint NOT NULL DEFAULT 0, "deferred" bigint NOT NULL DEFAULT 0, "retrying" bigint NOT NULL DEFAULT 0, "dispatch_latency" jsonb NULL, "delivery_latency" jsonb NULL, "computed_at" timestamptz NOT NULL, PRIMARY KEY ("id"), CONSTRAINT "notification_rollups_hourly_tenant_fk" FOREIGN KEY ("tenant_id") REFERENCES "tenants" ("id") ON UPDATE NO ACTION ON DELETE RESTRICT);
-- create index "notification_rollups_hourly_key" to table: "notification_rollups_hourly"
CREATE UNIQUE INDEX "notification_rollups_hourly_key" ON "notification_rollups_hourly" ("tenant_id", "application_id", "environment_id", "workflow_key", "channel", "hour");
-- create index "notificationrolluphourly_hour" to table: "notification_rollups_hourly"
CREATE INDEX "notificationrolluphourly_hour" ON "notification_rollups_hourly" ("hour");
-- create index "notificationrolluphourly_tenant_id_application_id_hour" to table: "notification_rollups_hourly"
CREATE INDEX "notificationrolluphourly_tenant_id_application_id_hour" ON "notification_rollups_hourly" ("tenant_id", "application_id", "hour");
-- create "usage_daily" table
CREATE TABLE "usage_daily" ("id" uuid NOT NULL, "tenant_id" uuid NOT NULL, "day" timestamptz NOT NULL, "channel" character varying NOT NULL, "credential_mode" character varying NOT NULL, "billing_basis" character varying NOT NULL, "count" bigint NOT NULL DEFAULT 0, "computed_at" timestamptz NOT NULL, PRIMARY KEY ("id"), CONSTRAINT "usage_daily_tenant_fk" FOREIGN KEY ("tenant_id") REFERENCES "tenants" ("id") ON UPDATE NO ACTION ON DELETE RESTRICT);
-- create index "usage_daily_key" to table: "usage_daily"
CREATE UNIQUE INDEX "usage_daily_key" ON "usage_daily" ("tenant_id", "day", "channel", "credential_mode", "billing_basis");
-- create index "usagedaily_day" to table: "usage_daily"
CREATE INDEX "usagedaily_day" ON "usage_daily" ("day");
