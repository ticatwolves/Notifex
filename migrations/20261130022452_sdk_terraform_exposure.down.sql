-- reverse: modify "workflows" table
ALTER TABLE "workflows" DROP COLUMN "exposed_to_terraform";
-- reverse: modify "api_keys" table
ALTER TABLE "api_keys" DROP COLUMN "kind";
