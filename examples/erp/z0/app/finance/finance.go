// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Package finance is the money of the ERP: receivables (the invoices, their lines and credit notes, numbered without a gap), payables (the
// vendor bills, the weekly payment run and its payments), the general ledger (accounts, journal entries, fiscal periods and their close) and the
// bank. Who may do what, and the flows, are seed/finance.json; the rules a writer of any kind must obey (the numbering, the period lock) are the
// SQL of [Plugin]; the one logic in Go is the Hook that posts an invoice or a credit note to the ledger in its own transaction (ar.go).
package finance

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/agentum-cloud/z0"
)

// Plugin is the finance module's plugin: its SQL and the handler named finance, which sends a released payment, or a released payroll run, to
// the bank whose address the record bank_connection holds, and confirms it with the bank's reference. The bank deduplicates by the key it is
// given (the record's id), so a delivery that comes again sends nothing twice.
func Plugin() z0.Option {
	var h z0.Handler
	h, opt := z0.WithPlugin(z0.Plugin{Name: "finance", SQL: func([]z0.Interface) (string, error) { return sqlText, nil }, Handler: z0.Handler{
		Resources: []string{"payment", "payroll_run"}, Runners: 8, Attempts: 10, Lease: time.Minute,
		Match: func(_ context.Context, r z0.Request) []string {
			if r.Action == "release" {
				return []string{"send"}
			}
			return nil
		},
		Func: func(ctx context.Context, _ http.Handler, e z0.Event) error { return send(ctx, h, e) },
	}})
	return opt
}

// sqlText holds the rules of the module that every writer obeys, raw SQL and cascades too:
//   - the number of an invoice (at issue) and of a credit note (at create), one counter row of number_series for each series and fiscal year,
//     updated in the transaction of the write: a write that rolls back gives its number back, so the numbers have no gap;
//   - the period lock: no journal entry is written, or changed (a line added bumps its entry), into a fiscal period that is locked.
//
// The counter row is a resource of the app, so the update bumps its version, as a write of z0 does.
const sqlText = `CREATE OR REPLACE FUNCTION finance_next_number(series text, day date) RETURNS text LANGUAGE plpgsql AS $$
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
CREATE OR REPLACE FUNCTION finance_period_lock() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF EXISTS (SELECT 1 FROM fiscal_periods p WHERE p.status = 'locked' AND p.deleted_at IS NULL
             AND NEW.posting_date BETWEEN p.starts_on AND p.ends_on) THEN
    RAISE EXCEPTION 'the period is locked' USING ERRCODE = 'Z0F02';
  END IF;
  RETURN NEW;
END $$;
CREATE OR REPLACE TRIGGER invoices_number BEFORE UPDATE ON invoices FOR EACH ROW
  WHEN (OLD.status = 'draft' AND NEW.status = 'issued') EXECUTE FUNCTION finance_number_invoice();
CREATE OR REPLACE TRIGGER credit_notes_number BEFORE INSERT ON credit_notes FOR EACH ROW EXECUTE FUNCTION finance_number_credit_note();
CREATE OR REPLACE TRIGGER journal_entries_period_lock BEFORE INSERT OR UPDATE ON journal_entries FOR EACH ROW EXECUTE FUNCTION finance_period_lock();
`

// Transfer is what the bank is sent: Key is the id of the payment or of the payroll run (the bank's idempotency key), Amount its total, Lines
// how many payees it pays.
type Transfer struct {
	Key    string `json:"key"`
	Amount string `json:"amount"`
	Lines  int    `json:"lines"`
}

// send reads the released record and the bank's address in one Do, posts the transfer outside any transaction, and confirms the record with
// the bank's reference in a second Do. A record that is no longer released (a redelivery after the confirm) sends nothing.
func send(ctx context.Context, h z0.Handler, e z0.Event) error {
	as := z0.AsHandler(h)
	var t Transfer
	var url string
	err := z0.Do(ctx, as, func(tx z0.Tx) error {
		url = ""
		rec, ok, err := tx.Get(e.Resource, e.RecordID)
		if err != nil || !ok || rec["status"] != "released" {
			return err
		}
		banks, err := tx.List("bank_connection", 1)
		if err != nil {
			return err
		}
		if len(banks) == 0 {
			return errors.New("no bank connection") // retried: the payment waits for one
		}
		t = Transfer{Key: e.RecordID, Lines: 1}
		if e.Resource == "payroll_run" { // ponytail: one batch per run, summed by the module's own read; a file of lines when a bank asks for one
			err = tx.SQL().QueryRow(tx.Context(), `SELECT count(*), coalesce(sum(net), 0)::text FROM payslips WHERE payroll_run_id = $1 AND deleted_at IS NULL`, e.RecordID).Scan(&t.Lines, &t.Amount)
		} else {
			t.Amount, _ = rec["amount"].(string)
		}
		url, _ = banks[0]["url"].(string)
		return err
	})
	if err != nil || url == "" {
		return err
	}
	ref, err := post(ctx, url, t)
	if err != nil {
		return err
	}
	return z0.Do(ctx, as, func(tx z0.Tx) error {
		rec, ok, err := tx.Get(e.Resource, e.RecordID)
		if err != nil || !ok || rec["status"] != "released" {
			return err
		}
		if _, err = tx.Action(e.Resource, e.RecordID, "confirm", map[string]any{"bank_ref": ref}); err == nil && e.Resource == "payment" {
			_, err = tx.Action("vendor_bill", fmt.Sprint(rec["vendor_bill_id"]), "pay", nil)
		}
		return err
	})
}

// post sends t to the bank at url and answers the bank's reference.
func post(ctx context.Context, url string, t Transfer) (string, error) {
	body, err := json.Marshal(t)
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", t.Key)
	res, err := http.DefaultClient.Do(req) // #nosec G107 G704 -- the bank's address is the finance record bank_connection, which only the owner writes
	if err != nil {
		return "", err
	}
	defer func() { _ = res.Body.Close() }()
	var out struct {
		Ref string `json:"ref"`
	}
	if res.StatusCode != http.StatusOK {
		return "", fmt.Errorf("the bank answered %d", res.StatusCode)
	}
	if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
		return "", fmt.Errorf("the bank's answer: %w", err)
	}
	if out.Ref == "" {
		return "", errors.New("the bank answered no reference")
	}
	return out.Ref, nil
}
