-- Create "mails" table
CREATE TABLE "mails" (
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
  "purpose" text NOT NULL,
  "ref" text NULL,
  "to" text NOT NULL,
  "locale" text NULL,
  "expires_in" bigint NULL,
  "code" text NULL,
  "state" text NOT NULL,
  "attempts" bigint NULL,
  PRIMARY KEY ("id")
);
-- Create index "mails_created_at_id_idx" to table: "mails"
CREATE INDEX "mails_created_at_id_idx" ON "mails" ("created_at", "id") WHERE (deleted_at IS NULL);
-- Create index "mails_updated_at_id_idx" to table: "mails"
CREATE INDEX "mails_updated_at_id_idx" ON "mails" ("updated_at", "id") WHERE (deleted_at IS NULL);
-- Create index "mails_purpose_created_at_id_idx" to table: "mails"
CREATE INDEX "mails_purpose_created_at_id_idx" ON "mails" ("purpose", "created_at", "id") WHERE (deleted_at IS NULL);
-- Create index "mails_state_created_at_id_idx" to table: "mails"
CREATE INDEX "mails_state_created_at_id_idx" ON "mails" ("state", "created_at", "id") WHERE (deleted_at IS NULL);
