-- Modify "users" table
ALTER TABLE "users" ADD COLUMN "recovery_left" bigint NULL, ADD COLUMN "mfa_pending" boolean NULL, ADD COLUMN "mfa_locked_until" timestamptz NULL;
