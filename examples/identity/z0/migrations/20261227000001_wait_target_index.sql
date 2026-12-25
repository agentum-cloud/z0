-- atlas:txmode none

-- Create index "flow_waits_target_id_created_at_id_idx" to table: "flow_waits"
CREATE INDEX CONCURRENTLY "flow_waits_target_id_created_at_id_idx" ON "flow_waits" ("target_id", "created_at", "id") WHERE (deleted_at IS NULL);
