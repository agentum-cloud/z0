-- One account, one ID: the resource LoginIdentity is the link of the pair (issuer, subject) of another provider's sign-in to one user, made by the
-- person's own action link (POST /users/{id}/link) with an account proof and an identity proof. "z0 migrate diff" makes the same table, foreign key and
-- indexes from the resource, so each is added only when it is not there. Apply after the migration that creates the table users.
CREATE TABLE IF NOT EXISTS public.login_identities (
  id uuid NOT NULL,
  version bigint NOT NULL,
  created_at timestamptz NOT NULL,
  updated_at timestamptz NOT NULL,
  created_by text NULL,
  created_kind text NULL,
  created_via text NULL,
  updated_by text NULL,
  deleted_at timestamptz NULL,
  deleted_by text NULL,
  issuer text NOT NULL,
  subject text NOT NULL,
  user_id uuid NOT NULL CONSTRAINT login_identities_user_id_fkey REFERENCES public.users (id) ON UPDATE NO ACTION ON DELETE NO ACTION,
  PRIMARY KEY (id));
CREATE UNIQUE INDEX IF NOT EXISTS login_identities_issuer_subject_key ON public.login_identities (issuer, subject) WHERE (deleted_at IS NULL);
CREATE INDEX IF NOT EXISTS login_identities_created_at_id_idx ON public.login_identities (created_at, id) WHERE (deleted_at IS NULL);
CREATE INDEX IF NOT EXISTS login_identities_updated_at_id_idx ON public.login_identities (updated_at, id) WHERE (deleted_at IS NULL);
CREATE INDEX IF NOT EXISTS login_identities_user_id_created_at_id_idx ON public.login_identities (user_id, created_at, id) WHERE (deleted_at IS NULL);

-- users.external_id was never set by z0 and no code reads it: a pair names an account by a link now, and the owner check counts a live link. No backfill.
ALTER TABLE public.users DROP COLUMN IF EXISTS external_id;

-- The nonce of a link is a challenge of the purpose link (a row of identity.otp bound to the login family that asked for it).
ALTER TABLE identity.otp DROP CONSTRAINT IF EXISTS otp_purpose_check;
ALTER TABLE identity.otp ADD CONSTRAINT otp_purpose_check CHECK (purpose IN ('verify', 'reset', 'change', 'link'));

-- issued_max also holds the creation of a live link, so every cut (a mark, the credential stamp) lies above a link a replica whose clock leads made: a
-- password change or reset ends it (Accounts.credReset). Same body as 20261231000000_identity_user_marks.sql with the links added.
CREATE OR REPLACE FUNCTION identity.issued_max(uid uuid) RETURNS timestamptz LANGUAGE plpgsql AS $$
DECLARE g timestamptz;
BEGIN
  IF to_regclass('public.oauth_grants') IS NOT NULL THEN
    SELECT max(updated_at) INTO g FROM public.oauth_grants WHERE actor = uid::text AND revoked_at IS NULL AND deleted_at IS NULL;
  END IF;
  RETURN greatest(g,
    (SELECT max(created_at) FROM identity.token WHERE actor = uid AND revoked_at IS NULL),
    (SELECT max(created_at) FROM identity.otp WHERE user_id = uid),
    (SELECT max(created_at) FROM public.api_keys WHERE actor = uid::text AND deleted_at IS NULL),
    (SELECT max(created_at) FROM public.login_identities WHERE user_id = uid AND deleted_at IS NULL),
    (SELECT greatest(max(created_at), max(confirmed_at)) FROM identity.mfa WHERE user_id = uid));
END $$;
