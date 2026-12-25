-- Modify "flow_runs" table
ALTER TABLE "flow_runs" ALTER COLUMN "flow_id" DROP NOT NULL, ALTER COLUMN "flow_version_id" DROP NOT NULL;
