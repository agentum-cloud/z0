-- The tokens and the keys of the identity module. Apply after the migration that creates the table api_keys (the resource APIKey of
-- the module, which z0 generates like users).

-- An access or a refresh token. The token itself is never stored: digest is sha256 of the whole token, prefix included.
CREATE TABLE identity.token (
  digest bytea PRIMARY KEY CHECK (length(digest) = 32),
  id uuid NOT NULL UNIQUE,
  kind text NOT NULL CHECK (kind IN ('access', 'refresh')),
  family uuid NOT NULL,
  actor uuid NOT NULL REFERENCES public.users (id) ON DELETE CASCADE,
  scopes text[] NOT NULL,
  audience text[] NOT NULL,
  auth_time timestamptz NOT NULL,
  amr text[] NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now(),
  expires_at timestamptz NOT NULL,
  used_at timestamptz,
  revoked_at timestamptz);
CREATE INDEX token_family ON identity.token (family);
CREATE INDEX token_actor ON identity.token (actor);

-- The digest of a key. It is not a column of the resource api_keys: z0 cannot make a Secret unique, and a resource never holds it.
CREATE TABLE identity.key_digest (
  digest bytea PRIMARY KEY CHECK (length(digest) = 32),
  key_id uuid NOT NULL UNIQUE REFERENCES public.api_keys (id) ON DELETE CASCADE);
