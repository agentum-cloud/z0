-- What belongs to a person points to the account and goes with it: the user of a session, the actor of a key, a grant and a machine client, and the
-- client of a secret are edges now (a uuid column named <edge>_id with a foreign key, as "z0 migrate diff" makes from the schema), so a delete of a user
-- ends their sessions, keys, grants and links, each judged by the rows (docs/identity.md "Deleting a user"). Each column is renamed, converted and
-- given its foreign key and the edge's index only when the old column is there, so a database that has the new shape is left as it is. A row that names
-- no user (or no client) is deleted: such a row never verified or acted, since every verifier joins the user. A machine client whose actor is no user
-- stays as a deleted row with no actor, and its secret and grants are deleted; a live session, key or grant of a user who is deleted already is deleted too. oauth_clients.owner (who registered the client; created_by says it) is dropped. The foreign key of
-- identity.token.grant_id acts only at a hard erase of a grant (a grant is soft-deleted, and its tokens are revoked by identity.grant_ended).
-- Apply after the migrations that create the tables sessions, api_keys and, for a provider, oauth_clients, oauth_client_secrets and oauth_grants.

-- sessions.user -> user_id
DO $$
BEGIN
  IF EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema = 'public' AND table_name = 'sessions' AND column_name = 'user') THEN
    UPDATE public.sessions s SET deleted_at = now() WHERE s.deleted_at IS NULL AND EXISTS (SELECT 1 FROM public.users u WHERE u.id::text = lower(s."user") AND u.deleted_at IS NOT NULL); -- the trigger revokes the family
    DELETE FROM public.sessions s WHERE s."user" !~* '^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$' OR NOT EXISTS (SELECT 1 FROM public.users u WHERE u.id::text = lower(s."user"));
    ALTER TABLE public.sessions RENAME COLUMN "user" TO user_id;
    ALTER TABLE public.sessions ALTER COLUMN user_id TYPE uuid USING user_id::uuid;
    ALTER TABLE public.sessions ADD CONSTRAINT sessions_user_id_fkey FOREIGN KEY (user_id) REFERENCES public.users (id) ON UPDATE NO ACTION ON DELETE NO ACTION;
    ALTER INDEX IF EXISTS public.sessions_user_created_at_id_idx RENAME TO sessions_user_id_created_at_id_idx;
  END IF;
END $$;

-- api_keys.actor -> actor_id (the key's minter; the edge is Optional because the Hook fills it after the body is checked, and every key has one)
DO $$
BEGIN
  IF EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema = 'public' AND table_name = 'api_keys' AND column_name = 'actor') THEN
    UPDATE public.api_keys k SET deleted_at = now() WHERE k.deleted_at IS NULL AND EXISTS (SELECT 1 FROM public.users u WHERE u.id::text = lower(k.actor) AND u.deleted_at IS NOT NULL);
    DELETE FROM public.api_keys k WHERE k.actor !~* '^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$' OR NOT EXISTS (SELECT 1 FROM public.users u WHERE u.id::text = lower(k.actor));
    ALTER TABLE public.api_keys RENAME COLUMN actor TO actor_id;
    ALTER TABLE public.api_keys ALTER COLUMN actor_id TYPE uuid USING actor_id::uuid;
    ALTER TABLE public.api_keys ALTER COLUMN actor_id DROP NOT NULL;
    ALTER TABLE public.api_keys ADD CONSTRAINT api_keys_actor_id_fkey FOREIGN KEY (actor_id) REFERENCES public.users (id) ON UPDATE NO ACTION ON DELETE NO ACTION;
    ALTER INDEX IF EXISTS public.api_keys_actor_created_at_id_idx RENAME TO api_keys_actor_id_created_at_id_idx;
  END IF;
END $$;

-- the provider's tables: grants, clients and their secrets
DO $$
BEGIN
  IF to_regclass('public.oauth_grants') IS NOT NULL AND EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema = 'public' AND table_name = 'oauth_grants' AND column_name = 'actor') THEN
    UPDATE public.oauth_grants g SET deleted_at = now() WHERE g.deleted_at IS NULL AND EXISTS (SELECT 1 FROM public.users u WHERE u.id::text = lower(g.actor) AND u.deleted_at IS NOT NULL); -- the trigger revokes its tokens
    DELETE FROM identity.token t WHERE t.grant_id IN (SELECT g.id FROM public.oauth_grants g
      WHERE g.actor !~* '^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$' OR NOT EXISTS (SELECT 1 FROM public.users u WHERE u.id::text = lower(g.actor)));
    DELETE FROM public.oauth_grants g WHERE g.actor !~* '^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$' OR NOT EXISTS (SELECT 1 FROM public.users u WHERE u.id::text = lower(g.actor));
    ALTER TABLE public.oauth_grants RENAME COLUMN actor TO actor_id;
    ALTER TABLE public.oauth_grants ALTER COLUMN actor_id TYPE uuid USING actor_id::uuid;
    ALTER TABLE public.oauth_grants ADD CONSTRAINT oauth_grants_actor_id_fkey FOREIGN KEY (actor_id) REFERENCES public.users (id) ON UPDATE NO ACTION ON DELETE NO ACTION;
    ALTER INDEX IF EXISTS public.oauth_grants_actor_created_at_id_idx RENAME TO oauth_grants_actor_id_created_at_id_idx;
    ALTER INDEX IF EXISTS public.oauth_grants_actor_client_id_audience_key RENAME TO oauth_grants_actor_id_client_id_audience_key;
  END IF;
  IF to_regclass('public.oauth_clients') IS NOT NULL AND EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema = 'public' AND table_name = 'oauth_clients' AND column_name = 'actor') THEN
    -- the secret and the grants of a machine client that is deleted here go with it (a grant's trigger revokes its tokens)
    IF to_regclass('public.oauth_client_secrets') IS NOT NULL AND EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema = 'public' AND table_name = 'oauth_client_secrets' AND column_name = 'client') THEN
      UPDATE public.oauth_client_secrets sec SET deleted_at = coalesce(sec.deleted_at, now()) WHERE sec.deleted_at IS NULL AND sec."client" IN (SELECT c.id::text FROM public.oauth_clients c
        WHERE c.actor IS NOT NULL AND (c.actor !~* '^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$' OR NOT EXISTS (SELECT 1 FROM public.users u WHERE u.id::text = lower(c.actor))));
    END IF;
    IF to_regclass('public.oauth_grants') IS NOT NULL THEN
      UPDATE public.oauth_grants g SET deleted_at = now() WHERE g.deleted_at IS NULL AND g.client_id IN (SELECT c.client_id FROM public.oauth_clients c
        WHERE c.actor IS NOT NULL AND (c.actor !~* '^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$' OR NOT EXISTS (SELECT 1 FROM public.users u WHERE u.id::text = lower(c.actor))));
    END IF;
    UPDATE public.oauth_clients c SET actor = NULL, deleted_at = coalesce(c.deleted_at, now())
      WHERE c.actor IS NOT NULL AND (c.actor !~* '^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$' OR NOT EXISTS (SELECT 1 FROM public.users u WHERE u.id::text = lower(c.actor)));
    UPDATE public.oauth_clients SET actor = NULL WHERE actor = '';
    ALTER TABLE public.oauth_clients RENAME COLUMN actor TO actor_id;
    ALTER TABLE public.oauth_clients ALTER COLUMN actor_id TYPE uuid USING actor_id::uuid;
    ALTER TABLE public.oauth_clients ADD CONSTRAINT oauth_clients_actor_id_fkey FOREIGN KEY (actor_id) REFERENCES public.users (id) ON UPDATE NO ACTION ON DELETE NO ACTION;
    CREATE INDEX oauth_clients_actor_id_created_at_id_idx ON public.oauth_clients (actor_id, created_at, id) WHERE (deleted_at IS NULL);
  END IF;
  IF to_regclass('public.oauth_clients') IS NOT NULL AND EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema = 'public' AND table_name = 'oauth_clients' AND column_name = 'owner') THEN
    DROP INDEX IF EXISTS public.oauth_clients_owner_created_at_id_idx;
    ALTER TABLE public.oauth_clients DROP COLUMN owner;
  END IF;
  IF to_regclass('public.oauth_client_secrets') IS NOT NULL AND EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema = 'public' AND table_name = 'oauth_client_secrets' AND column_name = 'client') THEN
    DELETE FROM public.oauth_client_secrets s WHERE s."client" !~* '^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$' OR NOT EXISTS (SELECT 1 FROM public.oauth_clients c WHERE c.id::text = lower(s."client"));
    ALTER TABLE public.oauth_client_secrets RENAME COLUMN "client" TO oauth_client_id;
    ALTER TABLE public.oauth_client_secrets ALTER COLUMN oauth_client_id TYPE uuid USING oauth_client_id::uuid;
    ALTER TABLE public.oauth_client_secrets ADD CONSTRAINT oauth_client_secrets_oauth_client_id_fkey FOREIGN KEY (oauth_client_id) REFERENCES public.oauth_clients (id) ON UPDATE NO ACTION ON DELETE NO ACTION;
    ALTER INDEX IF EXISTS public.oauth_client_secrets_client_key RENAME TO oauth_client_secrets_oauth_client_id_key;
  END IF;
  -- a token names its grant: the foreign key acts at a hard erase of the grant only (a soft delete keeps the row, and identity.grant_ended revokes the tokens)
  IF to_regclass('public.oauth_grants') IS NOT NULL AND NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = to_regclass('identity.token') AND conname = 'token_grant_id_fkey') THEN
    DELETE FROM identity.token t WHERE t.grant_id IS NOT NULL AND NOT EXISTS (SELECT 1 FROM public.oauth_grants g WHERE g.id = t.grant_id);
    ALTER TABLE identity.token ADD CONSTRAINT token_grant_id_fkey FOREIGN KEY (grant_id) REFERENCES public.oauth_grants (id) ON DELETE CASCADE;
  END IF;
END $$;

-- The functions on the new names. Same bodies as 20261218000002 (the tokens of a grant), 20270101000000 (issued_max) and 20261231000004 (the key's
-- minter), with the actor read from actor_id.
CREATE OR REPLACE FUNCTION identity.grant_ended() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  NEW.revoked_at := coalesce(NEW.revoked_at, now());
  UPDATE identity.token SET revoked_at = now() WHERE revoked_at IS NULL
    AND (grant_id = NEW.id OR (grant_id IS NULL AND actor = NEW.actor_id AND client_id = NEW.client_id)); -- a path that left grant_id NULL (cc.go)
  RETURN NEW;
END $$;

CREATE OR REPLACE FUNCTION identity.issued_max(uid uuid) RETURNS timestamptz LANGUAGE plpgsql AS $$
DECLARE g timestamptz;
BEGIN
  IF to_regclass('public.oauth_grants') IS NOT NULL THEN
    SELECT max(updated_at) INTO g FROM public.oauth_grants WHERE actor_id = uid AND revoked_at IS NULL AND deleted_at IS NULL;
  END IF;
  RETURN greatest(g,
    (SELECT max(created_at) FROM identity.token WHERE actor = uid AND revoked_at IS NULL),
    (SELECT max(created_at) FROM identity.otp WHERE user_id = uid),
    (SELECT max(created_at) FROM public.api_keys WHERE actor_id = uid AND deleted_at IS NULL),
    (SELECT max(created_at) FROM public.login_identities WHERE user_id = uid AND deleted_at IS NULL),
    (SELECT greatest(max(created_at), max(confirmed_at)) FROM identity.mfa WHERE user_id = uid));
END $$;

CREATE OR REPLACE FUNCTION identity.key_minter_check() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF NEW.minted_by_token <> '' THEN
    IF TG_OP = 'INSERT' THEN
      PERFORM 1 FROM identity.token t JOIN public.users u ON u.id = t.actor
        WHERE t.id = NEW.minted_by_token::uuid AND t.kind = 'access' AND t.client_id IS NULL AND t.actor = NEW.actor_id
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
    -- a mint or an activate stamped at or below the cut of the key's user (cutK) is refused, read from the user row in this transaction: every cut
    -- deletes the user's keys in its own, so a key at or below it would be one the cut missed (Offboard.cut_inv)
    PERFORM 1 FROM public.users k WHERE k.id = NEW.actor_id
      AND CASE WHEN TG_OP = 'INSERT' THEN NEW.created_at ELSE NEW.updated_at END > coalesce(greatest(k.credentials_changed_at, k.factors_reset_at), '-infinity');
    IF NOT FOUND THEN
      RAISE EXCEPTION 'identity: the key is at or below the cut of its user';
    END IF;
  END IF;
  NEW.minted_by_token := '';
  RETURN NEW;
END $$;
