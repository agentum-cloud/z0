-- What an authorization request remembers for the OpenID parameters: prompt_none (prompt=none: no page is ever shown for it), reconsent
-- (prompt=consent: the consent page is shown although a grant covers the request), not_before (prompt=login, prompt=select_account and
-- max_age: a browser session whose login is older than this instant is not used for the request; the database clock, like every auth_time),
-- max_age (the seconds themselves, judged again at the moment the code is issued: a login that ages past it while the user reads the consent
-- page is not used) and hint_sub (the subject of a valid id_token_hint: the request goes on only for that user). Rows of requests made before keep the defaults.
ALTER TABLE identity.auth_request ADD COLUMN prompt_none boolean NOT NULL DEFAULT false, ADD COLUMN reconsent boolean NOT NULL DEFAULT false,
  ADD COLUMN not_before timestamptz, ADD COLUMN max_age bigint, ADD COLUMN hint_sub text;
