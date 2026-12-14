-- Modify "flows" table
ALTER TABLE "flows" ADD COLUMN "scanned_until" timestamptz NULL, ADD COLUMN "scan_reach" timestamptz NULL;
