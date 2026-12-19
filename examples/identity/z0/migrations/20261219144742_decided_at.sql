-- Modify "flow_steps" table
ALTER TABLE "flow_steps" ADD COLUMN "decided_at" timestamptz NOT NULL;
-- Modify "flow_waits" table
ALTER TABLE "flow_waits" ADD COLUMN "decided_at" timestamptz NOT NULL;
