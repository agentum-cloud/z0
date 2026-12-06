-- atlas:txmode none

-- Create index "decision_approvals_decision_version_id_record_version__a9e8b1b8" to table: "decision_approvals"
CREATE UNIQUE INDEX CONCURRENTLY "decision_approvals_decision_version_id_record_version__a9e8b1b8" ON "decision_approvals" ("decision_version_id", "record_version", "created_by") WHERE (deleted_at IS NULL);
