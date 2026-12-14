-- Modify "users" table
ALTER TABLE "users" ADD COLUMN "mfa_pending_until" timestamptz NULL, DROP COLUMN "mfa_pending";
