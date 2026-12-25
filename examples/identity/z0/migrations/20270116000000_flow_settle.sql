-- Modify "flow_runs" table
ALTER TABLE "flow_runs" ADD COLUMN "settled" jsonb NULL;
-- Modify "flow_steps" table
ALTER TABLE "flow_steps" ADD COLUMN "sends" bigint NULL, ADD COLUMN "sent_at" timestamptz NULL, ADD COLUMN "last_sent_at" timestamptz NULL, ADD COLUMN "settled_by" text NULL, ADD COLUMN "settled_kind" text NULL, ADD COLUMN "settled_via" text NULL, ADD COLUMN "settled_at" timestamptz NULL;
-- Modify "flows" table
ALTER TABLE "flows" ADD COLUMN "schedule_started_at" timestamptz NULL;
