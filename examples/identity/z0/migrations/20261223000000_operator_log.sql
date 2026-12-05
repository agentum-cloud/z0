-- Create "z0_operator_log" table: the audit of `policy force-activate`, which the decision tables of the seed bring
CREATE TABLE "z0_operator_log" (
  "id" uuid NOT NULL,
  "at" timestamptz NOT NULL,
  "actor" text NOT NULL,
  "kind" text NOT NULL,
  "action" text NOT NULL,
  "key" text NOT NULL,
  "old_digest" text NULL,
  "new_digest" text NULL,
  "reason" text NOT NULL,
  "request_id" text NULL,
  PRIMARY KEY ("id")
);
-- Create index "z0_operator_log_at_idx" to table: "z0_operator_log"
CREATE INDEX "z0_operator_log_at_idx" ON "z0_operator_log" ("at", "id");
