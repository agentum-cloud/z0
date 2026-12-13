-- atlas:txmode none

-- Create index "approval_requests_record_id_all_idx" to table: "approval_requests"
CREATE INDEX CONCURRENTLY "approval_requests_record_id_all_idx" ON "approval_requests" ("record_id");
-- Create index "approval_requests_input_contains_idx" to table: "approval_requests"
CREATE INDEX CONCURRENTLY "approval_requests_input_contains_idx" ON "approval_requests" USING GIN ("input" jsonb_path_ops);
-- Create index "flow_runs_record_id_all_idx" to table: "flow_runs"
CREATE INDEX CONCURRENTLY "flow_runs_record_id_all_idx" ON "flow_runs" ("record_id");
-- Create index "flow_runs_input_contains_idx" to table: "flow_runs"
CREATE INDEX CONCURRENTLY "flow_runs_input_contains_idx" ON "flow_runs" USING GIN ("input" jsonb_path_ops);
