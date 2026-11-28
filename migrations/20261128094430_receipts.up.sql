-- modify "tenants" table
ALTER TABLE "tenants" ADD COLUMN "platform_email_suspended_at" timestamptz NULL;
-- create "sender_reputation" table
CREATE TABLE "sender_reputation" ("id" uuid NOT NULL, "tenant_id" uuid NOT NULL, "channel" character varying NOT NULL, "hour" timestamptz NOT NULL, "sends" bigint NOT NULL DEFAULT 0, "bounces" bigint NOT NULL DEFAULT 0, "complaints" bigint NOT NULL DEFAULT 0, PRIMARY KEY ("id"), CONSTRAINT "sender_reputation_tenant_fk" FOREIGN KEY ("tenant_id") REFERENCES "tenants" ("id") ON UPDATE NO ACTION ON DELETE RESTRICT, CONSTRAINT "sender_reputation_counts_nonneg" CHECK ((sends >= 0) AND (bounces >= 0) AND (complaints >= 0)));
-- create index "senderreputation_hour" to table: "sender_reputation"
CREATE INDEX "senderreputation_hour" ON "sender_reputation" ("hour");
-- create index "senderreputation_tenant_id_channel_hour" to table: "sender_reputation"
CREATE UNIQUE INDEX "senderreputation_tenant_id_channel_hour" ON "sender_reputation" ("tenant_id", "channel", "hour");
-- create "vendor_events" table
CREATE TABLE "vendor_events" ("id" uuid NOT NULL, "tenant_id" uuid NOT NULL, "provider" character varying NOT NULL, "vendor_event_id" character varying NOT NULL, "notification_id" uuid NOT NULL, "type" character varying NOT NULL, "code" character varying NOT NULL DEFAULT '', "occurred_at" timestamptz NOT NULL, "state" character varying NOT NULL DEFAULT 'parked', "attempts" bigint NOT NULL DEFAULT 0, "received_at" timestamptz NOT NULL, "updated_at" timestamptz NOT NULL, PRIMARY KEY ("id"), CONSTRAINT "vendor_events_tenant_fk" FOREIGN KEY ("tenant_id") REFERENCES "tenants" ("id") ON UPDATE NO ACTION ON DELETE RESTRICT);
-- create index "vendor_events_parked" to table: "vendor_events"
CREATE INDEX "vendor_events_parked" ON "vendor_events" ("received_at") WHERE ((state)::text = 'parked'::text);
-- create index "vendor_events_received" to table: "vendor_events"
CREATE INDEX "vendor_events_received" ON "vendor_events" ("received_at");
-- create index "vendorevent_tenant_id_provider_vendor_event_id" to table: "vendor_events"
CREATE UNIQUE INDEX "vendorevent_tenant_id_provider_vendor_event_id" ON "vendor_events" ("tenant_id", "provider", "vendor_event_id");
