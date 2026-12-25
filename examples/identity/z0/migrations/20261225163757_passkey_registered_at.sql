-- Modify "passkeys" table
ALTER TABLE "passkeys" ADD COLUMN "registered_at" timestamptz NULL;
-- The passkeys made before the column: the instant is their credential's
UPDATE "passkeys" SET "registered_at" = c."created_at" FROM "passkey_credential" c WHERE c."passkey_id" = "passkeys"."id";
