-- The edge oauth_client of the resource OAuthGrant: the client row the consent was given to, so GET /oauth_grants?expand=oauth_client carries the name of the
-- client through core's join (RT91). "z0 migrate diff" makes the same column, foreign key and index from the edge, so each is added only when it is not there.
-- A document client (CIMD) has no row, so its grants keep NULL; the grants already made are linked to the client of their client_id. Apply after the
-- migrations that create the tables oauth_grants and oauth_clients.
ALTER TABLE public.oauth_grants
  ADD COLUMN IF NOT EXISTS oauth_client_id uuid NULL CONSTRAINT oauth_grants_oauth_client_id_fkey REFERENCES public.oauth_clients (id) ON UPDATE NO ACTION ON DELETE NO ACTION;
UPDATE public.oauth_grants g SET oauth_client_id = c.id FROM public.oauth_clients c WHERE c.client_id = g.client_id AND g.oauth_client_id IS NULL;
CREATE INDEX IF NOT EXISTS oauth_grants_oauth_client_id_created_at_id_idx ON public.oauth_grants (oauth_client_id, created_at, id) WHERE (deleted_at IS NULL);
