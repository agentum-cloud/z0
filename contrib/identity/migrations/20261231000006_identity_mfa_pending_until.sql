-- The half-done enrolment of a user as an instant, not a flag: a trigger cannot fire when time passes, so a stored "pending" is wrong once the code that
-- confirms it has lapsed, and a stored instant is not: the reader compares it with now. users.mfa_pending (a flag, 20261231000005) becomes
-- users.mfa_pending_until, the instant the unconfirmed authenticator stops being confirmable (identity.mfa.pending_until, written with the factor from
-- identity.mfa.confirm_ttl: null when no enrolment is half done). mfa_locked_until stays as it is: a past instant means not locked. "z0 migrate diff"
-- makes the users column from the field, so it is added only when it is not there.
ALTER TABLE public.users ADD COLUMN IF NOT EXISTS mfa_pending_until timestamptz NULL;
ALTER TABLE identity.mfa ADD COLUMN IF NOT EXISTS pending_until timestamptz NULL;
-- a factor made before this file: the default confirm_ttl (10 minutes) from its creation
UPDATE identity.mfa SET pending_until = created_at + interval '10 minutes' WHERE confirmed_at IS NULL AND pending_until IS NULL;

CREATE OR REPLACE FUNCTION identity.mfa_summary(uid uuid) RETURNS void LANGUAGE sql AS $$
  UPDATE public.users u SET recovery_left = v.recovery_left, mfa_pending_until = v.mfa_pending_until, mfa_locked_until = v.mfa_locked_until
  FROM (
    SELECT
      CASE WHEN f.confirmed_at > coalesce(x.factors_reset_at, '-infinity')
        THEN nullif((SELECT count(*) FROM identity.recovery r WHERE r.user_id = uid AND r.used_at IS NULL), 0) END AS recovery_left,
      CASE WHEN f.confirmed_at IS NULL AND f.created_at > coalesce(x.factors_reset_at, '-infinity') THEN f.pending_until END AS mfa_pending_until,
      CASE WHEN f.confirmed_at > coalesce(x.factors_reset_at, '-infinity') THEN f.locked_until END AS mfa_locked_until
    FROM public.users x LEFT JOIN identity.mfa f ON f.user_id = x.id
    WHERE x.id = uid
  ) v
  WHERE u.id = uid AND (u.recovery_left, u.mfa_pending_until, u.mfa_locked_until) IS DISTINCT FROM (v.recovery_left, v.mfa_pending_until, v.mfa_locked_until)
$$;

ALTER TABLE public.users DROP COLUMN IF EXISTS mfa_pending;

DROP TRIGGER mfa_fields_change ON identity.mfa;
CREATE TRIGGER mfa_fields_change AFTER UPDATE OF confirmed_at, created_at, locked_until, pending_until ON identity.mfa FOR EACH ROW
  WHEN (OLD.confirmed_at IS DISTINCT FROM NEW.confirmed_at OR OLD.created_at IS DISTINCT FROM NEW.created_at OR OLD.locked_until IS DISTINCT FROM NEW.locked_until
    OR OLD.pending_until IS DISTINCT FROM NEW.pending_until)
  EXECUTE FUNCTION identity.mfa_fields();

-- The users that have a factor already.
SELECT identity.mfa_summary(user_id) FROM identity.mfa;
