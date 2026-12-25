-- The unique index of a person and a client is replaced by the one of the person, the client and the resource (the file before): it
-- would refuse a second resource.
DROP INDEX IF EXISTS public.oauth_grants_one_live;
