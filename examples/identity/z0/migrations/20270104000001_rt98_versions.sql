-- RT98: a version is immutable, the pointer on the parent moves by `activate` alone. Ids are kept.
-- Modify "decision_versions" table
ALTER TABLE "decision_versions" DROP COLUMN "status";
-- Modify "decisions" table
ALTER TABLE "decisions" ALTER COLUMN "active_version_id" TYPE uuid USING "active_version_id"::uuid, ADD
CONSTRAINT "decisions_active_version_id_fkey" FOREIGN KEY ("active_version_id") REFERENCES "decision_versions" ("id") ON UPDATE NO ACTION ON DELETE NO ACTION;
-- Create index "decisions_active_version_id_created_at_id_idx" to table: "decisions"
CREATE INDEX "decisions_active_version_id_created_at_id_idx" ON "decisions" ("active_version_id", "created_at", "id") WHERE (deleted_at IS NULL);
-- Modify "flows" table
ALTER TABLE "flows" ALTER COLUMN "active_version_id" TYPE uuid USING "active_version_id"::uuid, ADD COLUMN "activated_at" timestamptz NULL, ADD COLUMN "trigger_type" text NULL, ADD
CONSTRAINT "flows_active_version_id_fkey" FOREIGN KEY ("active_version_id") REFERENCES "flow_versions" ("id") ON UPDATE NO ACTION ON DELETE NO ACTION;
-- The flow now holds what its version in force held: the instant of the activation and the trigger type.
UPDATE "flows" SET "activated_at" = v."activated_at", "trigger_type" = v."trigger_type" FROM "flow_versions" v WHERE v."id" = "flows"."active_version_id";
-- Modify "flow_versions" table
ALTER TABLE "flow_versions" DROP COLUMN "status", DROP COLUMN "activated_at";
-- Create index "flows_trigger_type_created_at_id_idx" to table: "flows"
CREATE INDEX "flows_trigger_type_created_at_id_idx" ON "flows" ("trigger_type", "created_at", "id") WHERE (deleted_at IS NULL);
-- Create index "flows_active_version_id_created_at_id_idx" to table: "flows"
CREATE INDEX "flows_active_version_id_created_at_id_idx" ON "flows" ("active_version_id", "created_at", "id") WHERE (deleted_at IS NULL);
