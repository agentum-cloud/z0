-- Modify "api_keys" table: the columns digest and minted_by_token of the mint (Secrets, always empty once written; the trigger of the
-- next migration, the copy of contrib/identity's identity_key_digest_move, empties them)
ALTER TABLE "api_keys" ADD COLUMN "digest" text NULL, ADD COLUMN "minted_by_token" text NULL;
UPDATE "api_keys" SET "digest" = '', "minted_by_token" = '';
ALTER TABLE "api_keys" ALTER COLUMN "digest" SET NOT NULL, ALTER COLUMN "minted_by_token" SET NOT NULL;
