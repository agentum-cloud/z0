-- The fields consent_amr and consent_auth_time of the resource OAuthGrant: how and when the person signed in at the consent (the methods and the login time of
-- the browser session). Only the identity handler writes them, on the create of a grant and on every widen, so a row of oauth_grant reads $new.consent_amr
-- and $new.consent_auth_time as the proof the claims of the session no longer are (the engine drops them from a write). "z0 migrate diff" makes the same
-- columns from the fields, so each is added only when it is not there; the grants already made keep NULL in both. Apply after the migration that creates
-- the table oauth_grants.
ALTER TABLE public.oauth_grants
  ADD COLUMN IF NOT EXISTS consent_amr text NULL,
  ADD COLUMN IF NOT EXISTS consent_auth_time timestamptz NULL;
