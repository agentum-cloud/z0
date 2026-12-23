-- Rename the columns of "flow_runs" table
ALTER TABLE "flow_runs" RENAME COLUMN "one_per_record" TO "one_run_per_record";
ALTER TABLE "flow_runs" RENAME COLUMN "why" TO "incident_code";
ALTER TABLE "flow_runs" RENAME COLUMN "undoing" TO "compensation_started";
ALTER TABLE "flow_runs" RENAME COLUMN "settled" TO "settlement";
UPDATE "flow_runs" SET "status" = 'completed' WHERE "status" = 'done';
-- Rename the columns of "flow_waits" table
ALTER TABLE "flow_waits" RENAME COLUMN "target_id" TO "record_id";
ALTER TABLE "flow_waits" RENAME COLUMN "woken_by" TO "wake_event_id";
ALTER INDEX "flow_waits_target_id_created_at_id_idx" RENAME TO "flow_waits_record_id_created_at_id_idx";
UPDATE "flow_waits" SET "status" = 'timed_out' WHERE "status" = 'timeout';
