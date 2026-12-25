-- Create "signing_keys" table
CREATE TABLE "signing_keys" (
  "id" uuid NOT NULL,
  "version" bigint NOT NULL,
  "created_at" timestamptz NOT NULL,
  "updated_at" timestamptz NOT NULL,
  "created_by" text NULL,
  "updated_by" text NULL,
  "deleted_at" timestamptz NULL,
  "deleted_by" text NULL,
  "kid" text NOT NULL,
  "alg" text NOT NULL,
  "public_jwk" jsonb NOT NULL,
  "private_enc" text NOT NULL,
  "status" text NOT NULL,
  "not_before" timestamptz NOT NULL,
  "retire_at" timestamptz NULL,
  PRIMARY KEY ("id")
);
-- Create index "signing_keys_kid_key" to table: "signing_keys"
CREATE UNIQUE INDEX "signing_keys_kid_key" ON "signing_keys" ("kid") WHERE (deleted_at IS NULL);
-- Create index "signing_keys_created_at_id_idx" to table: "signing_keys"
CREATE INDEX "signing_keys_created_at_id_idx" ON "signing_keys" ("created_at", "id") WHERE (deleted_at IS NULL);
-- Create index "signing_keys_updated_at_id_idx" to table: "signing_keys"
CREATE INDEX "signing_keys_updated_at_id_idx" ON "signing_keys" ("updated_at", "id") WHERE (deleted_at IS NULL);
-- Create index "signing_keys_alg_created_at_id_idx" to table: "signing_keys"
CREATE INDEX "signing_keys_alg_created_at_id_idx" ON "signing_keys" ("alg", "created_at", "id") WHERE (deleted_at IS NULL);
-- Create index "signing_keys_status_created_at_id_idx" to table: "signing_keys"
CREATE INDEX "signing_keys_status_created_at_id_idx" ON "signing_keys" ("status", "created_at", "id") WHERE (deleted_at IS NULL);
