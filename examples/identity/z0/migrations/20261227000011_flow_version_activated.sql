-- Modify "flow_versions" table
ALTER TABLE "flow_versions" ADD COLUMN "activated_at" timestamptz NULL;
