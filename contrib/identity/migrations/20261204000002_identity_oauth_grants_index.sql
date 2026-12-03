-- atlas:txmode none
-- One live grant for a user and a client: a revoked one stays revoked and a new consent makes a new row. It needs the table oauth_grants (the
-- resource OAuthGrant, generated like signing_keys). IF NOT EXISTS: after a failure drop the invalid index before this file runs again.
CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS oauth_grants_one_live ON public.oauth_grants (actor, client_id) WHERE revoked_at IS NULL AND deleted_at IS NULL;
