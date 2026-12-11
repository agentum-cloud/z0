-- Modify "oauth_clients" table
ALTER TABLE "oauth_clients" DROP COLUMN "secret", DROP COLUMN "secret_previous", DROP COLUMN "secret_previous_until";
-- Create "oauth_client_secrets" table
CREATE TABLE "oauth_client_secrets" (
  "id" uuid NOT NULL,
  "version" bigint NOT NULL,
  "created_at" timestamptz NOT NULL,
  "updated_at" timestamptz NOT NULL,
  "created_by" text NULL,
  "created_kind" text NULL,
  "created_via" text NULL,
  "updated_by" text NULL,
  "deleted_at" timestamptz NULL,
  "deleted_by" text NULL,
  "client" text NOT NULL,
  "secret" text NULL,
  "secret_previous" text NULL,
  "secret_previous_until" timestamptz NULL,
  PRIMARY KEY ("id")
);
-- Create index "oauth_client_secrets_client_key" to table: "oauth_client_secrets"
CREATE UNIQUE INDEX "oauth_client_secrets_client_key" ON "oauth_client_secrets" ("client") WHERE (deleted_at IS NULL);
-- Create index "oauth_client_secrets_secret_key" to table: "oauth_client_secrets"
CREATE UNIQUE INDEX "oauth_client_secrets_secret_key" ON "oauth_client_secrets" ("secret") WHERE (deleted_at IS NULL);
-- Create index "oauth_client_secrets_created_at_id_idx" to table: "oauth_client_secrets"
CREATE INDEX "oauth_client_secrets_created_at_id_idx" ON "oauth_client_secrets" ("created_at", "id") WHERE (deleted_at IS NULL);
-- Create index "oauth_client_secrets_updated_at_id_idx" to table: "oauth_client_secrets"
CREATE INDEX "oauth_client_secrets_updated_at_id_idx" ON "oauth_client_secrets" ("updated_at", "id") WHERE (deleted_at IS NULL);
