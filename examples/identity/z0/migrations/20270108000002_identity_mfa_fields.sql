-- The second factor of a user as the resource User shows it (Generated fields: the database keeps them, no write of the API names them, and a change of
-- one is no edit of the user: no version, no updated_at, as last_used_at of a key): recovery_left (the unused recovery codes of a confirmed factor, none
-- when none is left), mfa_pending (an authenticator enrolled and not yet confirmed) and mfa_locked_until (the instant the authenticator's codes stop being
-- refused: identity.mfa.locked_until, set by the wrong code that reached the cap and cleared by a recovery code or a new enrolment). "z0 migrate diff"
-- makes the same three columns from the fields, so each is added only when it is not there. A factor at or before users.factors_reset_at reads as none.
ALTER TABLE public.users ADD COLUMN IF NOT EXISTS recovery_left bigint NULL;
ALTER TABLE public.users ADD COLUMN IF NOT EXISTS mfa_pending boolean NULL;
ALTER TABLE public.users ADD COLUMN IF NOT EXISTS mfa_locked_until timestamptz NULL;
ALTER TABLE identity.mfa ADD COLUMN IF NOT EXISTS locked_until timestamptz NULL;

-- mfa_summary writes the three columns of the user uid from the rows of identity.mfa and identity.recovery, and writes nothing (no row lock) when they
-- already hold the values.
CREATE FUNCTION identity.mfa_summary(uid uuid) RETURNS void LANGUAGE sql AS $$
  UPDATE public.users u SET recovery_left = v.recovery_left, mfa_pending = v.mfa_pending, mfa_locked_until = v.mfa_locked_until
  FROM (
    SELECT
      CASE WHEN f.confirmed_at > coalesce(x.factors_reset_at, '-infinity')
        THEN nullif((SELECT count(*) FROM identity.recovery r WHERE r.user_id = uid AND r.used_at IS NULL), 0) END AS recovery_left,
      CASE WHEN f.confirmed_at IS NULL AND f.created_at > coalesce(x.factors_reset_at, '-infinity') THEN true END AS mfa_pending,
      CASE WHEN f.confirmed_at > coalesce(x.factors_reset_at, '-infinity') THEN f.locked_until END AS mfa_locked_until
    FROM public.users x LEFT JOIN identity.mfa f ON f.user_id = x.id
    WHERE x.id = uid
  ) v
  WHERE u.id = uid AND (u.recovery_left, u.mfa_pending, u.mfa_locked_until) IS DISTINCT FROM (v.recovery_left, v.mfa_pending, v.mfa_locked_until)
$$;

-- The one trigger function of the three tables that decide those columns: the factor, its recovery codes and the user's last reset.
CREATE FUNCTION identity.mfa_fields() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF TG_OP = 'DELETE' THEN
    PERFORM identity.mfa_summary(OLD.user_id);
  ELSIF TG_TABLE_NAME = 'users' THEN
    PERFORM identity.mfa_summary(NEW.id);
  ELSE
    PERFORM identity.mfa_summary(NEW.user_id);
  END IF;
  RETURN NULL;
END $$;
CREATE TRIGGER mfa_fields_rows AFTER INSERT OR DELETE ON identity.mfa FOR EACH ROW EXECUTE FUNCTION identity.mfa_fields();
CREATE TRIGGER mfa_fields_change AFTER UPDATE OF confirmed_at, created_at, locked_until ON identity.mfa FOR EACH ROW
  WHEN (OLD.confirmed_at IS DISTINCT FROM NEW.confirmed_at OR OLD.created_at IS DISTINCT FROM NEW.created_at OR OLD.locked_until IS DISTINCT FROM NEW.locked_until)
  EXECUTE FUNCTION identity.mfa_fields();
CREATE TRIGGER recovery_fields_rows AFTER INSERT OR DELETE ON identity.recovery FOR EACH ROW EXECUTE FUNCTION identity.mfa_fields();
CREATE TRIGGER recovery_fields_used AFTER UPDATE OF used_at ON identity.recovery FOR EACH ROW
  WHEN (OLD.used_at IS DISTINCT FROM NEW.used_at) EXECUTE FUNCTION identity.mfa_fields();
CREATE TRIGGER users_mfa_fields AFTER UPDATE OF factors_reset_at ON public.users FOR EACH ROW
  WHEN (OLD.factors_reset_at IS DISTINCT FROM NEW.factors_reset_at) EXECUTE FUNCTION identity.mfa_fields();

-- The users that have a factor already.
SELECT identity.mfa_summary(user_id) FROM identity.mfa;
