-- One live grant for a person, a client and a resource: what OAuthGrant declares (the file `z0 migrate diff` writes for it, with IF NOT EXISTS so
-- that it may run again or after the tables z0 makes). A scope consented for one resource is never the scope of another. It needs the file before: a
-- grant of several resources has no place in it. A table that has the edge actor_id (what `z0 migrate diff` makes now, see
-- 20270101000003_identity_edges.sql) has the index already, as oauth_grants_actor_id_client_id_audience_key, and no column actor: nothing is made.
DO $$
BEGIN
  IF EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema = 'public' AND table_name = 'oauth_grants' AND column_name = 'actor') THEN
    CREATE UNIQUE INDEX IF NOT EXISTS oauth_grants_actor_client_id_audience_key ON public.oauth_grants (actor, client_id, audience) WHERE revoked_at IS NULL AND deleted_at IS NULL;
  END IF;
END $$;
