-- the tables of records_test.go

CREATE TABLE "notes" (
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
  "title" text NULL,
  "team_id" text NULL,
  "stage" text NOT NULL,
  "amount" numeric(10,2) NULL,
  "due" timestamptz NULL,
  "owner_id" uuid NULL,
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
  "created_kind" text NULL,
  "created_via" text NULL,
  "updated_by" text NULL,
  "deleted_at" timestamptz NULL,
  "deleted_by" text NULL,
  "team_id" text NULL,
  "user" text NULL,
  "active" boolean NULL,
  "role" text NULL,
  "approval_limit" numeric(10,0) NULL,
  "valid_until" timestamptz NULL,
  "delegate" text NULL,
  "delegate_ends" timestamptz NULL,
  PRIMARY KEY ("id")
);

ALTER TABLE "notes" ADD CONSTRAINT "notes_owner_id_fkey" FOREIGN KEY ("owner_id") REFERENCES "seats" ("id") ON UPDATE NO ACTION ON DELETE NO ACTION;

CREATE INDEX "seats_created_at_id_idx" ON "seats" ("created_at", "id") WHERE (deleted_at IS NULL);

CREATE INDEX "seats_updated_at_id_idx" ON "seats" ("updated_at", "id") WHERE (deleted_at IS NULL);

CREATE INDEX "seats_team_id_idx" ON "seats" ("team_id") WHERE (deleted_at IS NULL);

CREATE TABLE "z0_idempotency" (
  "actor" text NOT NULL,
  "key" text NOT NULL,
  "fingerprint" bytea NOT NULL,
  "value" bytea NOT NULL,
  "created_at" timestamptz NOT NULL,
  PRIMARY KEY ("actor", "key")
);

CREATE INDEX "z0_idempotency_created_at_idx" ON "z0_idempotency" ("created_at");

CREATE TABLE "z0_operator_log" (
  "id" uuid NOT NULL,
  "at" timestamptz NOT NULL,
  "actor" text NOT NULL,
  "kind" text NOT NULL,
  "action" text NOT NULL,
  "key" text NOT NULL,
  "old_digest" text NULL,
  "new_digest" text NULL,
  "reason" text NOT NULL,
  "request_id" text NULL,
  PRIMARY KEY ("id")
);

CREATE INDEX "z0_operator_log_at_idx" ON "z0_operator_log" ("at", "id");

CREATE TABLE "decisions" (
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
  "name" text NOT NULL,
  "title" text NULL,
  "description" text NULL,
  "resource" text NULL,
  "active_version_id" text NULL,
  PRIMARY KEY ("id")
);

CREATE UNIQUE INDEX "decisions_name_key" ON "decisions" ("name") WHERE (deleted_at IS NULL);

CREATE UNIQUE INDEX "decisions_resource_key" ON "decisions" ("resource") WHERE (deleted_at IS NULL);

CREATE INDEX "decisions_created_at_id_idx" ON "decisions" ("created_at", "id") WHERE (deleted_at IS NULL);

CREATE INDEX "decisions_updated_at_id_idx" ON "decisions" ("updated_at", "id") WHERE (deleted_at IS NULL);


CREATE TABLE "decision_versions" (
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
  "table" jsonb NOT NULL,
  "reason" text NULL,
  "warnings" jsonb NULL,
  "status" text NOT NULL,
  "decision_id" uuid NOT NULL,
  PRIMARY KEY ("id"),
  CONSTRAINT "decision_versions_decision_id_fkey" FOREIGN KEY ("decision_id") REFERENCES "decisions" ("id") ON UPDATE NO ACTION ON DELETE NO ACTION
);

CREATE INDEX "decision_versions_created_at_id_idx" ON "decision_versions" ("created_at", "id") WHERE (deleted_at IS NULL);

CREATE INDEX "decision_versions_updated_at_id_idx" ON "decision_versions" ("updated_at", "id") WHERE (deleted_at IS NULL);

CREATE INDEX "decision_versions_status_created_at_id_idx" ON "decision_versions" ("status", "created_at", "id") WHERE (deleted_at IS NULL);

CREATE INDEX "decision_versions_decision_id_created_at_id_idx" ON "decision_versions" ("decision_id", "created_at", "id") WHERE (deleted_at IS NULL);

CREATE TABLE "decision_approvals" (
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
  "record_version" bigint NOT NULL,
  "reason" text NULL,
  "decision_version_id" uuid NOT NULL,
  PRIMARY KEY ("id"),
  CONSTRAINT "decision_approvals_decision_version_id_fkey" FOREIGN KEY ("decision_version_id") REFERENCES "decision_versions" ("id") ON UPDATE NO ACTION ON DELETE NO ACTION
);

CREATE UNIQUE INDEX "decision_approvals_decision_version_id_record_version__a9e8b1b8" ON "decision_approvals" ("decision_version_id", "record_version", "created_by") WHERE (deleted_at IS NULL);

CREATE INDEX "decision_approvals_created_at_id_idx" ON "decision_approvals" ("created_at", "id") WHERE (deleted_at IS NULL);

CREATE INDEX "decision_approvals_updated_at_id_idx" ON "decision_approvals" ("updated_at", "id") WHERE (deleted_at IS NULL);

CREATE INDEX "decision_approvals_decision_version_id_created_at_id_idx" ON "decision_approvals" ("decision_version_id", "created_at", "id") WHERE (deleted_at IS NULL);
