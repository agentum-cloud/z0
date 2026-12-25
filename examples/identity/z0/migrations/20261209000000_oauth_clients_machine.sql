-- Add the members of a machine client (client_credentials): the user it acts as, and the secret a rotation replaced
ALTER TABLE "oauth_clients" ADD COLUMN "secret_previous" text NULL, ADD COLUMN "secret_previous_until" timestamptz NULL, ADD COLUMN "actor" text NULL;
