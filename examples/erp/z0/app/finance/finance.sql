-- The finance module's one SQL file (z0.Plugin.SQL, finance.Plugin): the rules of the books that every writer obeys, a Hook, a flow and a raw
-- write too. Each rule raises its own SQLSTATE of the class Z0, which z0 answers 422 database_refused with the message.
--
-- Z0F01: the number of an invoice (at issue) and of a credit note (at create), one counter row of number_series for each series and fiscal
-- year, updated in the transaction of the write: a write that rolls back gives its number back, so the numbers have no gap. The counter row
-- is a resource of the app, so the update bumps its version, as a write of z0 does.
CREATE OR REPLACE FUNCTION finance_next_number(series text, day date) RETURNS text LANGUAGE plpgsql AS $$
DECLARE
  y int := extract(year FROM day)::int;
  n bigint;
BEGIN
  UPDATE number_series SET next = next + 1, version = version + 1, updated_at = now()
   WHERE code = series AND fiscal_year = y AND deleted_at IS NULL
  RETURNING next - 1 INTO n;
  IF n IS NULL THEN
    RAISE EXCEPTION 'no number series is open for the year' USING ERRCODE = 'Z0F01';
  END IF;
  RETURN series || '-' || y || '-' || lpad(n::text, 6, '0');
END $$;
CREATE OR REPLACE FUNCTION finance_number_invoice() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  NEW.number := finance_next_number('INV', NEW.issued_on);
  RETURN NEW;
END $$;
CREATE OR REPLACE FUNCTION finance_number_credit_note() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  NEW.number := finance_next_number('CRN', NEW.issued_on);
  RETURN NEW;
END $$;
CREATE OR REPLACE TRIGGER invoices_number BEFORE UPDATE ON invoices FOR EACH ROW
  WHEN (OLD.status = 'draft' AND NEW.status = 'issued') EXECUTE FUNCTION finance_number_invoice();
CREATE OR REPLACE TRIGGER credit_notes_number BEFORE INSERT ON credit_notes FOR EACH ROW EXECUTE FUNCTION finance_number_credit_note();

-- Z0F02: no journal entry is written, changed or deleted in a fiscal period that is locked, nor moved out of one; no line of such an entry is
-- added, changed or deleted, by a raw write too. A row soft-deleted before the lock is not judged by its old date (a retention purge of it is
-- no change of the books).
-- The read takes the periods of the dates FOR SHARE, whatever their status, and reads the status of the row it locked (a loop, so no filter
-- on the status runs before the lock): a lock written and not yet committed makes the write wait for it and then see it (READ COMMITTED reads
-- the row again once the lock commits). Anomaly ruled out: a write at READ COMMITTED (a raw one) that read the period open, committing after
-- the period's lock did, so the books of a locked period change after the lock (TestPeriodLockWaitsForTheLock). A write that took its share
-- first commits before the lock's UPDATE goes on.
CREATE OR REPLACE FUNCTION finance_period_lock() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
  s text;
BEGIN
  FOR s IN SELECT p.status FROM fiscal_periods p WHERE p.deleted_at IS NULL
             AND ((TG_OP <> 'DELETE' AND NEW.posting_date BETWEEN p.starts_on AND p.ends_on)
                  OR (TG_OP <> 'INSERT' AND OLD.deleted_at IS NULL AND OLD.posting_date BETWEEN p.starts_on AND p.ends_on)) FOR SHARE LOOP
    IF s = 'locked' THEN
      RAISE EXCEPTION 'the period is locked' USING ERRCODE = 'Z0F02';
    END IF;
  END LOOP;
  IF TG_OP = 'DELETE' THEN
    RETURN OLD;
  END IF;
  RETURN NEW;
END $$;
CREATE OR REPLACE TRIGGER journal_entries_period_lock BEFORE INSERT OR UPDATE OR DELETE ON journal_entries FOR EACH ROW EXECUTE FUNCTION finance_period_lock();
CREATE OR REPLACE FUNCTION finance_line_period_lock() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
  s text;
BEGIN
  FOR s IN SELECT p.status FROM journal_entries e JOIN fiscal_periods p ON e.posting_date BETWEEN p.starts_on AND p.ends_on
             WHERE p.deleted_at IS NULL
             AND ((TG_OP <> 'DELETE' AND e.id = NEW.journal_entry_id)
                  OR (TG_OP <> 'INSERT' AND OLD.deleted_at IS NULL AND e.id = OLD.journal_entry_id)) FOR SHARE OF p LOOP
    IF s = 'locked' THEN
      RAISE EXCEPTION 'the period is locked' USING ERRCODE = 'Z0F02';
    END IF;
  END LOOP;
  IF TG_OP = 'DELETE' THEN
    RETURN OLD;
  END IF;
  RETURN NEW;
END $$;
CREATE OR REPLACE TRIGGER journal_lines_period_lock BEFORE INSERT OR UPDATE OR DELETE ON journal_lines FOR EACH ROW EXECUTE FUNCTION finance_line_period_lock();

-- Z0F03: a period whose close started keeps its dates and is never deleted, and a locked one stays locked, so the lock of Z0F02 cannot be
-- moved off the entries it covers. A hard delete is refused too.
CREATE OR REPLACE FUNCTION finance_period_kept() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF TG_OP = 'DELETE' THEN
    IF OLD.status <> 'open' THEN
      RAISE EXCEPTION 'a closing or locked period keeps its dates and its lock' USING ERRCODE = 'Z0F03';
    END IF;
    RETURN OLD;
  END IF;
  IF OLD.status <> 'open' AND (NEW.starts_on IS DISTINCT FROM OLD.starts_on OR NEW.ends_on IS DISTINCT FROM OLD.ends_on
      OR NEW.deleted_at IS DISTINCT FROM OLD.deleted_at OR (OLD.status = 'locked' AND NEW.status <> 'locked')) THEN
    RAISE EXCEPTION 'a closing or locked period keeps its dates and its lock' USING ERRCODE = 'Z0F03';
  END IF;
  RETURN NEW;
END $$;
CREATE OR REPLACE TRIGGER fiscal_periods_kept BEFORE UPDATE OR DELETE ON fiscal_periods FOR EACH ROW EXECUTE FUNCTION finance_period_kept();

-- Z0F04: a journal line is a positive debit or a positive credit, never both and never neither.
CREATE OR REPLACE FUNCTION finance_journal_line() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF ((NEW.debit > 0 AND NEW.credit IS NULL) OR (NEW.credit > 0 AND NEW.debit IS NULL)) IS NOT TRUE THEN
    RAISE EXCEPTION 'a journal line is one positive debit or credit' USING ERRCODE = 'Z0F04';
  END IF;
  RETURN NEW;
END $$;
CREATE OR REPLACE TRIGGER journal_lines_line BEFORE INSERT OR UPDATE ON journal_lines FOR EACH ROW EXECUTE FUNCTION finance_journal_line();

-- Z0F05: at the commit, the live lines of each entry a transaction touched have as many debits as credits (a deferred constraint trigger, so
-- the lines of one entry are written one by one and judged together).
CREATE OR REPLACE FUNCTION finance_entry_balances() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF EXISTS (SELECT 1 FROM journal_lines l WHERE l.journal_entry_id IN (OLD.journal_entry_id, NEW.journal_entry_id) AND l.deleted_at IS NULL
             GROUP BY l.journal_entry_id HAVING sum(coalesce(l.debit, 0)) <> sum(coalesce(l.credit, 0))) THEN
    RAISE EXCEPTION 'the debits and credits of an entry differ' USING ERRCODE = 'Z0F05';
  END IF;
  RETURN NULL;
END $$;
DROP TRIGGER IF EXISTS journal_lines_balance ON journal_lines;
CREATE CONSTRAINT TRIGGER journal_lines_balance AFTER INSERT OR UPDATE OR DELETE ON journal_lines DEFERRABLE INITIALLY DEFERRED
  FOR EACH ROW EXECUTE FUNCTION finance_entry_balances();

-- Z0F07: at the commit, an entry that names an invoice names an issued one (no longer a draft): the issue's own entry sees its invoice issued
-- in its transaction, and a raw write naming a draft never commits, so nobody holds the one entry of a document (its Unique edge; no client
-- body names it, HookSet). A credit note has no draft: its entry is made in its create.
CREATE OR REPLACE FUNCTION finance_entry_document() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF NEW.invoice_id IS NOT NULL AND NOT EXISTS (SELECT 1 FROM invoices i WHERE i.id = NEW.invoice_id AND i.status <> 'draft') THEN
    RAISE EXCEPTION 'an entry posts an issued invoice, not a draft' USING ERRCODE = 'Z0F07';
  END IF;
  RETURN NULL;
END $$;
DROP TRIGGER IF EXISTS journal_entries_document ON journal_entries;
CREATE CONSTRAINT TRIGGER journal_entries_document AFTER INSERT OR UPDATE OF invoice_id ON journal_entries DEFERRABLE INITIALLY DEFERRED
  FOR EACH ROW EXECUTE FUNCTION finance_entry_document();
