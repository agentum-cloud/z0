-- atlas:txmode none
-- One live grant for a person, a client and a resource: what OAuthGrant declares (the file `z0 migrate diff` writes for it, without the
-- DROP of the next file, and with IF NOT EXISTS so that it may run again or after the tables z0 makes). A scope consented for one resource
-- is never the scope of another. It needs the file before: a grant of several resources has no place in it. CONCURRENTLY: it takes no
-- lock that blocks writes, so the statement is alone in its file and outside a transaction.
CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS oauth_grants_actor_client_id_audience_key ON public.oauth_grants (actor, client_id, audience) WHERE revoked_at IS NULL AND deleted_at IS NULL;
