-- Create "decisions" table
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
-- Create index "decisions_name_key" to table: "decisions"
CREATE UNIQUE INDEX "decisions_name_key" ON "decisions" ("name") WHERE (deleted_at IS NULL);
-- Create index "decisions_resource_key" to table: "decisions"
CREATE UNIQUE INDEX "decisions_resource_key" ON "decisions" ("resource") WHERE (deleted_at IS NULL);
-- Create index "decisions_created_at_id_idx" to table: "decisions"
CREATE INDEX "decisions_created_at_id_idx" ON "decisions" ("created_at", "id") WHERE (deleted_at IS NULL);
-- Create index "decisions_updated_at_id_idx" to table: "decisions"
CREATE INDEX "decisions_updated_at_id_idx" ON "decisions" ("updated_at", "id") WHERE (deleted_at IS NULL);
-- Create "decision_versions" table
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
  "status" text NOT NULL,
  "decision_id" uuid NOT NULL,
  PRIMARY KEY ("id"),
  CONSTRAINT "decision_versions_decision_id_fkey" FOREIGN KEY ("decision_id") REFERENCES "decisions" ("id") ON UPDATE NO ACTION ON DELETE NO ACTION
);
-- Create index "decision_versions_created_at_id_idx" to table: "decision_versions"
CREATE INDEX "decision_versions_created_at_id_idx" ON "decision_versions" ("created_at", "id") WHERE (deleted_at IS NULL);
-- Create index "decision_versions_updated_at_id_idx" to table: "decision_versions"
CREATE INDEX "decision_versions_updated_at_id_idx" ON "decision_versions" ("updated_at", "id") WHERE (deleted_at IS NULL);
-- Create index "decision_versions_status_created_at_id_idx" to table: "decision_versions"
CREATE INDEX "decision_versions_status_created_at_id_idx" ON "decision_versions" ("status", "created_at", "id") WHERE (deleted_at IS NULL);
-- Create index "decision_versions_decision_id_created_at_id_idx" to table: "decision_versions"
CREATE INDEX "decision_versions_decision_id_created_at_id_idx" ON "decision_versions" ("decision_id", "created_at", "id") WHERE (deleted_at IS NULL);
-- Create "decision_approvals" table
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
-- Create index "decision_approvals_created_at_id_idx" to table: "decision_approvals"
CREATE INDEX "decision_approvals_created_at_id_idx" ON "decision_approvals" ("created_at", "id") WHERE (deleted_at IS NULL);
-- Create index "decision_approvals_updated_at_id_idx" to table: "decision_approvals"
CREATE INDEX "decision_approvals_updated_at_id_idx" ON "decision_approvals" ("updated_at", "id") WHERE (deleted_at IS NULL);
-- Create index "decision_approvals_decision_version_id_created_at_id_idx" to table: "decision_approvals"
CREATE INDEX "decision_approvals_decision_version_id_created_at_id_idx" ON "decision_approvals" ("decision_version_id", "created_at", "id") WHERE (deleted_at IS NULL);
