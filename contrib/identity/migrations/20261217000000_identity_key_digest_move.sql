-- The mint is a create of api_keys through the API: its Hook fills the column digest (a Secret, in hex) and this trigger moves the digest
-- into identity.key_digest before the row is written, leaving the column empty, so a resource never holds it. A row with no digest is
-- refused (the length check of key_digest). The digest's row is written before the key's, so its reference is checked at the commit.
-- The Hook also fills minted_by_token (a Secret) with the id of the minter's access token, read before the create: the trigger refuses
-- the key unless that token is still live in the inserting SERIALIZABLE transaction (not revoked, not expired, its user enabled, the
-- scope identity:keys and the key's scopes held), and locks it FOR SHARE, so a change committed since the transaction's snapshot aborts
-- it (40001) and the retry refuses. An empty minted_by_token is the app's own SQL, which names no minter. The column is left empty.
-- Apply after the migration that adds the columns digest and minted_by_token to api_keys.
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
