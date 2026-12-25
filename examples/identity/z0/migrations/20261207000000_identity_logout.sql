-- Where a logout a client asked for may return to (post_logout_redirect_uris of its metadata document; the registered clients keep theirs in
-- oauth_clients). A constant default: no rewrite, and a document cached before has none until it is fetched again.
ALTER TABLE identity.client_metadata ADD COLUMN post_logout_redirect_uris jsonb NOT NULL DEFAULT '[]';
