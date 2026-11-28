-- reverse: create index "vendorevent_tenant_id_provider_vendor_event_id" to table: "vendor_events"
DROP INDEX "vendorevent_tenant_id_provider_vendor_event_id";
-- reverse: create index "vendor_events_received" to table: "vendor_events"
DROP INDEX "vendor_events_received";
-- reverse: create index "vendor_events_parked" to table: "vendor_events"
DROP INDEX "vendor_events_parked";
-- reverse: create "vendor_events" table
DROP TABLE "vendor_events";
-- reverse: create index "senderreputation_tenant_id_channel_hour" to table: "sender_reputation"
DROP INDEX "senderreputation_tenant_id_channel_hour";
-- reverse: create index "senderreputation_hour" to table: "sender_reputation"
DROP INDEX "senderreputation_hour";
-- reverse: create "sender_reputation" table
DROP TABLE "sender_reputation";
-- reverse: modify "tenants" table
ALTER TABLE "tenants" DROP COLUMN "platform_email_suspended_at";
