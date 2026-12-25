-- The token row says who it is for. Additive: every row that exists came from a person's login, so the constant default keeps it right
-- (a metadata-only change, no rewrite of the table). This file runs in one transaction and is quick: it holds the table's strongest lock
-- only for a few catalogue changes and scans nothing. The next two files finish the work without blocking reads.
ALTER TABLE identity.token ADD COLUMN principal_kind text NOT NULL DEFAULT 'person';
-- via is the id of the app or agent behind the token, client_id the OAuth client it was issued to, grant_id the grant it belongs to.
-- Nothing writes them yet: a login leaves them NULL.
ALTER TABLE identity.token ADD COLUMN via text;
ALTER TABLE identity.token ADD COLUMN client_id text;
ALTER TABLE identity.token ADD COLUMN grant_id uuid;

-- Two more kinds of row, an authorization code and a browser session. Nothing issues them yet; the check admits them so that the later
-- releases that do need no second rewrite. NOT VALID: the check applies to new rows at once and no row is scanned here.
ALTER TABLE identity.token DROP CONSTRAINT token_kind_check;
ALTER TABLE identity.token ADD CONSTRAINT token_kind_check CHECK (kind IN ('access', 'refresh', 'code', 'browser')) NOT VALID;
