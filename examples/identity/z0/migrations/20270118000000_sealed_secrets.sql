-- Modify "approval_requests" table
ALTER TABLE "approval_requests" ALTER COLUMN "secrets" TYPE text;
-- Modify "client_metadata" table
ALTER TABLE "client_metadata" ALTER COLUMN "requester" DROP NOT NULL;
