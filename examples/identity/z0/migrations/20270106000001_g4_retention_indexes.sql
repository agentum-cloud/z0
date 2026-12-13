-- atlas:txmode none

-- Create index "approval_requests_record_id_all_idx" to table: "approval_requests"
CREATE INDEX CONCURRENTLY "approval_requests_record_id_all_idx" ON "approval_requests" ("record_id");
