-- Stored resources in the form requests now have: the scheme and the authority of a URI in lower case (RFC 3986 6.2.2.1), the rest as
-- written, ASCII letters only (as normalResource does). Without it a row stored with an upper-case host matches nothing. It changes data
-- only, changes only what differs and may run again (after the last instance of the old release stopped). Two live clients whose
-- resources differ in this case only stop it at oauth_clients_resource_key: keep one and run it again.
CREATE FUNCTION pg_temp.normal_resources(list text[]) RETURNS text[] LANGUAGE sql IMMUTABLE AS $$
  SELECT ARRAY(
    SELECT coalesce(translate(h, 'ABCDEFGHIJKLMNOPQRSTUVWXYZ', 'abcdefghijklmnopqrstuvwxyz') || substr(r, length(h) + 1), r)
    FROM unnest(list) WITH ORDINALITY AS u(r, n), LATERAL (SELECT substring(r from '^[^:]*://[^/?#]*') AS h) AS x
    ORDER BY n)
$$;

UPDATE identity.token SET audience = pg_temp.normal_resources(audience)
  WHERE revoked_at IS NULL AND expires_at > now() AND audience <> pg_temp.normal_resources(audience);

-- The provider's tables: nothing to do where they were never made.
DO $do$
BEGIN
  IF to_regclass('identity.auth_request') IS NOT NULL THEN
    UPDATE identity.auth_request SET audience = pg_temp.normal_resources(audience)
      WHERE consumed_at IS NULL AND expires_at > now() AND audience <> pg_temp.normal_resources(audience);
  END IF;
  IF to_regclass('public.oauth_grants') IS NOT NULL THEN
    UPDATE public.oauth_grants SET audience = array_to_string(pg_temp.normal_resources(string_to_array(audience, ' ')), ' '),
        version = version + 1, updated_at = now()
      WHERE revoked_at IS NULL AND deleted_at IS NULL AND audience <> array_to_string(pg_temp.normal_resources(string_to_array(audience, ' ')), ' ');
  END IF;
  IF EXISTS (SELECT FROM information_schema.columns WHERE table_schema = 'public' AND table_name = 'oauth_clients' AND column_name = 'resource') THEN
    UPDATE public.oauth_clients SET resource = (pg_temp.normal_resources(ARRAY[resource]))[1], version = version + 1, updated_at = now()
      WHERE deleted_at IS NULL AND resource <> (pg_temp.normal_resources(ARRAY[resource]))[1];
  END IF;
END $do$;

DROP FUNCTION pg_temp.normal_resources(text[]);
