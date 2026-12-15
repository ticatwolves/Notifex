-- modify "api_keys" table
ALTER TABLE "api_keys" ADD COLUMN "kind" character varying NOT NULL DEFAULT 'backend';
-- modify "workflows" table
ALTER TABLE "workflows" ADD COLUMN "exposed_to_terraform" boolean NOT NULL DEFAULT false;
