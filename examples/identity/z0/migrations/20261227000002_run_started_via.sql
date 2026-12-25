-- Modify "flow_runs" table
ALTER TABLE "flow_runs" ADD COLUMN "started_via" jsonb NULL;
