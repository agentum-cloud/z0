-- The digest of the enrol challenge an unconfirmed authenticator was made for (NULL: made by POST /mfa/totp, or by no challenge). The enrolment page
-- shows an unconfirmed secret again only to the challenge it was made for; any other challenge makes a new one. A nullable column with no default:
-- no rewrite and no scan. Apply after 20261208000000_identity_mfa.sql.
ALTER TABLE identity.mfa ADD COLUMN IF NOT EXISTS challenge bytea NULL;
