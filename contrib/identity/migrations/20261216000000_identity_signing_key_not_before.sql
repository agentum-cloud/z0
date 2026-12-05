-- The database gives a key its not_before, on its own clock and in the transaction of the key row, on every path (the API, AddNextKey,
-- Rotate). The clock of an insert is clock_timestamp(), the instant of the insert, not now(), the start of its transaction (the API create
-- draws its key inside it). A next key inserted gets the later of that clock plus the max-age last seen (the max_age_ms of
-- identity.signing_horizon, the value the JWKS last announced) and the horizon; while no sight is recorded yet, the later of that clock and
-- the not_before the inserter proposes (its now plus the stored max-age, as a first sight would set the horizon). Any other key inserted
-- gets that clock. A next key is not made active
-- while now() is before the later of its not_before and the horizon (P0001, the words of identity.ErrKeyNotPublished). Every other rule of
-- signing_key_life stands. Nothing to do where the function was never made (no provider), as in 20261212000000.
DO $do$
BEGIN
  IF to_regproc('signing_key_life') IS NULL THEN
    RETURN;
  END IF;
  CREATE OR REPLACE FUNCTION signing_key_life() RETURNS trigger LANGUAGE plpgsql AS $$
  DECLARE
    ms bigint;
    h timestamptz;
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
      IF NEW.status = 'next' THEN
        SELECT s.max_age_ms, s.horizon INTO ms, h FROM identity.signing_horizon s;
        IF FOUND THEN
          NEW.not_before := greatest(clock_timestamp() + ms * interval '1 millisecond', h);
        ELSE
          NEW.not_before := greatest(NEW.not_before, clock_timestamp());
        END IF;
      ELSE
        NEW.not_before := clock_timestamp();
      END IF;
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
    IF OLD.status = 'next' AND NEW.status = 'active'
       AND greatest(NEW.not_before, (SELECT s.horizon FROM identity.signing_horizon s)) > now() THEN
      RAISE EXCEPTION 'identity: the next key has not been published long enough: clients may not have fetched it yet';
    END IF;
    RETURN NEW;
  END $$;
END $do$;
