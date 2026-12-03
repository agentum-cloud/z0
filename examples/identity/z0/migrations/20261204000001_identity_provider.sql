-- The provider's columns and table. A code and a browser session are rows of identity.token (the kinds were admitted by an earlier file); a code
-- carries what its redemption checks. Additive: no rewrite of the table, only catalogue changes.
ALTER TABLE identity.token ADD COLUMN redirect_uri text;
ALTER TABLE identity.token ADD COLUMN code_challenge text;
ALTER TABLE identity.token ADD COLUMN nonce text;

-- An authorization request, kept between /authorize, the login and the consent: the pages carry its id only, and it is consumed by the one
-- transaction that makes the code. digest is sha256 of the id, which is never stored.
CREATE TABLE identity.auth_request (
  digest bytea PRIMARY KEY CHECK (length(digest) = 32),
  client_id text NOT NULL,
  redirect_uri text NOT NULL,
  scopes text[] NOT NULL,
  audience text[] NOT NULL,
  code_challenge text,
  state text,
  nonce text,
  created_at timestamptz NOT NULL DEFAULT now(),
  expires_at timestamptz NOT NULL,
  consumed_at timestamptz);
CREATE INDEX auth_request_expires ON identity.auth_request (expires_at);

-- Deleting a client withdraws every grant of it and revokes every token that carries its client_id, in the transaction of the delete: the soft
-- delete (UPDATE of deleted_at, what the API does) and a hard DELETE of the row (SQL) alike, by two triggers on the one function (no foreign key:
-- a grant or a token names its client by the text client_id and must stay as a revoked row, not vanish with it). A restore does not bring them back.
CREATE FUNCTION identity.client_deleted() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE cid text := CASE WHEN TG_OP = 'DELETE' THEN OLD.client_id ELSE NEW.client_id END;
BEGIN
  UPDATE public.oauth_grants SET revoked_at = now(), version = version + 1, updated_at = now() WHERE client_id = cid AND revoked_at IS NULL AND deleted_at IS NULL;
  UPDATE identity.token SET revoked_at = now() WHERE client_id = cid AND revoked_at IS NULL;
  RETURN NULL;
END $$;
CREATE TRIGGER oauth_clients_deleted AFTER UPDATE OF deleted_at ON public.oauth_clients FOR EACH ROW
  WHEN (OLD.deleted_at IS NULL AND NEW.deleted_at IS NOT NULL) EXECUTE FUNCTION identity.client_deleted();
CREATE TRIGGER oauth_clients_removed AFTER DELETE ON public.oauth_clients FOR EACH ROW EXECUTE FUNCTION identity.client_deleted();
