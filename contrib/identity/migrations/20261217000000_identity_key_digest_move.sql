-- The mint is a create of api_keys through the API: its Hook fills the column digest (a Secret, in hex) and this trigger moves the digest
-- into identity.key_digest before the row is written, leaving the column empty, so a resource never holds it. A row with no digest is
-- refused (the length check of key_digest). The digest's row is written before the key's, so its reference is checked at the commit.
-- Apply after the migration that adds the column digest to api_keys.
ALTER TABLE identity.key_digest ALTER CONSTRAINT key_digest_key_id_fkey DEFERRABLE INITIALLY DEFERRED;

CREATE FUNCTION identity.key_digest_move() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  INSERT INTO identity.key_digest (digest, key_id, kind) VALUES (decode(NEW.digest, 'hex'), NEW.id, NEW.kind);
  NEW.digest := '';
  RETURN NEW;
END $$;

CREATE TRIGGER api_keys_digest_move BEFORE INSERT ON public.api_keys FOR EACH ROW EXECUTE FUNCTION identity.key_digest_move();
