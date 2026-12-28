-- Modify "approval_requests" table
ALTER TABLE "approval_requests" ADD CONSTRAINT "approval_requests_secrets_sealed" CHECK (("secrets" COLLATE "C") ~ '^A[Q-Za-f][A-Za-z0-9+/]{2}([A-Za-z0-9+/]{4}){8,}([A-Za-z0-9+/]{4}|[A-Za-z0-9+/]{3}=|[A-Za-z0-9+/]{2}==)$'::text);
-- Modify "mails" table
ALTER TABLE "mails" ADD CONSTRAINT "mails_code_sealed" CHECK (("code" COLLATE "C") ~ '^A[Q-Za-f][A-Za-z0-9+/]{2}([A-Za-z0-9+/]{4}){8,}([A-Za-z0-9+/]{4}|[A-Za-z0-9+/]{3}=|[A-Za-z0-9+/]{2}==)$'::text);
-- Modify "mfa" table
ALTER TABLE "mfa" ADD CONSTRAINT "mfa_secret_sealed" CHECK (("secret" COLLATE "C") ~ '^A[Q-Za-f][A-Za-z0-9+/]{2}([A-Za-z0-9+/]{4}){8,}([A-Za-z0-9+/]{4}|[A-Za-z0-9+/]{3}=|[A-Za-z0-9+/]{2}==)$'::text);
-- Modify "signing_keys" table
ALTER TABLE "signing_keys" ADD CONSTRAINT "signing_keys_private_enc_sealed" CHECK (("private_enc" COLLATE "C") ~ '^A[Q-Za-f][A-Za-z0-9+/]{2}([A-Za-z0-9+/]{4}){8,}([A-Za-z0-9+/]{4}|[A-Za-z0-9+/]{3}=|[A-Za-z0-9+/]{2}==)$'::text);
