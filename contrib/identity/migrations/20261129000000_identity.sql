-- The tables of the identity module. They live in a schema of their own: z0 compares the schema public only.
-- Apply after the migration that creates the table users.
CREATE SCHEMA identity;

CREATE TABLE identity.password (
  user_id uuid PRIMARY KEY REFERENCES public.users (id) ON DELETE CASCADE,
  hash text NOT NULL,
  changed_at timestamptz NOT NULL DEFAULT now());

CREATE TABLE identity.attempt (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  key text NOT NULL,
  at timestamptz NOT NULL DEFAULT now());
CREATE INDEX attempt_key_at ON identity.attempt (key, at);
