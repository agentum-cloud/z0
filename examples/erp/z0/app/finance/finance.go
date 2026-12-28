// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Package finance is the money of the ERP: receivables (the invoices, their lines and credit notes, numbered without a gap), payables (the
// vendor bills, the weekly payment run and its payments), the general ledger (accounts, journal entries, fiscal periods and their close) and the
// bank. Who may do what, and the flows, are the owners' to say; the rules a writer of any kind must obey (the numbering, the period lock, the
// balance of an entry) are finance.sql, the SQL of [Plugin]; the logic in Go is the Hooks that post an invoice or a credit note to the ledger in its own
// transaction (ar.go), and those that name an entry's document from the write that posts it and keep its lines to that write (gl.go).
package finance

import (
	"bytes"
	"context"
	_ "embed" // finance.sql
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/agentum-cloud/z0"
)

// Plugin is the finance module's plugin: its SQL and the handler named finance, which sends a released payment, or a released payroll run, to
// the bank whose address the record bank_connection holds, and marks it sent with the bank's reference. The bank deduplicates by the key it is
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

// sqlText is the module's one SQL file: the rules of the books that every writer obeys, raw SQL and cascades too (the numbering, the period
// lock and its dates, the lines of an entry and its balance).
//
//go:embed finance.sql
var sqlText string

// Transfer is what the bank is sent: Key is the id of the payment or of the payroll run (the bank's idempotency key), Amount its total, Lines
// how many payees it pays.
type Transfer struct {
	Key    string `json:"key"`
	Amount string `json:"amount"`
	Lines  int    `json:"lines"`
}

// send reads the released record and the bank's address in one Do, posts the transfer outside any transaction, and marks the record sent with
// the bank's reference in a second Do. A record that is no longer released (a redelivery after the mark) sends nothing.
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
		banks, err := tx.List("bank_connection", 2)
		if err != nil {
			return err
		}
		if len(banks) != 1 {
			return errors.New("the app has no bank connection, or more than one") // retried: the payment waits for the one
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
		if _, err = tx.Action(e.Resource, e.RecordID, "mark_sent", map[string]any{"bank_ref": ref}); err == nil && e.Resource == "payment" {
			_, err = tx.Action("vendor_bill", fmt.Sprint(rec["vendor_bill_id"]), "pay", nil)
		}
		return err
	})
}

// maxAnswer bounds what post reads of the bank's answer, a reference.
const maxAnswer = 64 << 10

// client posts to the bank. It never follows a redirect: a 3xx is the last response, which post refuses, so a moved or compromised bank cannot
// send the server's transfer, its body and its key, anywhere else. It gives up after 30 s, the body included. It has no private-address
// dialer: the owner, who alone writes the address, may host the bank's gateway on a private network.
var client = &http.Client{Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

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
	res, err := client.Do(req) // #nosec G107 G704 -- the bank's address is the finance record bank_connection, which only the owner writes; no redirect is followed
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
	if err := json.NewDecoder(io.LimitReader(res.Body, maxAnswer)).Decode(&out); err != nil {
		return "", fmt.Errorf("the bank's answer: %w", err)
	}
	if out.Ref == "" {
		return "", errors.New("the bank answered no reference")
	}
	return out.Ref, nil
}
