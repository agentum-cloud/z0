-- Ending a grant revokes every token hung on it, in the transaction of the write that ends it: the module's own withdraw (UPDATE of
-- revoked_at) and the delete of the API (UPDATE of deleted_at, which an admin's row may allow) alike, by two triggers on the one function.
-- This is the one place the tokens of a grant are revoked: no Go statement does it. The function also sets revoked_at when only deleted_at
-- was set, so a deleted grant is a revoked one. A restore is refused by the Hook and nothing brings the tokens back. Like
-- identity.client_deleted, no foreign key: a token names its grant by grant_id and stays as a revoked row.
-- A token that names no grant (grant_id NULL) of the same person and client ends with it, as the Go statement it replaced ended it.
-- Apply after the migration that creates the table oauth_grants.
CREATE FUNCTION identity.grant_ended() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  NEW.revoked_at := coalesce(NEW.revoked_at, now());
  UPDATE identity.token SET revoked_at = now() WHERE revoked_at IS NULL
    AND (grant_id = NEW.id OR (grant_id IS NULL AND actor::text = NEW.actor::text AND client_id = NEW.client_id)); -- a path that left grant_id NULL (cc.go)
  RETURN NEW;
END $$;
CREATE TRIGGER oauth_grants_revoked BEFORE UPDATE OF revoked_at ON public.oauth_grants FOR EACH ROW
  WHEN (OLD.revoked_at IS NULL AND NEW.revoked_at IS NOT NULL) EXECUTE FUNCTION identity.grant_ended();
CREATE TRIGGER oauth_grants_deleted BEFORE UPDATE OF deleted_at ON public.oauth_grants FOR EACH ROW
  WHEN (OLD.deleted_at IS NULL AND NEW.deleted_at IS NOT NULL) EXECUTE FUNCTION identity.grant_ended();
