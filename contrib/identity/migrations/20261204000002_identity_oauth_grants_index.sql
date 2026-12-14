-- One live grant for a user and a client: a revoked one stays revoked and a new consent makes a new row. It needs the table oauth_grants (the
-- resource OAuthGrant, generated like signing_keys). IF NOT EXISTS: it may run again. A table that has the edge actor_id (what `z0 migrate diff` makes
-- now, see 20270101000003_identity_edges.sql) has no column actor and needs no file of this chain: the file 20261219000001 makes the index of the
-- resource, and the generated one stands for it.
DO $$
BEGIN
  IF EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema = 'public' AND table_name = 'oauth_grants' AND column_name = 'actor') THEN
    CREATE UNIQUE INDEX IF NOT EXISTS oauth_grants_one_live ON public.oauth_grants (actor, client_id) WHERE revoked_at IS NULL AND deleted_at IS NULL;
  END IF;
END $$;
