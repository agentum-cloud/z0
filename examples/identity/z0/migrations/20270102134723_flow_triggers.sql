-- Create "z0_flow_triggers" table
CREATE TABLE "z0_flow_triggers" (
  "trigger_key" text NOT NULL,
  "result" text NOT NULL,
  "decided_at" timestamptz NULL,
  "version_id" uuid NULL,
  "record_id" uuid NULL,
  "run_id" uuid NULL,
  PRIMARY KEY ("trigger_key"),
  CONSTRAINT "z0_flow_triggers_result_check" CHECK (result = ANY (ARRAY['started'::text, 'live_run'::text, 'unread'::text, 'not_matched'::text]))
);
-- Create index "z0_flow_triggers_record_idx" to table: "z0_flow_triggers"
CREATE INDEX "z0_flow_triggers_record_idx" ON "z0_flow_triggers" ("record_id", "decided_at") WHERE (record_id IS NOT NULL);
