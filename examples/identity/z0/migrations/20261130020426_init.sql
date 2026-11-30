-- Create "users" table
CREATE TABLE "users" (
  "id" uuid NOT NULL,
  "version" bigint NOT NULL,
  "created_at" timestamptz NOT NULL,
  "updated_at" timestamptz NOT NULL,
  "created_by" text NULL,
  "updated_by" text NULL,
  "deleted_at" timestamptz NULL,
  "deleted_by" text NULL,
  "email" text NOT NULL,
  "email_key" text NOT NULL,
  "email_verified_at" timestamptz NULL,
  "disabled_at" timestamptz NULL,
  "external_id" text NULL,
  "display_name" text NULL,
  PRIMARY KEY ("id")
);
-- Create index "users_email_key_key" to table: "users"
CREATE UNIQUE INDEX "users_email_key_key" ON "users" ("email_key") WHERE (deleted_at IS NULL);
-- Create index "users_external_id_key" to table: "users"
CREATE UNIQUE INDEX "users_external_id_key" ON "users" ("external_id") WHERE (deleted_at IS NULL);
-- Create index "users_created_at_id_idx" to table: "users"
CREATE INDEX "users_created_at_id_idx" ON "users" ("created_at", "id") WHERE (deleted_at IS NULL);
-- Create index "users_updated_at_id_idx" to table: "users"
CREATE INDEX "users_updated_at_id_idx" ON "users" ("updated_at", "id") WHERE (deleted_at IS NULL);
-- Create index "users_email_created_at_id_idx" to table: "users"
CREATE INDEX "users_email_created_at_id_idx" ON "users" ("email", "created_at", "id") WHERE (deleted_at IS NULL);
-- Create "notes" table
CREATE TABLE "notes" (
  "id" uuid NOT NULL,
  "version" bigint NOT NULL,
  "created_at" timestamptz NOT NULL,
  "updated_at" timestamptz NOT NULL,
  "created_by" text NULL,
  "updated_by" text NULL,
  "deleted_at" timestamptz NULL,
  "deleted_by" text NULL,
  "text" text NOT NULL,
  PRIMARY KEY ("id")
);
-- Create index "notes_created_at_id_idx" to table: "notes"
CREATE INDEX "notes_created_at_id_idx" ON "notes" ("created_at", "id") WHERE (deleted_at IS NULL);
-- Create index "notes_updated_at_id_idx" to table: "notes"
CREATE INDEX "notes_updated_at_id_idx" ON "notes" ("updated_at", "id") WHERE (deleted_at IS NULL);
-- Create "api_keys" table
CREATE TABLE "api_keys" (
  "id" uuid NOT NULL,
  "version" bigint NOT NULL,
  "created_at" timestamptz NOT NULL,
  "updated_at" timestamptz NOT NULL,
  "created_by" text NULL,
  "updated_by" text NULL,
  "deleted_at" timestamptz NULL,
  "deleted_by" text NULL,
  "name" text NOT NULL,
  "actor" text NOT NULL,
  "prefix" text NOT NULL,
  "scopes" text NOT NULL,
  "audience" text NOT NULL,
  "expires_at" timestamptz NULL,
  "last_used_at" timestamptz NULL,
  "minted_by_family" text NULL,
  PRIMARY KEY ("id")
);
-- Create index "api_keys_created_at_id_idx" to table: "api_keys"
CREATE INDEX "api_keys_created_at_id_idx" ON "api_keys" ("created_at", "id") WHERE (deleted_at IS NULL);
-- Create index "api_keys_updated_at_id_idx" to table: "api_keys"
CREATE INDEX "api_keys_updated_at_id_idx" ON "api_keys" ("updated_at", "id") WHERE (deleted_at IS NULL);
-- Create index "api_keys_actor_created_at_id_idx" to table: "api_keys"
CREATE INDEX "api_keys_actor_created_at_id_idx" ON "api_keys" ("actor", "created_at", "id") WHERE (deleted_at IS NULL);
-- Create "z0_idempotency" table
CREATE TABLE "z0_idempotency" (
  "actor" text NOT NULL,
  "key" text NOT NULL,
  "fingerprint" bytea NOT NULL,
  "value" bytea NOT NULL,
  "created_at" timestamptz NOT NULL,
  PRIMARY KEY ("actor", "key")
);
-- Create index "z0_idempotency_created_at_idx" to table: "z0_idempotency"
CREATE INDEX "z0_idempotency_created_at_idx" ON "z0_idempotency" ("created_at");
