-- Create "flow_tasks" table
CREATE TABLE "flow_tasks" (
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
  "schedule_started_at" timestamptz NOT NULL,
  "due_at" timestamptz NOT NULL,
  "flow_id" uuid NOT NULL,
  PRIMARY KEY ("id"),
  CONSTRAINT "flow_tasks_flow_id_fkey" FOREIGN KEY ("flow_id") REFERENCES "flows" ("id") ON UPDATE NO ACTION ON DELETE NO ACTION
);
-- Create index "flow_tasks_flow_id_schedule_started_at_key" to table: "flow_tasks"
CREATE UNIQUE INDEX "flow_tasks_flow_id_schedule_started_at_key" ON "flow_tasks" ("flow_id", "schedule_started_at") WHERE (deleted_at IS NULL);
-- Create index "flow_tasks_created_at_id_idx" to table: "flow_tasks"
CREATE INDEX "flow_tasks_created_at_id_idx" ON "flow_tasks" ("created_at", "id") WHERE (deleted_at IS NULL);
-- Create index "flow_tasks_updated_at_id_idx" to table: "flow_tasks"
CREATE INDEX "flow_tasks_updated_at_id_idx" ON "flow_tasks" ("updated_at", "id") WHERE (deleted_at IS NULL);
-- Create index "flow_tasks_due_at_created_at_id_idx" to table: "flow_tasks"
CREATE INDEX "flow_tasks_due_at_created_at_id_idx" ON "flow_tasks" ("due_at", "created_at", "id") WHERE (deleted_at IS NULL);
-- Create index "flow_tasks_flow_id_created_at_id_idx" to table: "flow_tasks"
CREATE INDEX "flow_tasks_flow_id_created_at_id_idx" ON "flow_tasks" ("flow_id", "created_at", "id") WHERE (deleted_at IS NULL);
