-- Modify "client_metadata" table
ALTER TABLE "client_metadata" ADD COLUMN "backchannel_logout_uri" text NULL;
-- Modify "oauth_clients" table
ALTER TABLE "oauth_clients" ADD COLUMN "backchannel_logout_uri" text NULL, ADD COLUMN "backchannel_logout_session_required" boolean NULL;
-- Modify "sessions" table
ALTER TABLE "sessions" ADD COLUMN "clients" text NULL;
-- Modify "token" table
ALTER TABLE "token" ADD COLUMN "sid" text NULL;
