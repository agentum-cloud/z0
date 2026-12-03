-- Scans the table once to prove that the rows already there satisfy the check added NOT VALID by the previous file. It takes only SHARE
-- UPDATE EXCLUSIVE, which blocks neither reads nor writes of the table (in a file of its own, so that the strongest lock of the previous
-- file is not still held).
ALTER TABLE identity.token VALIDATE CONSTRAINT token_kind_check;
