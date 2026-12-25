-- The cache of the client metadata documents (a client whose client_id is an https address): what the provider read from the document, kept for
-- the time its cache headers allow within the settings' bounds. expires_at ends the use without a fetch; stale_until ends the use at all (a
-- document that cannot be fetched again is used until then). A row past stale_until is no longer served; it stays as the record of the
-- last accepted redirect addresses while a grant or a live token of the client stands, and the prune deletes it after. requester is the key of the
-- address (an IPv4 address, an IPv6 /64) whose request first caused the fetch: the limit on the rows one address may have in the cache. failed_at is
-- when the last fetch failed for a reason of the server of the document (null when it succeeded): no new fetch for min_ttl, and no use of the reserved slots.
CREATE TABLE identity.client_metadata (
  url text PRIMARY KEY CHECK (length(url) <= 255),
  name text NOT NULL,
  redirect_uris jsonb NOT NULL,
  scopes text NOT NULL,
  fetched_at timestamptz NOT NULL,
  expires_at timestamptz NOT NULL,
  stale_until timestamptz NOT NULL,
  requester text NOT NULL DEFAULT '',
  failed_at timestamptz);
CREATE INDEX client_metadata_stale ON identity.client_metadata (stale_until);
CREATE INDEX client_metadata_requester ON identity.client_metadata (requester);

-- Who registered a client that made itself (POST /register): the key of the address (an IPv4 address, an IPv6 /64), for the limit on the clients one address may
-- have. A row whose client is gone or deleted counts for nothing and is removed by the prune.
CREATE TABLE identity.registration (
  client_id text PRIMARY KEY,
  requester text NOT NULL);
CREATE INDEX registration_requester ON identity.registration (requester);
