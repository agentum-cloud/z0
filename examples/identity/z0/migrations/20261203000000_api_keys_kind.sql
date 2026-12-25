-- Modify "api_keys" table
ALTER TABLE "api_keys" ADD COLUMN "kind" text NULL;
-- The kind of a key made before is the one its digest row holds (NULL there too: made before the kind existed).
UPDATE "api_keys" k SET "kind" = d.kind FROM identity.key_digest d WHERE d.key_id = k.id;
