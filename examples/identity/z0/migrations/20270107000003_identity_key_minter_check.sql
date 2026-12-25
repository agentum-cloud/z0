-- A key is made and activated by core now (POST /api_keys, POST /api_keys/{id}/activate): the Hook of the resource names the minter's token and no
-- code of the module reads the minter's scopes any more. The bound is this trigger function, which is the only place that holds a key within
-- its minter: the key's scopes are within the token's (the list of a login is the module's whole list, WithScopes), its audience within the
-- token's, and the scope identity:keys, which no longer exists, is in no key. The minter's token is still locked live in the write.
-- The triggers api_keys_minter_check and api_keys_activator_check stay as 20261220000000 made them; only the function is replaced. An empty
-- minted_by_token is the app's own SQL, which names no minter: the column is left empty.
CREATE OR REPLACE FUNCTION identity.key_minter_check() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF NEW.minted_by_token <> '' THEN
    PERFORM 1 FROM identity.token t JOIN public.users u ON u.id = t.actor
      WHERE t.id = NEW.minted_by_token::uuid AND t.kind = 'access' AND t.client_id IS NULL AND t.actor::text = NEW.actor
        AND t.revoked_at IS NULL AND t.expires_at > clock_timestamp() AND u.disabled_at IS NULL AND u.deleted_at IS NULL
        AND string_to_array(NEW.scopes, ' ') <@ t.scopes AND NOT 'identity:keys' = ANY (string_to_array(NEW.scopes, ' '))
        AND string_to_array(NEW.audience, ' ') <@ t.audience
      FOR SHARE OF t, u;
    IF NOT FOUND THEN
      RAISE EXCEPTION 'identity: the minter''s token is no longer valid';
    END IF;
  END IF;
  NEW.minted_by_token := '';
  RETURN NEW;
END $$;
