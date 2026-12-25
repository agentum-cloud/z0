-- Create "flow_scans" table
CREATE TABLE "flow_scans" (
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
  "scanned_until" timestamptz NULL,
  "scan_reach" timestamptz NULL,
  "flow_version_id" uuid NOT NULL,
  PRIMARY KEY ("id"),
  CONSTRAINT "flow_scans_flow_version_id_fkey" FOREIGN KEY ("flow_version_id") REFERENCES "flow_versions" ("id") ON UPDATE NO ACTION ON DELETE NO ACTION
);
-- Create index "flow_scans_flow_version_id_key" to table: "flow_scans"
CREATE UNIQUE INDEX "flow_scans_flow_version_id_key" ON "flow_scans" ("flow_version_id") WHERE (deleted_at IS NULL);
-- Create index "flow_scans_created_at_id_idx" to table: "flow_scans"
CREATE INDEX "flow_scans_created_at_id_idx" ON "flow_scans" ("created_at", "id") WHERE (deleted_at IS NULL);
-- Create index "flow_scans_updated_at_id_idx" to table: "flow_scans"
CREATE INDEX "flow_scans_updated_at_id_idx" ON "flow_scans" ("updated_at", "id") WHERE (deleted_at IS NULL);
