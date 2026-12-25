-- One active and one next key for each algorithm, checked when the transaction commits. A rotate through the API makes the next key active
-- and the active key retired in one transaction (two writes, the first of them the next key's): the unique index of
-- 20261203000004 refused the first write while the old key was still active. The constraint is an exclusion on the same two columns, the
-- same rows, DEFERRABLE INITIALLY DEFERRED (an index cannot be deferred); a second writer is refused at the commit with 23P01, which the
-- module and z0 read as they read 23505. It is a constraint z0 does not declare, as the index was an index z0 did not declare.
DROP INDEX signing_keys_one_live;
ALTER TABLE signing_keys ADD CONSTRAINT signing_keys_one_live EXCLUDE USING btree (alg WITH =, status WITH =)
  WHERE (status IN ('active', 'next') AND deleted_at IS NULL) DEFERRABLE INITIALLY DEFERRED;
