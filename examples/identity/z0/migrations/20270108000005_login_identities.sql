-- Modify "users" table
ALTER TABLE "users" DROP COLUMN "external_id";
-- Create "login_identities" table
CREATE TABLE "login_identities" (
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
  "issuer" text NOT NULL,
  "subject" text NOT NULL,
  "user_id" uuid NOT NULL,
  PRIMARY KEY ("id"),
  CONSTRAINT "login_identities_user_id_fkey" FOREIGN KEY ("user_id") REFERENCES "users" ("id") ON UPDATE NO ACTION ON DELETE NO ACTION
);
-- Create index "login_identities_created_at_id_idx" to table: "login_identities"
CREATE INDEX "login_identities_created_at_id_idx" ON "login_identities" ("created_at", "id") WHERE (deleted_at IS NULL);
-- Create index "login_identities_issuer_subject_key" to table: "login_identities"
CREATE UNIQUE INDEX "login_identities_issuer_subject_key" ON "login_identities" ("issuer", "subject") WHERE (deleted_at IS NULL);
-- Create index "login_identities_updated_at_id_idx" to table: "login_identities"
CREATE INDEX "login_identities_updated_at_id_idx" ON "login_identities" ("updated_at", "id") WHERE (deleted_at IS NULL);
-- Create index "login_identities_user_id_created_at_id_idx" to table: "login_identities"
CREATE INDEX "login_identities_user_id_created_at_id_idx" ON "login_identities" ("user_id", "created_at", "id") WHERE (deleted_at IS NULL);
