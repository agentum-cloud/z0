-- The email codes of the identity module. A code is never stored: id_digest is sha256 of the challenge the client holds, code_digest
-- sha256 of the challenge and the code. user_id is NULL for an address that has no user (or for which no code was sent): the row is
-- made all the same, so an answer does not tell whether the address is known.
CREATE TABLE identity.otp (
  id_digest bytea PRIMARY KEY CHECK (length(id_digest) = 32),
  code_digest bytea NOT NULL CHECK (length(code_digest) = 32),
  user_id uuid REFERENCES public.users (id) ON DELETE CASCADE,
  email text NOT NULL,
  purpose text NOT NULL CHECK (purpose IN ('verify', 'reset', 'change')),
  attempts integer NOT NULL DEFAULT 0 CHECK (attempts >= 0),
  expires_at timestamptz NOT NULL,
  used_at timestamptz,
  created_at timestamptz NOT NULL DEFAULT now());
CREATE INDEX otp_user_open ON identity.otp (user_id) WHERE used_at IS NULL;
