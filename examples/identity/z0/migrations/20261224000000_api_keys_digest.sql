-- Modify "api_keys" table: the columns digest and minted_by_token of the mint (Secrets, always empty once written)
ALTER TABLE "api_keys" ADD COLUMN "digest" text NULL, ADD COLUMN "minted_by_token" text NULL;
UPDATE "api_keys" SET "digest" = '', "minted_by_token" = '';
ALTER TABLE "api_keys" ALTER COLUMN "digest" SET NOT NULL, ALTER COLUMN "minted_by_token" SET NOT NULL;

-- The copy of contrib/identity/migrations/20261217000000_identity_key_digest_move.sql.
ALTER TABLE identity.key_digest ALTER CONSTRAINT key_digest_key_id_fkey DEFERRABLE INITIALLY DEFERRED;

CREATE FUNCTION identity.key_digest_move() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF NEW.minted_by_token <> '' THEN
    PERFORM 1 FROM identity.token t JOIN public.users u ON u.id = t.actor
      WHERE t.id = NEW.minted_by_token::uuid AND t.kind = 'access' AND t.client_id IS NULL AND t.actor::text = NEW.actor
        AND t.revoked_at IS NULL AND t.expires_at > clock_timestamp() AND u.disabled_at IS NULL AND u.deleted_at IS NULL
        AND t.scopes @> ('{identity:keys}'::text[] || string_to_array(NEW.scopes, ' '))
      FOR SHARE OF t, u;
    IF NOT FOUND THEN
      RAISE EXCEPTION 'identity: the minter''s token is no longer valid';
    END IF;
  END IF;
  INSERT INTO identity.key_digest (digest, key_id, kind) VALUES (decode(NEW.digest, 'hex'), NEW.id, NEW.kind);
  NEW.digest := '';
  NEW.minted_by_token := '';
  RETURN NEW;
END $$;

CREATE TRIGGER api_keys_digest_move BEFORE INSERT ON public.api_keys FOR EACH ROW EXECUTE FUNCTION identity.key_digest_move();
