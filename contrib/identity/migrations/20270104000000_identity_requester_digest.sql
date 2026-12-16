-- The requester of a cached client metadata document is a Digest the module sets (the hex SHA-256 of the key of the address that caused the
-- fetch, which is all the column ever held): a Digest is Optional, so the column allows NULL as the declaration of ClientMetadata says. Nothing to
-- do where the table is not there (no provider): the file that makes it comes with the provider, and this one is applied after it.
DO $$
BEGIN
  IF to_regclass('public.client_metadata') IS NOT NULL THEN
    ALTER TABLE public.client_metadata ALTER COLUMN requester DROP NOT NULL;
  END IF;
END $$;
