-- The forced enrolment of a second factor: a person the rows of session refuse at the first factor, who has no factor and whom the rows
-- would let in with one, gets no token but a challenge, a row of identity.token of kind enrol (the life and the tries of kind mfa). The check
-- admits the kind, added NOT VALID: no rewrite and no scan here, the next file validates.
ALTER TABLE identity.token DROP CONSTRAINT token_kind_check;
ALTER TABLE identity.token ADD CONSTRAINT token_kind_check CHECK (kind IN ('access', 'refresh', 'code', 'browser', 'mfa', 'enrol')) NOT VALID;
