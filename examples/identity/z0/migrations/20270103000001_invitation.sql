-- Create "invitations" table
CREATE TABLE "invitations" (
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
  "email" text NOT NULL,
  "state" text NOT NULL,
  "expires_at" timestamptz NOT NULL,
  "sent_at" timestamptz NULL,
  "token_hash" text NULL,
  PRIMARY KEY ("id")
);
-- Create index "invitations_created_at_id_idx" to table: "invitations"
CREATE INDEX "invitations_created_at_id_idx" ON "invitations" ("created_at", "id") WHERE (deleted_at IS NULL);
-- Create index "invitations_updated_at_id_idx" to table: "invitations"
CREATE INDEX "invitations_updated_at_id_idx" ON "invitations" ("updated_at", "id") WHERE (deleted_at IS NULL);
-- Create index "invitations_email_created_at_id_idx" to table: "invitations"
CREATE INDEX "invitations_email_created_at_id_idx" ON "invitations" ("email", "created_at", "id") WHERE (deleted_at IS NULL);
-- Create index "invitations_state_created_at_id_idx" to table: "invitations"
CREATE INDEX "invitations_state_created_at_id_idx" ON "invitations" ("state", "created_at", "id") WHERE (deleted_at IS NULL);
-- Create index "invitations_token_hash_idx" to table: "invitations"
CREATE INDEX "invitations_token_hash_idx" ON "invitations" ("token_hash") WHERE (deleted_at IS NULL);
