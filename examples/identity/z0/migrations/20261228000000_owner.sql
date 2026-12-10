-- Create "z0_owner" table
CREATE TABLE "z0_owner" (
  "id" uuid NOT NULL,
  "owners" text NOT NULL,
  "owners_key" text NOT NULL,
  "at" timestamptz NOT NULL,
  "request_id" text NULL,
  PRIMARY KEY ("id")
);
-- Create index "z0_owner_owners_key" to table: "z0_owner"
CREATE UNIQUE INDEX "z0_owner_owners_key" ON "z0_owner" ("owners_key");
-- Drop "z0_operator_log" table
DROP TABLE "z0_operator_log";
