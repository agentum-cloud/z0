-- Modify "flow_runs" table
ALTER TABLE "flow_runs" ADD COLUMN "planned" boolean NOT NULL, ADD COLUMN "plan" jsonb NULL;
