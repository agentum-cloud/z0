-- The rules of the table signing_keys (the resource SigningKey of the module, which z0 generates like users). Apply after the migration that
-- creates it. A key goes next, active, retired and never back; what identifies it and what it holds never changes; a retired key has
-- the instant it leaves the JWKS and no other key has one.
-- The rules are a trigger, not CHECK constraints: z0 reads a check it did not declare as a difference (migrate check), and ignores a trigger.

CREATE FUNCTION signing_key_life() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF NEW.alg NOT IN ('RS256', 'ES256') OR NEW.status NOT IN ('next', 'active', 'retired') OR (NEW.status = 'retired') <> (NEW.retire_at IS NOT NULL) THEN
    RAISE EXCEPTION 'signing_keys: an algorithm RS256 or ES256, a status next, active or retired, and a retire_at for a retired key only' USING ERRCODE = 'integrity_constraint_violation';
  END IF;
  IF TG_OP = 'INSERT' THEN
    RETURN NEW;
  END IF;
  IF NEW.kid IS DISTINCT FROM OLD.kid OR NEW.alg IS DISTINCT FROM OLD.alg OR NEW.public_jwk IS DISTINCT FROM OLD.public_jwk
     OR NEW.private_enc IS DISTINCT FROM OLD.private_enc OR NEW.not_before IS DISTINCT FROM OLD.not_before THEN
    RAISE EXCEPTION 'signing_keys: a key never changes its id, algorithm, public key, private key or not_before' USING ERRCODE = 'integrity_constraint_violation';
  END IF;
  IF (OLD.status, NEW.status) NOT IN (('next', 'next'), ('next', 'active'), ('active', 'active'), ('active', 'retired'), ('retired', 'retired')) THEN
    RAISE EXCEPTION 'signing_keys: a key goes next, active, retired and never back' USING ERRCODE = 'integrity_constraint_violation';
  END IF;
  RETURN NEW;
END $$;
CREATE TRIGGER signing_key_life BEFORE INSERT OR UPDATE ON signing_keys FOR EACH ROW EXECUTE FUNCTION signing_key_life();
