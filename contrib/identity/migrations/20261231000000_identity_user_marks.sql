-- The two revocation marks of the resource User, written at the commit of an administrator's action (disable and end_sessions write
-- sessions_valid_after, factor_reset writes factors_reset_at): every verifier of the module refuses a row of its family that was made at or
-- before the latest mark that applies to it, so the action ends what it ends in its own transaction, whatever the rows' number and whenever the
-- handler that collects the garbage runs. "z0 migrate diff" makes the same columns from the fields, so they are added only when they are not there.
ALTER TABLE public.users ADD COLUMN IF NOT EXISTS sessions_valid_after timestamptz NULL;
ALTER TABLE public.users ADD COLUMN IF NOT EXISTS factors_reset_at timestamptz NULL;

-- issued_max is the latest instant any cut compares for a user: the creation of a live token, of an open code, of a live key and of a factor row,
-- its confirmation, and the last write of a live grant. A grant is read only where its table is: a module that is no provider has none.
CREATE FUNCTION identity.issued_max(uid uuid) RETURNS timestamptz LANGUAGE plpgsql AS $$
DECLARE g timestamptz;
BEGIN
  IF to_regclass('public.oauth_grants') IS NOT NULL THEN
    SELECT max(updated_at) INTO g FROM public.oauth_grants WHERE actor = uid::text AND revoked_at IS NULL AND deleted_at IS NULL;
  END IF;
  RETURN greatest(g,
    (SELECT max(created_at) FROM identity.token WHERE actor = uid AND revoked_at IS NULL),
    (SELECT max(created_at) FROM identity.otp WHERE user_id = uid),
    (SELECT max(created_at) FROM public.api_keys WHERE actor = uid::text AND deleted_at IS NULL),
    (SELECT greatest(max(created_at), max(confirmed_at)) FROM identity.mfa WHERE user_id = uid));
END $$;

-- A mark is a floor: greatest(its old value, the value written, issued_max + 1 microsecond), in the transaction that writes it. The instant of the
-- request alone is not enough: a row made just before by a replica whose clock leads would stay above it, and an issue that raced the mark would
-- insert above it with no conflict. The read of the rows closes the cycle with every issue (each reads the user's row first), and the old value
-- keeps a mark from ever going down.
CREATE FUNCTION identity.mark_floor() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE f timestamptz;
BEGIN
  f := identity.issued_max(NEW.id) + interval '1 microsecond';
  IF NEW.sessions_valid_after IS DISTINCT FROM OLD.sessions_valid_after THEN
    NEW.sessions_valid_after := greatest(OLD.sessions_valid_after, NEW.sessions_valid_after, f);
  END IF;
  IF NEW.factors_reset_at IS DISTINCT FROM OLD.factors_reset_at THEN
    NEW.factors_reset_at := greatest(OLD.factors_reset_at, NEW.factors_reset_at, f);
    -- the factor a reset ended is no factor at the commit: mfa_confirmed_at (read by a row of session and by the owner check) is cleared in the same write,
    -- so no reader sees it between the commit and the module's collection. A factor confirmed after the reset sets it again (that write moves no mark).
    NEW.mfa_confirmed_at := NULL;
  END IF;
  RETURN NEW;
END $$;
CREATE TRIGGER users_marks BEFORE UPDATE OF sessions_valid_after, factors_reset_at ON public.users FOR EACH ROW
  WHEN (OLD.sessions_valid_after IS DISTINCT FROM NEW.sessions_valid_after OR OLD.factors_reset_at IS DISTINCT FROM NEW.factors_reset_at)
  EXECUTE FUNCTION identity.mark_floor();
