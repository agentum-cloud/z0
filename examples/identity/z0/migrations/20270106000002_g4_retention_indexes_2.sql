-- atlas:txmode none

-- Create index "approval_requests_input_contains_idx" to table: "approval_requests"
CREATE INDEX CONCURRENTLY "approval_requests_input_contains_idx" ON "approval_requests" USING GIN ("input" jsonb_path_ops);
