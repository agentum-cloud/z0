-- A grant is for one resource: one live grant for a person, a client and a resource (the next two files). A live grant of two or more
-- resources has lost the link between the scopes and the resource each was consented for, so it is revoked, with every token hung on it
-- (the trigger identity.grant_ended), and the person consents again. A grant of one resource stays. Apply it once no instance of the old
-- release runs; it may run again.
UPDATE public.oauth_grants SET revoked_at = now(), version = version + 1, updated_at = now()
  WHERE revoked_at IS NULL AND deleted_at IS NULL AND array_length(regexp_split_to_array(btrim(audience), '\s+'), 1) > 1;
