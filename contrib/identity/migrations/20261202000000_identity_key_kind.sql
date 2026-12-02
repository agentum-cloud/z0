-- The kind of a key: agent or service, set by the person who minted it. NULL is a key minted before the kind existed: z0 reads it as
-- unknown (never a person), and it stays so until the key is minted again.
ALTER TABLE identity.key_digest ADD COLUMN kind text CHECK (kind IN ('agent', 'service'));
