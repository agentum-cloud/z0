-- atlas:txmode none

-- Create index "oauth_clients_signup_created_at_id_idx" to table: "oauth_clients"
CREATE INDEX CONCURRENTLY "oauth_clients_signup_created_at_id_idx" ON "oauth_clients" ("signup", "created_at", "id") WHERE (deleted_at IS NULL);
