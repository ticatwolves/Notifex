-- reverse: observability columns and index
DROP INDEX "notification_events_created_brin";
ALTER TABLE "notifications" DROP COLUMN "replay_of", DROP COLUMN "workflow_key";
ALTER TABLE "notification_events" DROP COLUMN "channel", DROP COLUMN "workflow_key", DROP COLUMN "environment_id", DROP COLUMN "application_id";
