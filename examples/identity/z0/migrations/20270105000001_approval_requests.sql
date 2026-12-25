-- Modify "decision_versions" table
ALTER TABLE "decision_versions" DROP COLUMN "z0_writers";
-- Create "approval_requests" table
CREATE TABLE "approval_requests" (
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
  "operation" text NOT NULL,
  "resource" text NOT NULL,
  "record_id" text NULL,
  "record_version" bigint NULL,
  "input" jsonb NOT NULL,
  "secrets" jsonb NULL,
  "authors" jsonb NOT NULL,
  "expires_at" timestamptz NOT NULL,
  "status" text NOT NULL,
  PRIMARY KEY ("id")
);
-- Create index "approval_requests_created_at_id_idx" to table: "approval_requests"
CREATE INDEX "approval_requests_created_at_id_idx" ON "approval_requests" ("created_at", "id") WHERE (deleted_at IS NULL);
-- Create index "approval_requests_updated_at_id_idx" to table: "approval_requests"
CREATE INDEX "approval_requests_updated_at_id_idx" ON "approval_requests" ("updated_at", "id") WHERE (deleted_at IS NULL);
-- Create index "approval_requests_operation_created_at_id_idx" to table: "approval_requests"
CREATE INDEX "approval_requests_operation_created_at_id_idx" ON "approval_requests" ("operation", "created_at", "id") WHERE (deleted_at IS NULL);
-- Create index "approval_requests_resource_created_at_id_idx" to table: "approval_requests"
CREATE INDEX "approval_requests_resource_created_at_id_idx" ON "approval_requests" ("resource", "created_at", "id") WHERE (deleted_at IS NULL);
-- Create index "approval_requests_record_id_created_at_id_idx" to table: "approval_requests"
CREATE INDEX "approval_requests_record_id_created_at_id_idx" ON "approval_requests" ("record_id", "created_at", "id") WHERE (deleted_at IS NULL);
-- Create index "approval_requests_status_created_at_id_idx" to table: "approval_requests"
CREATE INDEX "approval_requests_status_created_at_id_idx" ON "approval_requests" ("status", "created_at", "id") WHERE (deleted_at IS NULL);
-- Create "approvals" table
CREATE TABLE "approvals" (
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
  "verdict" text NOT NULL,
  "by_author" boolean NOT NULL,
  "reason" text NULL,
  "approval_request_id" uuid NOT NULL,
  PRIMARY KEY ("id"),
  CONSTRAINT "approvals_approval_request_id_fkey" FOREIGN KEY ("approval_request_id") REFERENCES "approval_requests" ("id") ON UPDATE NO ACTION ON DELETE NO ACTION
);
-- Create index "approvals_created_at_id_idx" to table: "approvals"
CREATE INDEX "approvals_created_at_id_idx" ON "approvals" ("created_at", "id") WHERE (deleted_at IS NULL);
-- Create index "approvals_updated_at_id_idx" to table: "approvals"
CREATE INDEX "approvals_updated_at_id_idx" ON "approvals" ("updated_at", "id") WHERE (deleted_at IS NULL);
-- Create index "approvals_approval_request_id_created_at_id_idx" to table: "approvals"
CREATE INDEX "approvals_approval_request_id_created_at_id_idx" ON "approvals" ("approval_request_id", "created_at", "id") WHERE (deleted_at IS NULL);
