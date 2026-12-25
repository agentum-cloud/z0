-- Deleting a client revokes every token that carries its client_id, in the transaction of the delete (a soft delete, what the engine does, and a
-- hard DELETE of the row, SQL, alike). It no longer touches the grants: the OAuthClient Hook of the delete ends each live grant of the client through
-- the engine (a delete of oauth_grant: the rows of the app judge it, it leaves its outbox row, and the trigger identity.grant_ended revokes the
-- tokens of that grant). A hard DELETE of a client row, which no engine call makes, therefore leaves its grants as they were and revokes the tokens.
-- A restore does not bring the tokens back. Apply it after 20261204000000_identity_provider.sql and 20261218000002_identity_grant_ended.sql.
CREATE OR REPLACE FUNCTION identity.client_deleted() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE cid text := CASE WHEN TG_OP = 'DELETE' THEN OLD.client_id ELSE NEW.client_id END;
BEGIN
  UPDATE identity.token SET revoked_at = now() WHERE client_id = cid AND revoked_at IS NULL;
  RETURN NULL;
END $$;
