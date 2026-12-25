-- A retired key keeps the end it was given (retire_at, once set, never changes), and no row of signing_keys is deleted: a client may hold a JWKS
-- that lists the key, and a deleted row would leave a token it signed with no key to check it. Nor is one soft-deleted (deleted_at set), so the
-- one-live constraint and the JWKS see every row. Every other rule of signing_key_life stands.
-- Nothing to do where the function was never made (no provider): the file that makes it comes with the provider, and this one is applied after it.
DO $do$
BEGIN
  IF to_regproc('signing_key_life') IS NULL THEN
    RETURN;
  END IF;
  CREATE OR REPLACE FUNCTION signing_key_life() RETURNS trigger LANGUAGE plpgsql AS $$
  BEGIN
    IF TG_OP = 'DELETE' THEN
      RAISE EXCEPTION 'signing_keys: a key row is kept, never deleted' USING ERRCODE = 'integrity_constraint_violation';
    END IF;
    IF NEW.deleted_at IS NOT NULL AND (TG_OP = 'INSERT' OR NEW.deleted_at IS DISTINCT FROM OLD.deleted_at) THEN
      RAISE EXCEPTION 'signing_keys: a key row is kept, never deleted' USING ERRCODE = 'integrity_constraint_violation';
    END IF;
    IF NEW.alg NOT IN ('RS256', 'ES256') OR NEW.status NOT IN ('next', 'active', 'retired') OR (NEW.status = 'retired') <> (NEW.retire_at IS NOT NULL) THEN
      RAISE EXCEPTION 'signing_keys: an algorithm RS256 or ES256, a status next, active or retired, and a retire_at for a retired key only' USING ERRCODE = 'integrity_constraint_violation';
    END IF;
    IF TG_OP = 'INSERT' THEN
      RETURN NEW;
    END IF;
    IF NEW.kid IS DISTINCT FROM OLD.kid OR NEW.alg IS DISTINCT FROM OLD.alg OR NEW.public_jwk IS DISTINCT FROM OLD.public_jwk
       OR NEW.not_before IS DISTINCT FROM OLD.not_before THEN
      RAISE EXCEPTION 'signing_keys: a key never changes its id, algorithm, public key or not_before' USING ERRCODE = 'integrity_constraint_violation';
    END IF;
    IF OLD.retire_at IS NOT NULL AND NEW.retire_at IS DISTINCT FROM OLD.retire_at THEN
      RAISE EXCEPTION 'signing_keys: a retire_at, once set, never changes' USING ERRCODE = 'integrity_constraint_violation';
    END IF;
    IF (OLD.status, NEW.status) NOT IN (('next', 'next'), ('next', 'active'), ('active', 'active'), ('active', 'retired'), ('retired', 'retired')) THEN
      RAISE EXCEPTION 'signing_keys: a key goes next, active, retired and never back' USING ERRCODE = 'integrity_constraint_violation';
    END IF;
    RETURN NEW;
  END $$;
  DROP TRIGGER IF EXISTS signing_key_kept ON signing_keys;
  CREATE TRIGGER signing_key_kept BEFORE DELETE ON signing_keys FOR EACH ROW EXECUTE FUNCTION signing_key_life();
END $do$;
