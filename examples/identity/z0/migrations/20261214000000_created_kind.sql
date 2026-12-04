-- Modify "api_keys" table
ALTER TABLE "api_keys" ADD COLUMN "created_kind" text NULL, ADD COLUMN "created_via" text NULL;
-- Modify "notes" table
ALTER TABLE "notes" ADD COLUMN "created_kind" text NULL, ADD COLUMN "created_via" text NULL;
-- Modify "oauth_clients" table
ALTER TABLE "oauth_clients" ADD COLUMN "created_kind" text NULL, ADD COLUMN "created_via" text NULL;
-- Modify "oauth_grants" table
ALTER TABLE "oauth_grants" ADD COLUMN "created_kind" text NULL, ADD COLUMN "created_via" text NULL;
-- Modify "signing_keys" table
ALTER TABLE "signing_keys" ADD COLUMN "created_kind" text NULL, ADD COLUMN "created_via" text NULL;
-- Modify "users" table
ALTER TABLE "users" ADD COLUMN "created_kind" text NULL, ADD COLUMN "created_via" text NULL;
