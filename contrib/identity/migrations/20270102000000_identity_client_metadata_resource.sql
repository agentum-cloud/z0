-- The cache of the client metadata documents is a resource now (ClientMetadata, the table public.client_metadata): the API reads it and a delete
-- evicts one (a soft delete: the row stays as the record of the last accepted redirect addresses, which a returning document is compared with). The
-- table moves out of the schema identity, gets an id (the key of the row, as any resource has) and the columns of a record, and keeps its rows. When the
-- table of the resource exists already (a database made from the DDL of the resources, or "z0 migrate diff" run before this file), its rows come
-- from the old table, which is then dropped. The module writes the cache by SQL: version, created_at and updated_at have no default, so every INSERT
-- gives them.
DO $$
BEGIN
  IF to_regclass('identity.client_metadata') IS NULL THEN
    RETURN;
  ELSIF to_regclass('public.client_metadata') IS NOT NULL THEN
    INSERT INTO public.client_metadata (id, version, created_at, updated_at, url, name, redirect_uris, post_logout_redirect_uris, scopes, fetched_at, expires_at, stale_until, failed_at, requester)
      SELECT gen_random_uuid(), 1, fetched_at, fetched_at, url, name, redirect_uris, post_logout_redirect_uris, scopes, fetched_at, expires_at, stale_until, failed_at, requester
      FROM identity.client_metadata ON CONFLICT DO NOTHING;
    DROP TABLE identity.client_metadata;
    RETURN;
  END IF;
  ALTER TABLE identity.client_metadata SET SCHEMA public;
  ALTER TABLE public.client_metadata
    ADD COLUMN id uuid,
    ADD COLUMN version bigint,
    ADD COLUMN created_at timestamptz,
    ADD COLUMN updated_at timestamptz,
    ADD COLUMN created_by text NULL,
    ADD COLUMN created_kind text NULL,
    ADD COLUMN created_via text NULL,
    ADD COLUMN updated_by text NULL,
    ADD COLUMN deleted_at timestamptz NULL,
    ADD COLUMN deleted_by text NULL;
  UPDATE public.client_metadata SET id = gen_random_uuid(), version = 1, created_at = fetched_at, updated_at = fetched_at;
  ALTER TABLE public.client_metadata
    ALTER COLUMN id SET NOT NULL,
    ALTER COLUMN version SET NOT NULL,
    ALTER COLUMN created_at SET NOT NULL,
    ALTER COLUMN updated_at SET NOT NULL,
    ALTER COLUMN requester DROP DEFAULT,
    ALTER COLUMN post_logout_redirect_uris DROP DEFAULT,
    DROP CONSTRAINT client_metadata_pkey,
    ADD PRIMARY KEY (id);
  -- one live row for an address: an evicted row is the record of the last document, and the module brings it back as the one row of the address
  CREATE UNIQUE INDEX client_metadata_url_key ON public.client_metadata (url) WHERE (deleted_at IS NULL);
  -- the indexes and the check the resource declares: the live rows by the end of their use and by requester (a check of the length of url is MaxLen's, in Go)
  DROP INDEX public.client_metadata_stale;
  DROP INDEX public.client_metadata_requester;
  ALTER TABLE public.client_metadata DROP CONSTRAINT client_metadata_url_check;
  CREATE INDEX client_metadata_stale_until_idx ON public.client_metadata (stale_until) WHERE (deleted_at IS NULL);
  CREATE INDEX client_metadata_requester_idx ON public.client_metadata (requester) WHERE (deleted_at IS NULL);
  CREATE INDEX client_metadata_created_at_id_idx ON public.client_metadata (created_at, id) WHERE (deleted_at IS NULL);
  CREATE INDEX client_metadata_updated_at_id_idx ON public.client_metadata (updated_at, id) WHERE (deleted_at IS NULL);
END $$;
