-- atlas:txmode none

-- Create index "flow_runs_input_contains_idx" to table: "flow_runs"
CREATE INDEX CONCURRENTLY "flow_runs_input_contains_idx" ON "flow_runs" USING GIN ("input" jsonb_path_ops);
