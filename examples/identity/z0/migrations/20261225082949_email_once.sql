-- The two are one transaction, so no moment has two users of one address: the example holds few users, and the index is made in no time.
-- Drop index "users_email_created_at_id_idx" from table: "users"
DROP INDEX "users_email_created_at_id_idx";
-- Modify "users" table
ALTER TABLE "users" DROP COLUMN "email_key";
-- Create index "users_email_key" to table: "users"
CREATE UNIQUE INDEX "users_email_key" ON "users" ("email") WHERE (deleted_at IS NULL);
