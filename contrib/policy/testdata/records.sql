-- the tables of records_test.go

CREATE TABLE "notes" (
  "id" uuid NOT NULL,
  "version" bigint NOT NULL,
  "created_at" timestamptz NOT NULL,
  "updated_at" timestamptz NOT NULL,
  "created_by" text NULL,
  "updated_by" text NULL,
  "deleted_at" timestamptz NULL,
  "deleted_by" text NULL,
  "title" text NULL,
  "team_id" text NULL,
  "stage" text NOT NULL,
  PRIMARY KEY ("id")
);

CREATE INDEX "notes_created_at_id_idx" ON "notes" ("created_at", "id") WHERE (deleted_at IS NULL);

CREATE INDEX "notes_updated_at_id_idx" ON "notes" ("updated_at", "id") WHERE (deleted_at IS NULL);

CREATE TABLE "seats" (
  "id" uuid NOT NULL,
  "version" bigint NOT NULL,
  "created_at" timestamptz NOT NULL,
  "updated_at" timestamptz NOT NULL,
  "created_by" text NULL,
  "updated_by" text NULL,
  "deleted_at" timestamptz NULL,
  "deleted_by" text NULL,
  "team_id" text NULL,
  "user" text NULL,
  "active" boolean NULL,
  PRIMARY KEY ("id")
);

CREATE INDEX "seats_created_at_id_idx" ON "seats" ("created_at", "id") WHERE (deleted_at IS NULL);

CREATE INDEX "seats_updated_at_id_idx" ON "seats" ("updated_at", "id") WHERE (deleted_at IS NULL);

CREATE TABLE "z0_idempotency" (
  "actor" text NOT NULL,
  "key" text NOT NULL,
  "fingerprint" bytea NOT NULL,
  "value" bytea NOT NULL,
  "created_at" timestamptz NOT NULL,
  PRIMARY KEY ("actor", "key")
);

CREATE INDEX "z0_idempotency_created_at_idx" ON "z0_idempotency" ("created_at");
