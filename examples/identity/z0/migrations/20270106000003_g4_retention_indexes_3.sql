-- atlas:txmode none

-- Create index "flow_runs_record_id_all_idx" to table: "flow_runs"
CREATE INDEX CONCURRENTLY "flow_runs_record_id_all_idx" ON "flow_runs" ("record_id");
