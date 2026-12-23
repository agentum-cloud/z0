-- Rename the columns of "mails" table
ALTER TABLE "mails" RENAME COLUMN "ref" TO "record_id";
ALTER TABLE "mails" RENAME COLUMN "state" TO "status";
ALTER INDEX "mails_state_created_at_id_idx" RENAME TO "mails_status_created_at_id_idx";
