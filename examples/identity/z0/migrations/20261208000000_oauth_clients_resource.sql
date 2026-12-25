-- Add the member resource of the client: the resource server it is (RFC 7662), of one live client at a time
ALTER TABLE "oauth_clients" ADD COLUMN "resource" text NULL;
CREATE UNIQUE INDEX "oauth_clients_resource_key" ON "oauth_clients" ("resource") WHERE (deleted_at IS NULL);
