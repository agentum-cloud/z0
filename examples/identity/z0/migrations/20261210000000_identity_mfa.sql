-- The second factor. identity.mfa is one TOTP authenticator of a person: the secret sealed with the key encryption key (the user id is
-- in the seal, so a row copied to another user does not open), the last time step it accepted (a step, and every step before it, is
-- accepted once) and when it was proved (NULL: enrolled but unconfirmed, it gates and accepts nothing).
CREATE TABLE identity.mfa (
  user_id uuid PRIMARY KEY REFERENCES public.users (id) ON DELETE CASCADE,
  sealed text NOT NULL,
  last_step bigint NOT NULL DEFAULT 0,
  confirmed_at timestamptz,
  created_at timestamptz NOT NULL DEFAULT now());

-- The recovery codes of the factor, each used once. Only the sha256 of a code (128 random bits) is stored.
CREATE TABLE identity.recovery (
  user_id uuid NOT NULL REFERENCES public.users (id) ON DELETE CASCADE,
  digest bytea NOT NULL CHECK (length(digest) = 32),
  used_at timestamptz,
  PRIMARY KEY (user_id, digest));

-- The pending second step of a login is a row of identity.token of kind mfa, with the wrong codes it was given. A constant default and
-- a check added NOT VALID: no rewrite and no scan here, the next file validates.
ALTER TABLE identity.token ADD COLUMN attempts integer NOT NULL DEFAULT 0;
ALTER TABLE identity.token DROP CONSTRAINT token_kind_check;
ALTER TABLE identity.token ADD CONSTRAINT token_kind_check CHECK (kind IN ('access', 'refresh', 'code', 'browser', 'mfa')) NOT VALID;
