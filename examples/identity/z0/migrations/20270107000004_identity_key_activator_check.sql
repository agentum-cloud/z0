-- The function of 20261231000003 split by the operation. The mint (INSERT) keeps every check: the minter's token is live, its actor and user are the
-- key's own, and the key's scopes and audience are within the token's, with no identity:keys; that is the key's one ceiling, set once. The activate
-- (UPDATE of a pending key to active) asks only that the activator's token (minted_by_token, which the Hook of the resource names) is live in this
-- write: the activator is a person the rows of api_keys:activate name, not the key's actor, and the key keeps acting as its minter with the scopes
-- it was made with. The triggers api_keys_minter_check and api_keys_activator_check stay; only the function is replaced. An empty minted_by_token
-- is the app's own SQL, which names no minter: the column is left empty.
CREATE OR REPLACE FUNCTION identity.key_minter_check() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF NEW.minted_by_token <> '' THEN
    IF TG_OP = 'INSERT' THEN
      PERFORM 1 FROM identity.token t JOIN public.users u ON u.id = t.actor
        WHERE t.id = NEW.minted_by_token::uuid AND t.kind = 'access' AND t.client_id IS NULL AND t.actor::text = NEW.actor
          AND t.revoked_at IS NULL AND t.expires_at > clock_timestamp() AND u.disabled_at IS NULL AND u.deleted_at IS NULL
          AND string_to_array(NEW.scopes, ' ') <@ t.scopes AND NOT 'identity:keys' = ANY (string_to_array(NEW.scopes, ' '))
          AND string_to_array(NEW.audience, ' ') <@ t.audience
        FOR SHARE OF t, u;
    ELSE
      PERFORM 1 FROM identity.token t JOIN public.users u ON u.id = t.actor
        WHERE t.id = NEW.minted_by_token::uuid AND t.kind = 'access' AND t.client_id IS NULL
          AND t.revoked_at IS NULL AND t.expires_at > clock_timestamp() AND u.disabled_at IS NULL AND u.deleted_at IS NULL
        FOR SHARE OF t, u;
    END IF;
    IF NOT FOUND THEN
      RAISE EXCEPTION 'identity: the minter''s token is no longer valid';
    END IF;
  END IF;
  NEW.minted_by_token := '';
  RETURN NEW;
END $$;
