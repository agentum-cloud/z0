-- A session record lives as long as its login family: a token inserted into the family (a refresh issues a new pair) raises the record's expires_at to the
-- end of that token, in the transaction of the insert. Without it the record kept the end of the first refresh token, so Prune ended the record of a family that
-- refreshes still (which revoked the family) and the account page hid it. The record's end is only lowered otherwise (identity.session_mirror, when the last live
-- token is revoked). The login's own tokens are inserted before its record exists (identity.session_made reads them): this changes nothing for them.
-- Apply after 20261231000002_identity_sessions.sql.
CREATE FUNCTION identity.session_extend() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  UPDATE public.sessions s SET expires_at = NEW.expires_at WHERE s.id = NEW.family AND s.deleted_at IS NULL AND s.expires_at < NEW.expires_at;
  RETURN NULL;
END $$;
CREATE TRIGGER token_session_extend AFTER INSERT ON identity.token FOR EACH ROW EXECUTE FUNCTION identity.session_extend();
