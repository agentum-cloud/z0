-- atlas:txmode none

-- Modify "flow_runs" table
ALTER TABLE "flow_runs" ADD COLUMN "due_at" timestamptz NULL;
-- Create index "flow_runs_due_at_created_at_id_idx" to table: "flow_runs"
CREATE INDEX CONCURRENTLY "flow_runs_due_at_created_at_id_idx" ON "flow_runs" ("due_at", "created_at", "id") WHERE (deleted_at IS NULL);
