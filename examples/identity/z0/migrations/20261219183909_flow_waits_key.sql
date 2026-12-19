-- atlas:txmode none

-- Create index "flow_waits_flow_run_id_node_try_key" to table: "flow_waits"
CREATE UNIQUE INDEX CONCURRENTLY "flow_waits_flow_run_id_node_try_key" ON "flow_waits" ("flow_run_id", "node", "try") WHERE (deleted_at IS NULL);
