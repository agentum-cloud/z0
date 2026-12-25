-- The six fields *_set_by_kind and *_set_by_actor of the resource OAuthClient (who last set the ceiling, trusted and pkce_required) are gone: the
-- Hook wrote them and nothing read them. "z0 migrate diff" makes the same drop from the schema, so each column goes only when it is there.
-- Apply after the migrations that create the table oauth_clients.
ALTER TABLE public.oauth_clients
  DROP COLUMN IF EXISTS ceiling_set_by_kind,
  DROP COLUMN IF EXISTS ceiling_set_by_actor,
  DROP COLUMN IF EXISTS trusted_set_by_kind,
  DROP COLUMN IF EXISTS trusted_set_by_actor,
  DROP COLUMN IF EXISTS pkce_set_by_kind,
  DROP COLUMN IF EXISTS pkce_set_by_actor;
