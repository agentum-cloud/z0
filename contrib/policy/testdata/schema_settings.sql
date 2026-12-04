-- the DDL of the Setting fixture of engine_settings_test.go (z0 ddl output but for the default of redacted, which keeps the raw inserts of the tests short; z0_idempotency cut out)

CREATE TABLE "settings" (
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
  "key" text NOT NULL,
  "value" text NULL,
  "status" text NOT NULL,
  "proposal" text NOT NULL,
  "proposed_value" text NULL,
  "proposed_by" text NULL,
  "proposed_via" text NULL,
  "proposers" text NULL,
  "base" text NULL,
  "redacted" boolean NOT NULL DEFAULT true,
  PRIMARY KEY ("id")
);

CREATE UNIQUE INDEX "settings_key_key" ON "settings" ("key") WHERE (deleted_at IS NULL);

CREATE INDEX "settings_created_at_id_idx" ON "settings" ("created_at", "id") WHERE (deleted_at IS NULL);

CREATE INDEX "settings_updated_at_id_idx" ON "settings" ("updated_at", "id") WHERE (deleted_at IS NULL);

CREATE INDEX "settings_status_created_at_id_idx" ON "settings" ("status", "created_at", "id") WHERE (deleted_at IS NULL);

CREATE INDEX "settings_base_created_at_id_idx" ON "settings" ("base", "created_at", "id") WHERE (deleted_at IS NULL);
