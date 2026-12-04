-- Scans identity.token once to prove the check of the previous file, under SHARE UPDATE EXCLUSIVE, which blocks neither reads nor
-- writes (in a file of its own, so that the strongest lock of the previous file is not still held).
ALTER TABLE identity.token VALIDATE CONSTRAINT token_kind_check;
