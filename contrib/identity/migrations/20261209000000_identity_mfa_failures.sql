-- The wrong TOTP codes of a factor since its last right code or recovery code (RFC 4226 7.2); the setting identity.mfa.max_failures
-- caps it. A constant default: no rewrite.
ALTER TABLE identity.mfa ADD COLUMN failures integer NOT NULL DEFAULT 0;
