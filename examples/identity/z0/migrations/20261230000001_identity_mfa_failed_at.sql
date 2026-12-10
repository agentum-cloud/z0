-- The instant of the last wrong TOTP code of a factor. The count in failures halves each hour since it (a right TOTP code no longer clears it; a recovery
-- code still does, and clears failed_at). NULL reads as no decay: a factor with failures and no instant keeps its count. Apply after
-- 20261209000000_identity_mfa_failures.sql.
ALTER TABLE identity.mfa ADD COLUMN IF NOT EXISTS failed_at timestamptz NULL;
