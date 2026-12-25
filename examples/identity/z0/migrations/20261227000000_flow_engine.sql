-- Create "flows" table
CREATE TABLE "flows" (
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
  "active_version_id" text NULL,
  "one_run_per_record" boolean NULL,
  PRIMARY KEY ("id")
);
-- Create index "flows_name_key" to table: "flows"
CREATE UNIQUE INDEX "flows_name_key" ON "flows" ("name") WHERE (deleted_at IS NULL);
-- Create index "flows_created_at_id_idx" to table: "flows"
CREATE INDEX "flows_created_at_id_idx" ON "flows" ("created_at", "id") WHERE (deleted_at IS NULL);
-- Create index "flows_updated_at_id_idx" to table: "flows"
CREATE INDEX "flows_updated_at_id_idx" ON "flows" ("updated_at", "id") WHERE (deleted_at IS NULL);
-- Create "z0_outbox" table
CREATE TABLE "z0_outbox" (
  "id" uuid NOT NULL,
  "handler" text NOT NULL,
  "resource" text NOT NULL,
  "record_id" uuid NOT NULL,
  "op" text NOT NULL,
  "version" bigint NOT NULL,
  "actor" text NULL,
  "created_at" timestamptz NOT NULL,
  "status" text NOT NULL,
  "attempts" integer NOT NULL,
  "due_at" timestamptz NOT NULL,
  "claimed_by" text NULL,
  "claimed_until" timestamptz NULL,
  "last_error" text NULL,
  "action" text NULL,
  "request_id" text NULL,
  "tags" text[] NULL,
  "internal_by" text NULL,
  PRIMARY KEY ("id", "handler")
);
-- Create index "z0_outbox_due_idx" to table: "z0_outbox"
CREATE INDEX "z0_outbox_due_idx" ON "z0_outbox" ("handler", "due_at", "id") WHERE (status = ANY (ARRAY['pending'::text, 'claimed'::text]));
-- Create "flow_versions" table
CREATE TABLE "flow_versions" (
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
  "definition" jsonb NOT NULL,
  "trigger_type" text NULL,
  "status" text NOT NULL,
  "flow_id" uuid NOT NULL,
  PRIMARY KEY ("id"),
  CONSTRAINT "flow_versions_flow_id_fkey" FOREIGN KEY ("flow_id") REFERENCES "flows" ("id") ON UPDATE NO ACTION ON DELETE NO ACTION
);
-- Create index "flow_versions_created_at_id_idx" to table: "flow_versions"
CREATE INDEX "flow_versions_created_at_id_idx" ON "flow_versions" ("created_at", "id") WHERE (deleted_at IS NULL);
-- Create index "flow_versions_updated_at_id_idx" to table: "flow_versions"
CREATE INDEX "flow_versions_updated_at_id_idx" ON "flow_versions" ("updated_at", "id") WHERE (deleted_at IS NULL);
-- Create index "flow_versions_trigger_type_created_at_id_idx" to table: "flow_versions"
CREATE INDEX "flow_versions_trigger_type_created_at_id_idx" ON "flow_versions" ("trigger_type", "created_at", "id") WHERE (deleted_at IS NULL);
-- Create index "flow_versions_status_created_at_id_idx" to table: "flow_versions"
CREATE INDEX "flow_versions_status_created_at_id_idx" ON "flow_versions" ("status", "created_at", "id") WHERE (deleted_at IS NULL);
-- Create index "flow_versions_flow_id_created_at_id_idx" to table: "flow_versions"
CREATE INDEX "flow_versions_flow_id_created_at_id_idx" ON "flow_versions" ("flow_id", "created_at", "id") WHERE (deleted_at IS NULL);
-- Create "flow_runs" table
CREATE TABLE "flow_runs" (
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
  "input" jsonb NULL,
  "started_by" text NULL,
  "trigger_key" text NULL,
  "record_id" text NULL,
  "one_per_record" boolean NOT NULL,
  "status" text NOT NULL,
  "node" text NULL,
  "paused_at" timestamptz NULL,
  "flow_id" uuid NOT NULL,
  "flow_version_id" uuid NOT NULL,
  PRIMARY KEY ("id"),
  CONSTRAINT "flow_runs_flow_id_fkey" FOREIGN KEY ("flow_id") REFERENCES "flows" ("id") ON UPDATE NO ACTION ON DELETE NO ACTION,
  CONSTRAINT "flow_runs_flow_version_id_fkey" FOREIGN KEY ("flow_version_id") REFERENCES "flow_versions" ("id") ON UPDATE NO ACTION ON DELETE NO ACTION
);
-- Create index "flow_runs_trigger_key_key" to table: "flow_runs"
CREATE UNIQUE INDEX "flow_runs_trigger_key_key" ON "flow_runs" ("trigger_key") WHERE (deleted_at IS NULL);
-- Create index "flow_runs_one_live_key" to table: "flow_runs"
CREATE UNIQUE INDEX "flow_runs_one_live_key" ON "flow_runs" ("flow_id", "record_id") WHERE ((deleted_at IS NULL) AND one_per_record AND (status = ANY (ARRAY['running'::text, 'paused'::text, 'incident'::text, 'compensating'::text])));
-- Create index "flow_runs_created_at_id_idx" to table: "flow_runs"
CREATE INDEX "flow_runs_created_at_id_idx" ON "flow_runs" ("created_at", "id") WHERE (deleted_at IS NULL);
-- Create index "flow_runs_updated_at_id_idx" to table: "flow_runs"
CREATE INDEX "flow_runs_updated_at_id_idx" ON "flow_runs" ("updated_at", "id") WHERE (deleted_at IS NULL);
-- Create index "flow_runs_record_id_created_at_id_idx" to table: "flow_runs"
CREATE INDEX "flow_runs_record_id_created_at_id_idx" ON "flow_runs" ("record_id", "created_at", "id") WHERE (deleted_at IS NULL);
-- Create index "flow_runs_status_created_at_id_idx" to table: "flow_runs"
CREATE INDEX "flow_runs_status_created_at_id_idx" ON "flow_runs" ("status", "created_at", "id") WHERE (deleted_at IS NULL);
-- Create index "flow_runs_flow_id_created_at_id_idx" to table: "flow_runs"
CREATE INDEX "flow_runs_flow_id_created_at_id_idx" ON "flow_runs" ("flow_id", "created_at", "id") WHERE (deleted_at IS NULL);
-- Create index "flow_runs_flow_version_id_created_at_id_idx" to table: "flow_runs"
CREATE INDEX "flow_runs_flow_version_id_created_at_id_idx" ON "flow_runs" ("flow_version_id", "created_at", "id") WHERE (deleted_at IS NULL);
-- Create "flow_steps" table
CREATE TABLE "flow_steps" (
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
  "node" text NOT NULL,
  "try" bigint NOT NULL,
  "status" text NOT NULL,
  "outcome" jsonb NULL,
  "if_match" text NULL,
  "flow_run_id" uuid NOT NULL,
  PRIMARY KEY ("id"),
  CONSTRAINT "flow_steps_flow_run_id_fkey" FOREIGN KEY ("flow_run_id") REFERENCES "flow_runs" ("id") ON UPDATE NO ACTION ON DELETE NO ACTION
);
-- Create index "flow_steps_flow_run_id_node_try_key" to table: "flow_steps"
CREATE UNIQUE INDEX "flow_steps_flow_run_id_node_try_key" ON "flow_steps" ("flow_run_id", "node", "try") WHERE (deleted_at IS NULL);
-- Create index "flow_steps_created_at_id_idx" to table: "flow_steps"
CREATE INDEX "flow_steps_created_at_id_idx" ON "flow_steps" ("created_at", "id") WHERE (deleted_at IS NULL);
-- Create index "flow_steps_updated_at_id_idx" to table: "flow_steps"
CREATE INDEX "flow_steps_updated_at_id_idx" ON "flow_steps" ("updated_at", "id") WHERE (deleted_at IS NULL);
-- Create index "flow_steps_status_created_at_id_idx" to table: "flow_steps"
CREATE INDEX "flow_steps_status_created_at_id_idx" ON "flow_steps" ("status", "created_at", "id") WHERE (deleted_at IS NULL);
-- Create index "flow_steps_flow_run_id_created_at_id_idx" to table: "flow_steps"
CREATE INDEX "flow_steps_flow_run_id_created_at_id_idx" ON "flow_steps" ("flow_run_id", "created_at", "id") WHERE (deleted_at IS NULL);
-- Create "flow_waits" table
CREATE TABLE "flow_waits" (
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
  "node" text NOT NULL,
  "try" bigint NOT NULL,
  "resource" text NOT NULL,
  "target_id" text NOT NULL,
  "until" jsonb NOT NULL,
  "deadline" timestamptz NOT NULL,
  "deadline_kind" text NOT NULL,
  "status" text NOT NULL,
  "woken_by" text NULL,
  "flow_run_id" uuid NOT NULL,
  PRIMARY KEY ("id"),
  CONSTRAINT "flow_waits_flow_run_id_fkey" FOREIGN KEY ("flow_run_id") REFERENCES "flow_runs" ("id") ON UPDATE NO ACTION ON DELETE NO ACTION
);
-- Create index "flow_waits_waiting_idx" to table: "flow_waits"
CREATE INDEX "flow_waits_waiting_idx" ON "flow_waits" ("resource", "target_id") WHERE (status = 'waiting'::text);
-- Create index "flow_waits_created_at_id_idx" to table: "flow_waits"
CREATE INDEX "flow_waits_created_at_id_idx" ON "flow_waits" ("created_at", "id") WHERE (deleted_at IS NULL);
-- Create index "flow_waits_updated_at_id_idx" to table: "flow_waits"
CREATE INDEX "flow_waits_updated_at_id_idx" ON "flow_waits" ("updated_at", "id") WHERE (deleted_at IS NULL);
-- Create index "flow_waits_status_created_at_id_idx" to table: "flow_waits"
CREATE INDEX "flow_waits_status_created_at_id_idx" ON "flow_waits" ("status", "created_at", "id") WHERE (deleted_at IS NULL);
-- Create index "flow_waits_flow_run_id_created_at_id_idx" to table: "flow_waits"
CREATE INDEX "flow_waits_flow_run_id_created_at_id_idx" ON "flow_waits" ("flow_run_id", "created_at", "id") WHERE (deleted_at IS NULL);
