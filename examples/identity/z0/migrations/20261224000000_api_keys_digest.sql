-- Modify "api_keys" table: the column digest of the mint (a Secret, always empty once written)
ALTER TABLE "api_keys" ADD COLUMN "digest" text NULL;
UPDATE "api_keys" SET "digest" = '';
ALTER TABLE "api_keys" ALTER COLUMN "digest" SET NOT NULL;

-- The copy of contrib/identity/migrations/20261217000000_identity_key_digest_move.sql.
ALTER TABLE identity.key_digest ALTER CONSTRAINT key_digest_key_id_fkey DEFERRABLE INITIALLY DEFERRED;

CREATE FUNCTION identity.key_digest_move() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  INSERT INTO identity.key_digest (digest, key_id, kind) VALUES (decode(NEW.digest, 'hex'), NEW.id, NEW.kind);
  NEW.digest := '';
  RETURN NEW;
END $$;

CREATE TRIGGER api_keys_digest_move BEFORE INSERT ON public.api_keys FOR EACH ROW EXECUTE FUNCTION identity.key_digest_move();
