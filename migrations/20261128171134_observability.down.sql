-- reverse: create index "usagedaily_day" to table: "usage_daily"
DROP INDEX "usagedaily_day";
-- reverse: create index "usage_daily_key" to table: "usage_daily"
DROP INDEX "usage_daily_key";
-- reverse: create "usage_daily" table
DROP TABLE "usage_daily";
-- reverse: create index "notificationrolluphourly_tenant_id_application_id_hour" to table: "notification_rollups_hourly"
DROP INDEX "notificationrolluphourly_tenant_id_application_id_hour";
-- reverse: create index "notificationrolluphourly_hour" to table: "notification_rollups_hourly"
DROP INDEX "notificationrolluphourly_hour";
-- reverse: create index "notification_rollups_hourly_key" to table: "notification_rollups_hourly"
DROP INDEX "notification_rollups_hourly_key";
-- reverse: create "notification_rollups_hourly" table
DROP TABLE "notification_rollups_hourly";
-- reverse: create index "notificationrollupdaily_tenant_id_application_id_day" to table: "notification_rollups_daily"
DROP INDEX "notificationrollupdaily_tenant_id_application_id_day";
-- reverse: create index "notificationrollupdaily_day" to table: "notification_rollups_daily"
DROP INDEX "notificationrollupdaily_day";
-- reverse: create index "notification_rollups_daily_key" to table: "notification_rollups_daily"
DROP INDEX "notification_rollups_daily_key";
-- reverse: create "notification_rollups_daily" table
DROP TABLE "notification_rollups_daily";
-- reverse: create index "errorrollupdaily_tenant_id_application_id_day" to table: "error_rollups_daily"
DROP INDEX "errorrollupdaily_tenant_id_application_id_day";
-- reverse: create index "errorrollupdaily_day" to table: "error_rollups_daily"
DROP INDEX "errorrollupdaily_day";
-- reverse: create index "error_rollups_daily_key" to table: "error_rollups_daily"
DROP INDEX "error_rollups_daily_key";
-- reverse: create "error_rollups_daily" table
DROP TABLE "error_rollups_daily";
-- reverse: create index "alertrule_tenant_id_application_id" to table: "alert_rules"
DROP INDEX "alertrule_tenant_id_application_id";
-- reverse: create index "alertrule_enabled" to table: "alert_rules"
DROP INDEX "alertrule_enabled";
-- reverse: create "alert_rules" table
DROP TABLE "alert_rules";
