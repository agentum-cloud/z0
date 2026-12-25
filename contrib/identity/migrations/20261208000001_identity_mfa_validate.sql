-- Scans identity.token once to prove the check of the previous file, under SHARE UPDATE EXCLUSIVE, which blocks neither reads nor
-- writes (in a file of its own, so that the strongest lock of the previous file is not still held).
ALTER TABLE identity.token VALIDATE CONSTRAINT token_kind_check;
-- Before the second factor a code of a mail was recorded as amr otp, which a rule reads as a second factor: such a login is a mail's,
-- email. Row locks only, on the rows of those logins.
UPDATE identity.token SET amr = '{email}' WHERE amr = '{otp}';
