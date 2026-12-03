-- atlas:txmode none
-- One active and one next key for each algorithm: two replicas that start together, or two operators that rotate together, make one. The
-- rule is a unique index, not a check in code. CREATE INDEX CONCURRENTLY blocks neither reads nor writes and PostgreSQL refuses it inside
-- a transaction: this file runs outside one. After a failure it leaves an invalid index behind, which is dropped
-- (DROP INDEX signing_keys_one_live) before this file runs again.
CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS signing_keys_one_live ON signing_keys (alg, status) WHERE status IN ('active', 'next') AND deleted_at IS NULL;
