// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package apptest

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/agentum-cloud/z0/internal/model"
)

// The edges between partitioned resources are composite keys of the database itself, so SQL that does not pass through the engine
// (the app's own migrations, a report, a script) cannot make a record name a parent of another company either.

// rawFirms is a database with the tables of the fixture and two firms, each with an invoice, made by raw SQL.
type rawFirms struct {
	d                *pgx.Conn
	a, b, invA, invB string
}

func newRawFirms(t *testing.T) *rawFirms {
	t.Helper()
	d, _ := emptyPG(t, "testdata/partition.sql")
	r := &rawFirms{d: d, a: model.NewID(), b: model.NewID(), invA: model.NewID(), invB: model.NewID()}
	for _, f := range [][2]string{{r.a, "A"}, {r.b, "B"}} {
		r.must("INSERT INTO firms (id, version, created_at, updated_at, name) VALUES ($1, 1, now(), now(), $2)", f[0], f[1])
	}
	for _, i := range [][2]string{{r.invA, r.a}, {r.invB, r.b}} {
		r.must("INSERT INTO invoices (id, version, created_at, updated_at, total, firm_id) VALUES ($1, 1, now(), now(), 1, $2)", i[0], i[1])
	}
	return r
}

func (r *rawFirms) exec(sql string, args ...any) error {
	_, err := r.d.Exec(context.Background(), sql, args...)
	return err
}

func (r *rawFirms) must(sql string, args ...any) {
	if err := r.exec(sql, args...); err != nil {
		panic(fmt.Sprintf("%s: %v", sql, err))
	}
}

// line inserts a line of firm that names invoice.
func (r *rawFirms) line(firm, invoice string) error {
	return r.exec("INSERT INTO lines (id, version, created_at, updated_at, text, invoice_id, firm_id) VALUES ($1, 1, now(), now(), 'x', $2, $3)", model.NewID(), invoice, firm)
}

// receipt inserts a receipt of firm that names invoice.
func (r *rawFirms) receipt(firm, invoice string) error {
	return r.exec("INSERT INTO receipts (id, version, created_at, updated_at, number, invoice_id, firm_id) VALUES ($1, 1, now(), now(), 'n', $2, $3)", model.NewID(), invoice, firm)
}

// violation is the SQLSTATE and the constraint of a refusal of the database, "" for none.
func violation(err error) string {
	var pg *pgconn.PgError
	if errors.As(err, &pg) {
		return pg.Code + " " + pg.ConstraintName
	}
	if err != nil {
		return err.Error()
	}
	return ""
}

func TestTheDatabaseRefusesACrossPartitionEdge(t *testing.T) {
	r := newRawFirms(t)
	if err := r.line(r.a, r.invA); err != nil {
		t.Fatalf("a line of A on an invoice of A: %v", err)
	}
	if err := r.line(r.b, r.invB); err != nil {
		t.Fatalf("a line of B on an invoice of B: %v", err)
	}
	const refused = "23503 lines_invoice_id_fkey"
	for _, c := range []struct{ what, firm, invoice string }{
		{"a line of A on an invoice of B", r.a, r.invB},
		{"a line of B on an invoice of A", r.b, r.invA},
		{"a line of A on an invoice that is not there", r.a, model.NewID()},
	} {
		if got := violation(r.line(c.firm, c.invoice)); got != refused {
			t.Errorf("%s: %q, want %q", c.what, got, refused)
		}
	}
	// the same when a record that is there is moved to the invoice of another firm, and when its firm is changed under its invoice
	line := model.NewID()
	r.must("INSERT INTO lines (id, version, created_at, updated_at, text, invoice_id, firm_id) VALUES ($1, 1, now(), now(), 'x', $2, $3)", line, r.invA, r.a)
	if got := violation(r.exec("UPDATE lines SET invoice_id = $2 WHERE id = $1", line, r.invB)); got != refused {
		t.Errorf("a line moved to an invoice of B: %q, want %q", got, refused)
	}
	if got := violation(r.exec("UPDATE lines SET firm_id = $2 WHERE id = $1", line, r.b)); got != refused {
		t.Errorf("a line of A moved to the firm B with its invoice: %q, want %q", got, refused)
	}
	// a tree: a parent of another firm is refused the same way
	node := func(firm, parent string) error {
		return r.exec("INSERT INTO entries (id, version, created_at, updated_at, text, line_id, firm_id) VALUES ($1, 1, now(), now(), 'x', $2, $3)", model.NewID(), parent, firm)
	}
	if got := violation(node(r.a, line)); got != "" {
		t.Errorf("an entry of A on a line of A: %q", got)
	}
	if got := violation(node(r.b, line)); got != "23503 entries_line_id_fkey" {
		t.Errorf("an entry of B on a line of A: %q", got)
	}
}

// A one-to-one unique tells nothing of another company: a receipt of B that names an invoice of A is refused by the key whether A's invoice
// holds a receipt or not (never by the unique, which would say the invoice exists and is taken).
func TestAOneToOneUniqueIsNoExistenceOracleInTheDatabase(t *testing.T) {
	r := newRawFirms(t)
	spare := model.NewID()
	r.must("INSERT INTO invoices (id, version, created_at, updated_at, total, firm_id) VALUES ($1, 1, now(), now(), 1, $2)", spare, r.a)
	if err := r.receipt(r.a, r.invA); err != nil {
		t.Fatalf("the receipt of an invoice of A: %v", err)
	}
	if err := r.receipt(r.b, r.invB); err != nil {
		t.Fatalf("the receipt of an invoice of B: %v", err)
	}
	if got := violation(r.receipt(r.a, r.invA)); got != "23505 receipts_firm_id_invoice_id_key" {
		t.Errorf("a second receipt of an invoice of A: %q, want the unique of A", got)
	}
	want := "23503 receipts_invoice_id_fkey"
	for _, c := range []struct{ what, invoice string }{
		{"an invoice of A that holds a receipt", r.invA},
		{"an invoice of A that holds none", spare},
		{"an invoice that is not there", model.NewID()},
	} {
		if got := violation(r.receipt(r.b, c.invoice)); got != want {
			t.Errorf("a receipt of B that names %s: %q, want %q", c.what, got, want)
		}
	}
}

// The keys are not deferred, and need not be: a batch that creates an invoice and a line on it, in this order, in one transaction, works.
func TestABatchCreatesAParentAndItsChildInOneTransaction(t *testing.T) {
	ptEach(t, func(t *testing.T, w *ptWorld) {
		inv, line := model.NewID(), model.NewID()
		ops := fmt.Sprintf(`{"operations":[`+
			`{"resource":"invoices","op":"create","body":{"id":%q,"total":3,"firm_id":%q}},`+
			`{"resource":"lines","op":"create","body":{"id":%q,"text":"t","invoice_id":%q,"firm_id":%q}}]}`, inv, w.A, line, inv, w.A)
		if code, out := w.Call(w.lan, "POST", "/batch", ops); code != 200 {
			t.Fatalf("a batch of an invoice and its line: %d %s", code, out)
		}
		if got := w.status(w.lan, "GET", "/lines/"+line, ""); got != 200 {
			t.Errorf("the line of the batch: %d", got)
		}
	})
}
