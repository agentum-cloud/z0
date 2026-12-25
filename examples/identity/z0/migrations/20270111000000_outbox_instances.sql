-- The registry of the instances that run handlers (docs/outbox.md, "Instances"): one row per process, the handlers it runs and its last
-- heartbeat. "z0 migrate diff" makes the same table. Apply it before the new version starts: the start check refuses a database without it.
CREATE TABLE "z0_outbox_instances" (
  "id" uuid NOT NULL,
  "handlers" text[] NOT NULL,
  "beat_at" timestamptz NOT NULL,
  PRIMARY KEY ("id")
);
