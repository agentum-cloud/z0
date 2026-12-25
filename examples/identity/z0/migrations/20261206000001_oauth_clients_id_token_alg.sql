-- Add the member id_token_alg of the client: the algorithm of the ID tokens issued to it (empty: RS256)
ALTER TABLE "oauth_clients" ADD COLUMN "id_token_alg" text NULL;
