-- The resource Session is stored: a session is the record of the family of tokens a login made (id = family), made by the module in the
-- transaction that issues the tokens, and its delete ends the family in the same transaction. "z0 migrate diff" makes the same table and indexes
-- from the resource, so each is added only when it is not there. Apply after the migration that creates identity.token. No backfill: a login made
-- before this file has no record (it lives until its tokens lapse, and the old person's list shows it no more).
CREATE TABLE IF NOT EXISTS public.sessions (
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
  "user" text NOT NULL,
  kind text NOT NULL,
  auth_time timestamptz NULL,
  client text NULL,
  amr text NULL,
  last_used_at timestamptz NULL,
  expires_at timestamptz NULL,
  PRIMARY KEY (id));
CREATE INDEX IF NOT EXISTS sessions_created_at_id_idx ON public.sessions (created_at, id) WHERE (deleted_at IS NULL);
CREATE INDEX IF NOT EXISTS sessions_updated_at_id_idx ON public.sessions (updated_at, id) WHERE (deleted_at IS NULL);
DO $$ -- a table that has the edge user_id (what `z0 migrate diff` makes now, see 20270101000003_identity_edges.sql) has its index already
BEGIN
  IF EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema = 'public' AND table_name = 'sessions' AND column_name = 'user') THEN
    CREATE INDEX IF NOT EXISTS sessions_user_created_at_id_idx ON public.sessions ("user", created_at, id) WHERE (deleted_at IS NULL);
  END IF;
END $$;

-- The columns the database gives a new record (Generated fields): the methods and the end of the family, from the tokens the same transaction
-- inserted before it, and the instant.
CREATE FUNCTION identity.session_made() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  NEW.amr := (SELECT array_to_string(t.amr, ' ') FROM identity.token t WHERE t.family = NEW.id ORDER BY t.created_at DESC LIMIT 1);
  NEW.expires_at := (SELECT max(t.expires_at) FROM identity.token t WHERE t.family = NEW.id);
  NEW.last_used_at := now();
  RETURN NEW;
END $$;
CREATE TRIGGER sessions_made BEFORE INSERT ON public.sessions FOR EACH ROW EXECUTE FUNCTION identity.session_made();

-- A delete of the record (the soft delete, what the API does) revokes the whole family in the transaction of the delete: a failure here rolls the
-- delete back. A hard DELETE of the row (SQL) revokes nothing: no verifier reads the record.
CREATE FUNCTION identity.session_deleted() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  UPDATE identity.token SET revoked_at = now() WHERE family = NEW.id AND revoked_at IS NULL;
  RETURN NULL;
END $$;
CREATE TRIGGER sessions_deleted AFTER UPDATE OF deleted_at ON public.sessions FOR EACH ROW
  WHEN (OLD.deleted_at IS NULL AND NEW.deleted_at IS NOT NULL) EXECUTE FUNCTION identity.session_deleted();

-- The family's end is mirrored: when its last live token is revoked (a logout, a delete, a reuse, a mark), the record's expires_at is lowered to
-- that instant.
CREATE FUNCTION identity.session_mirror() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  UPDATE public.sessions s SET expires_at = least(s.expires_at, now())
    WHERE s.id = NEW.family AND NOT EXISTS (SELECT 1 FROM identity.token t WHERE t.family = NEW.family AND t.revoked_at IS NULL);
  RETURN NULL;
END $$;
CREATE TRIGGER token_session_mirror AFTER UPDATE OF revoked_at ON identity.token FOR EACH ROW
  WHEN (OLD.revoked_at IS NULL AND NEW.revoked_at IS NOT NULL) EXECUTE FUNCTION identity.session_mirror();

-- A mark that cuts the logins of a user (end_sessions, disable, factor_reset: sessions_valid_after or factors_reset_at rising) revokes the tokens it
-- cuts in the transaction of the mark, so the mirror above ends the records of their sessions there too: an ended session never looks live. The
-- verifiers read the marks themselves (a token made at or before the later mark is refused whatever its row says); this is the row catching up.
CREATE FUNCTION identity.users_cut_tokens() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  UPDATE identity.token SET revoked_at = now()
    WHERE actor = NEW.id AND revoked_at IS NULL
      AND created_at <= coalesce(greatest(NEW.sessions_valid_after, NEW.factors_reset_at), '-infinity');
  RETURN NULL;
END $$;
CREATE TRIGGER users_cut_tokens AFTER UPDATE OF sessions_valid_after, factors_reset_at ON public.users FOR EACH ROW
  WHEN (OLD.sessions_valid_after IS DISTINCT FROM NEW.sessions_valid_after OR OLD.factors_reset_at IS DISTINCT FROM NEW.factors_reset_at)
  EXECUTE FUNCTION identity.users_cut_tokens();
