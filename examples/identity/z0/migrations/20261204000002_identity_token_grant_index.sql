-- atlas:txmode none
-- A revoke by grant finds its rows by this index. CREATE INDEX CONCURRENTLY blocks neither reads nor writes and runs outside a transaction.
-- IF NOT EXISTS: after a failure drop the invalid index (DROP INDEX identity.token_grant) before this file runs again.
CREATE INDEX CONCURRENTLY IF NOT EXISTS token_grant ON identity.token (grant_id) WHERE grant_id IS NOT NULL;
