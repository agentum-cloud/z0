-- Create "sessions" table
CREATE TABLE "sessions" (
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
  "user" text NOT NULL,
  "kind" text NOT NULL,
  "auth_time" timestamptz NULL,
  "client" text NULL,
  "amr" text NULL,
  "last_used_at" timestamptz NULL,
  "expires_at" timestamptz NULL,
  PRIMARY KEY ("id")
);
-- Create index "sessions_created_at_id_idx" to table: "sessions"
CREATE INDEX "sessions_created_at_id_idx" ON "sessions" ("created_at", "id") WHERE (deleted_at IS NULL);
-- Create index "sessions_updated_at_id_idx" to table: "sessions"
CREATE INDEX "sessions_updated_at_id_idx" ON "sessions" ("updated_at", "id") WHERE (deleted_at IS NULL);
-- Create index "sessions_user_created_at_id_idx" to table: "sessions"
CREATE INDEX "sessions_user_created_at_id_idx" ON "sessions" ("user", "created_at", "id") WHERE (deleted_at IS NULL);
