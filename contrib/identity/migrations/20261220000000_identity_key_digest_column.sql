-- The digest of a key is the column api_keys.digest, a Digest field of z0: the lowercase hex of the SHA-256 of the whole key (prefix
-- included), NULL while the key is pending, unique among the keys not deleted. This file moves what identity.key_digest held into it
-- and drops that table, so every key that exists still verifies; the status of a key that has a digest is `active`, any other is `pending`
-- (it never verified: z0 retires it after 24 hours). The columns and the index are the ones `z0 migrate diff` writes for APIKey, so once
-- this file is in the directory `migrate diff` finds nothing to add for api_keys.
-- A database that holds keys: apply this file BEFORE `migrate diff` (diff first writes a NOT NULL column and a unique index that PostgreSQL
-- refuses on the rows that exist). A new database has no keys, so it goes after `migrate diff` and the migrations that make api_keys. Apply it once. The release before it
-- cannot verify a key once it is applied.
ALTER TABLE public.api_keys ALTER COLUMN digest DROP NOT NULL, ALTER COLUMN prefix DROP NOT NULL;
ALTER TABLE public.api_keys ADD COLUMN IF NOT EXISTS status text;

UPDATE public.api_keys SET digest = NULL WHERE digest = '';
UPDATE public.api_keys k SET digest = encode(d.digest, 'hex'), kind = coalesce(k.kind, d.kind), status = 'active'
  FROM identity.key_digest d WHERE d.key_id = k.id;
UPDATE public.api_keys SET status = 'pending' WHERE status IS NULL;

ALTER TABLE public.api_keys ALTER COLUMN status SET NOT NULL;
CREATE UNIQUE INDEX IF NOT EXISTS api_keys_digest_key ON public.api_keys (digest) WHERE (deleted_at IS NULL);

-- The trigger keeps the one check that is not core's: the minter's token is live in the inserting transaction (see 20261217000000).
-- An empty minted_by_token is the app's own SQL, which names no minter. The column is left empty.
DROP TRIGGER IF EXISTS api_keys_digest_move ON public.api_keys;
DROP FUNCTION IF EXISTS identity.key_digest_move();

CREATE FUNCTION identity.key_minter_check() RETURNS trigger LANGUAGE plpgsql AS $$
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
  NEW.minted_by_token := '';
  RETURN NEW;
END $$;

CREATE TRIGGER api_keys_minter_check BEFORE INSERT ON public.api_keys FOR EACH ROW EXECUTE FUNCTION identity.key_minter_check();
-- The same check on the update that activates a pending key (the Hook names the activator's token), as the activate is a write too.
CREATE TRIGGER api_keys_activator_check BEFORE UPDATE ON public.api_keys FOR EACH ROW
  WHEN (OLD.status = 'pending' AND NEW.status = 'active') EXECUTE FUNCTION identity.key_minter_check();

DROP TABLE identity.key_digest;
