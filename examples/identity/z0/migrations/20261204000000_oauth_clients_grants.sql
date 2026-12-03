-- Create "oauth_clients" table
CREATE TABLE "oauth_clients" (
  "id" uuid NOT NULL,
  "version" bigint NOT NULL,
  "created_at" timestamptz NOT NULL,
  "updated_at" timestamptz NOT NULL,
  "created_by" text NULL,
  "updated_by" text NULL,
  "deleted_at" timestamptz NULL,
  "deleted_by" text NULL,
  "client_id" text NULL,
  "name" text NOT NULL,
  "redirect_uris" jsonb NOT NULL,
  "allowed_scopes" text NOT NULL,
  "kind_ceiling" text NOT NULL,
  "token_endpoint_auth_method" text NOT NULL,
  "pkce_required" boolean NOT NULL,
  "trusted" boolean NOT NULL,
  "source" text NOT NULL,
  "secret" text NULL,
  "owner" text NULL,
  "ceiling_set_by_kind" text NULL,
  "ceiling_set_by_actor" text NULL,
  "trusted_set_by_kind" text NULL,
  "trusted_set_by_actor" text NULL,
  "pkce_set_by_kind" text NULL,
  "pkce_set_by_actor" text NULL,
  PRIMARY KEY ("id")
);
-- Create index "oauth_clients_client_id_key" to table: "oauth_clients"
CREATE UNIQUE INDEX "oauth_clients_client_id_key" ON "oauth_clients" ("client_id") WHERE (deleted_at IS NULL);
-- Create index "oauth_clients_created_at_id_idx" to table: "oauth_clients"
CREATE INDEX "oauth_clients_created_at_id_idx" ON "oauth_clients" ("created_at", "id") WHERE (deleted_at IS NULL);
-- Create index "oauth_clients_updated_at_id_idx" to table: "oauth_clients"
CREATE INDEX "oauth_clients_updated_at_id_idx" ON "oauth_clients" ("updated_at", "id") WHERE (deleted_at IS NULL);
-- Create index "oauth_clients_kind_ceiling_created_at_id_idx" to table: "oauth_clients"
CREATE INDEX "oauth_clients_kind_ceiling_created_at_id_idx" ON "oauth_clients" ("kind_ceiling", "created_at", "id") WHERE (deleted_at IS NULL);
-- Create index "oauth_clients_owner_created_at_id_idx" to table: "oauth_clients"
CREATE INDEX "oauth_clients_owner_created_at_id_idx" ON "oauth_clients" ("owner", "created_at", "id") WHERE (deleted_at IS NULL);
-- Create "oauth_grants" table
CREATE TABLE "oauth_grants" (
  "id" uuid NOT NULL,
  "version" bigint NOT NULL,
  "created_at" timestamptz NOT NULL,
  "updated_at" timestamptz NOT NULL,
  "created_by" text NULL,
  "updated_by" text NULL,
  "deleted_at" timestamptz NULL,
  "deleted_by" text NULL,
  "actor" text NOT NULL,
  "client_id" text NOT NULL,
  "scopes" text NOT NULL,
  "audience" text NOT NULL,
  "consent_kind" text NOT NULL,
  "revoked_at" timestamptz NULL,
  PRIMARY KEY ("id")
);
-- Create index "oauth_grants_created_at_id_idx" to table: "oauth_grants"
CREATE INDEX "oauth_grants_created_at_id_idx" ON "oauth_grants" ("created_at", "id") WHERE (deleted_at IS NULL);
-- Create index "oauth_grants_updated_at_id_idx" to table: "oauth_grants"
CREATE INDEX "oauth_grants_updated_at_id_idx" ON "oauth_grants" ("updated_at", "id") WHERE (deleted_at IS NULL);
-- Create index "oauth_grants_actor_created_at_id_idx" to table: "oauth_grants"
CREATE INDEX "oauth_grants_actor_created_at_id_idx" ON "oauth_grants" ("actor", "created_at", "id") WHERE (deleted_at IS NULL);
-- Create index "oauth_grants_client_id_created_at_id_idx" to table: "oauth_grants"
CREATE INDEX "oauth_grants_client_id_created_at_id_idx" ON "oauth_grants" ("client_id", "created_at", "id") WHERE (deleted_at IS NULL);
