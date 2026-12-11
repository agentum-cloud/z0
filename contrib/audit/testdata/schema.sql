-- what "z0 ddl" prints for the test app (Note, Order, Line and Audit), core's tables as the settings module's fixture has them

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

CREATE TABLE "z0_idempotency" (
  "actor" text NOT NULL,
  "key" text NOT NULL,
  "fingerprint" bytea NOT NULL,
  "value" bytea NOT NULL,
  "created_at" timestamptz NOT NULL,
  PRIMARY KEY ("actor", "key")
);

CREATE INDEX "z0_idempotency_created_at_idx" ON "z0_idempotency" ("created_at");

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
  "kind" text NULL,
  "via" text NULL,
  PRIMARY KEY ("id", "handler")
);

CREATE INDEX "z0_outbox_due_idx" ON "z0_outbox" ("handler", "due_at", "id") WHERE (status = ANY (ARRAY['pending'::text, 'claimed'::text]));

CREATE TABLE "z0_owner" (
  "id" uuid NOT NULL,
  "owners" text NOT NULL,
  "owners_key" text NOT NULL,
  "at" timestamptz NOT NULL,
  "request_id" text NULL,
  PRIMARY KEY ("id")
);

CREATE UNIQUE INDEX "z0_owner_owners_key" ON "z0_owner" ("owners_key");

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
  "scanned_until" timestamptz NULL,
  PRIMARY KEY ("id")
);

CREATE UNIQUE INDEX "flows_name_key" ON "flows" ("name") WHERE (deleted_at IS NULL);

CREATE INDEX "flows_created_at_id_idx" ON "flows" ("created_at", "id") WHERE (deleted_at IS NULL);

CREATE INDEX "flows_updated_at_id_idx" ON "flows" ("updated_at", "id") WHERE (deleted_at IS NULL);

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
  "activated_at" timestamptz NULL,
  "flow_id" uuid NOT NULL,
  PRIMARY KEY ("id"),
  CONSTRAINT "flow_versions_flow_id_fkey" FOREIGN KEY ("flow_id") REFERENCES "flows" ("id") ON UPDATE NO ACTION ON DELETE NO ACTION
);

CREATE INDEX "flow_versions_created_at_id_idx" ON "flow_versions" ("created_at", "id") WHERE (deleted_at IS NULL);

CREATE INDEX "flow_versions_updated_at_id_idx" ON "flow_versions" ("updated_at", "id") WHERE (deleted_at IS NULL);

CREATE INDEX "flow_versions_trigger_type_created_at_id_idx" ON "flow_versions" ("trigger_type", "created_at", "id") WHERE (deleted_at IS NULL);

CREATE INDEX "flow_versions_status_created_at_id_idx" ON "flow_versions" ("status", "created_at", "id") WHERE (deleted_at IS NULL);

CREATE INDEX "flow_versions_flow_id_created_at_id_idx" ON "flow_versions" ("flow_id", "created_at", "id") WHERE (deleted_at IS NULL);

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
  "started_via" jsonb NULL,
  "trigger_key" text NULL,
  "record_id" text NULL,
  "one_per_record" boolean NOT NULL,
  "status" text NOT NULL,
  "node" text NULL,
  "why" text NULL,
  "try" bigint NOT NULL,
  "paused_at" timestamptz NULL,
  "planned" boolean NOT NULL,
  "plan" jsonb NULL,
  "undoing" boolean NOT NULL,
  "due_at" timestamptz NULL,
  "flow_id" uuid NULL,
  "flow_version_id" uuid NULL,
  PRIMARY KEY ("id"),
  CONSTRAINT "flow_runs_flow_id_fkey" FOREIGN KEY ("flow_id") REFERENCES "flows" ("id") ON UPDATE NO ACTION ON DELETE NO ACTION,
  CONSTRAINT "flow_runs_flow_version_id_fkey" FOREIGN KEY ("flow_version_id") REFERENCES "flow_versions" ("id") ON UPDATE NO ACTION ON DELETE NO ACTION
);

CREATE UNIQUE INDEX "flow_runs_trigger_key_key" ON "flow_runs" ("trigger_key") WHERE (deleted_at IS NULL);

CREATE UNIQUE INDEX "flow_runs_one_live_key" ON "flow_runs" ("flow_id", "record_id") WHERE ((deleted_at IS NULL) AND one_per_record AND (status = ANY (ARRAY['running'::text, 'paused'::text, 'incident'::text, 'compensating'::text])));

CREATE INDEX "flow_runs_created_at_id_idx" ON "flow_runs" ("created_at", "id") WHERE (deleted_at IS NULL);

CREATE INDEX "flow_runs_updated_at_id_idx" ON "flow_runs" ("updated_at", "id") WHERE (deleted_at IS NULL);

CREATE INDEX "flow_runs_record_id_created_at_id_idx" ON "flow_runs" ("record_id", "created_at", "id") WHERE (deleted_at IS NULL);

CREATE INDEX "flow_runs_status_created_at_id_idx" ON "flow_runs" ("status", "created_at", "id") WHERE (deleted_at IS NULL);

CREATE INDEX "flow_runs_due_at_created_at_id_idx" ON "flow_runs" ("due_at", "created_at", "id") WHERE (deleted_at IS NULL);

CREATE INDEX "flow_runs_flow_id_created_at_id_idx" ON "flow_runs" ("flow_id", "created_at", "id") WHERE (deleted_at IS NULL);

CREATE INDEX "flow_runs_flow_version_id_created_at_id_idx" ON "flow_runs" ("flow_version_id", "created_at", "id") WHERE (deleted_at IS NULL);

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

CREATE UNIQUE INDEX "flow_steps_flow_run_id_node_try_key" ON "flow_steps" ("flow_run_id", "node", "try") WHERE (deleted_at IS NULL);

CREATE INDEX "flow_steps_created_at_id_idx" ON "flow_steps" ("created_at", "id") WHERE (deleted_at IS NULL);

CREATE INDEX "flow_steps_updated_at_id_idx" ON "flow_steps" ("updated_at", "id") WHERE (deleted_at IS NULL);

CREATE INDEX "flow_steps_status_created_at_id_idx" ON "flow_steps" ("status", "created_at", "id") WHERE (deleted_at IS NULL);

CREATE INDEX "flow_steps_flow_run_id_created_at_id_idx" ON "flow_steps" ("flow_run_id", "created_at", "id") WHERE (deleted_at IS NULL);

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
  "ended_code" text NULL,
  "flow_run_id" uuid NOT NULL,
  PRIMARY KEY ("id"),
  CONSTRAINT "flow_waits_flow_run_id_fkey" FOREIGN KEY ("flow_run_id") REFERENCES "flow_runs" ("id") ON UPDATE NO ACTION ON DELETE NO ACTION
);

CREATE INDEX "flow_waits_waiting_idx" ON "flow_waits" ("resource", "target_id") WHERE (status = 'waiting'::text);

CREATE INDEX "flow_waits_created_at_id_idx" ON "flow_waits" ("created_at", "id") WHERE (deleted_at IS NULL);

CREATE INDEX "flow_waits_updated_at_id_idx" ON "flow_waits" ("updated_at", "id") WHERE (deleted_at IS NULL);

CREATE INDEX "flow_waits_target_id_created_at_id_idx" ON "flow_waits" ("target_id", "created_at", "id") WHERE (deleted_at IS NULL);

CREATE INDEX "flow_waits_status_created_at_id_idx" ON "flow_waits" ("status", "created_at", "id") WHERE (deleted_at IS NULL);

CREATE INDEX "flow_waits_flow_run_id_created_at_id_idx" ON "flow_waits" ("flow_run_id", "created_at", "id") WHERE (deleted_at IS NULL);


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
  "title" text NOT NULL,
  "body" text NULL,
  "memo" text NULL,
  "pin" text NULL,
  "status" text NOT NULL,
  PRIMARY KEY ("id")
);

CREATE INDEX "notes_created_at_id_idx" ON "notes" ("created_at", "id") WHERE (deleted_at IS NULL);

CREATE INDEX "notes_updated_at_id_idx" ON "notes" ("updated_at", "id") WHERE (deleted_at IS NULL);

CREATE TABLE "orders" (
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
  "title" text NOT NULL,
  PRIMARY KEY ("id")
);

CREATE INDEX "orders_created_at_id_idx" ON "orders" ("created_at", "id") WHERE (deleted_at IS NULL);

CREATE INDEX "orders_updated_at_id_idx" ON "orders" ("updated_at", "id") WHERE (deleted_at IS NULL);

CREATE TABLE "lines" (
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
  "title" text NOT NULL,
  "order_id" uuid NOT NULL,
  PRIMARY KEY ("id"),
  CONSTRAINT "lines_order_id_fkey" FOREIGN KEY ("order_id") REFERENCES "orders" ("id") ON UPDATE NO ACTION ON DELETE NO ACTION
);

CREATE INDEX "lines_created_at_id_idx" ON "lines" ("created_at", "id") WHERE (deleted_at IS NULL);

CREATE INDEX "lines_updated_at_id_idx" ON "lines" ("updated_at", "id") WHERE (deleted_at IS NULL);

CREATE TABLE "audits" (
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
  "resource" text NOT NULL,
  "record_id" text NOT NULL,
  "op" text NOT NULL,
  "action" text NULL,
  "handler" text NULL,
  "request_id" text NULL,
  "changes" jsonb NOT NULL,
  PRIMARY KEY ("id")
);

CREATE INDEX "audits_created_at_id_idx" ON "audits" ("created_at", "id") WHERE (deleted_at IS NULL);

CREATE INDEX "audits_updated_at_id_idx" ON "audits" ("updated_at", "id") WHERE (deleted_at IS NULL);

CREATE INDEX "audits_resource_created_at_id_idx" ON "audits" ("resource", "created_at", "id") WHERE (deleted_at IS NULL);

CREATE INDEX "audits_record_id_created_at_id_idx" ON "audits" ("record_id", "created_at", "id") WHERE (deleted_at IS NULL);

CREATE INDEX "audits_op_created_at_id_idx" ON "audits" ("op", "created_at", "id") WHERE (deleted_at IS NULL);

CREATE INDEX "audits_action_created_at_id_idx" ON "audits" ("action", "created_at", "id") WHERE (deleted_at IS NULL);

CREATE INDEX "audits_handler_created_at_id_idx" ON "audits" ("handler", "created_at", "id") WHERE (deleted_at IS NULL);

CREATE INDEX "audits_request_id_created_at_id_idx" ON "audits" ("request_id", "created_at", "id") WHERE (deleted_at IS NULL);

CREATE INDEX "lines_order_id_created_at_id_idx" ON "lines" ("order_id", "created_at", "id") WHERE (deleted_at IS NULL);

CREATE INDEX "notes_title_created_at_id_idx" ON "notes" ("title", "created_at", "id") WHERE (deleted_at IS NULL);
