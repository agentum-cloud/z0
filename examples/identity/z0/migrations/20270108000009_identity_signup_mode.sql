-- The sign-in mode of a client: the field signup of the resource OAuthClient (closed, invitation or open; NULL for a registered client, which admits nothing).
-- It has no default, and the Hook of the client refuses a create with none (a registration stores NULL). "z0 migrate diff" makes the same column and
-- its index from the field, so each is added only when it is not there. Apply after the migration that creates the table oauth_clients; an app without
-- the provider has no such table and skips the first two statements.
DO $$
BEGIN
  IF to_regclass('public.oauth_clients') IS NOT NULL THEN
    ALTER TABLE public.oauth_clients ADD COLUMN IF NOT EXISTS signup text NULL;
    CREATE INDEX IF NOT EXISTS oauth_clients_signup_created_at_id_idx ON public.oauth_clients (signup, created_at, id) WHERE (deleted_at IS NULL);
  END IF;
END $$;

-- The pair (issuer, subject) of the identity proof of a sign-up, kept with the challenge of a new user and linked to it when the code is verified. Both
-- or neither: a sign-up with a password has none.
ALTER TABLE identity.otp
  ADD COLUMN IF NOT EXISTS link_issuer text NULL,
  ADD COLUMN IF NOT EXISTS link_subject text NULL;
ALTER TABLE identity.otp DROP CONSTRAINT IF EXISTS otp_link_pair_check;
ALTER TABLE identity.otp ADD CONSTRAINT otp_link_pair_check CHECK ((link_issuer IS NULL) = (link_subject IS NULL));
