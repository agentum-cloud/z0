-- atlas:txmode none
-- The prune deletes by expiry. CREATE INDEX CONCURRENTLY blocks neither reads nor writes of the table, and PostgreSQL refuses it inside a
-- transaction: this file must run outside one (the line above is for Atlas; a tool that wraps every file in a transaction cannot run it).
-- IF NOT EXISTS: after a failure it leaves an invalid index behind, which is dropped (DROP INDEX identity.token_expires) before this file runs again.
CREATE INDEX CONCURRENTLY IF NOT EXISTS token_expires ON identity.token (expires_at);
