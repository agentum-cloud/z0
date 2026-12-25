// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package finance

import (
	"context"
	"errors"
	"fmt"
	"math/big"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/examples/erp/z0/app/master"
)

// The accounts the receivables post to: an issued invoice debits the customers and credits the revenue, a credit note the other way round.
const (
	receivables = "1100"
	revenue     = "4000"
)

// NumberSeries is the counter of one series (INV, CRN) for one fiscal year: the SQL of the module takes the next number from it in the
// transaction of the write that is numbered, so a write that rolls back gives the number back. Staff open a series for a year; nobody else
// writes it.
type NumberSeries struct{ z0.Schema }

// Fields of a series.
func (NumberSeries) Fields() []z0.Field {
	return []z0.Field{
		z0.String("code").MaxLen(8).Filter(),
		z0.Int("fiscal_year").Min(2000).Max(9999),
		z0.Int("next").Default(1).HookSet().Comment("The next number of the series; the SQL of the module moves it."),
	}
}

// Indexes: one counter for a series and a year.
func (NumberSeries) Indexes() []z0.Index { return []z0.Index{z0.Unique("code", "fiscal_year")} }

// Invoice is a bill to a customer. It is a draft until issue, which gives it its number (the SQL), its total (the sum of its lines) and its
// journal entry (the Hook), all in the transaction of the issue. An issued invoice is never deleted: a credit note cancels it.
type Invoice struct{ z0.Schema }

// Fields of an invoice.
func (Invoice) Fields() []z0.Field {
	return []z0.Field{
		z0.String("number").MaxLen(40).Generated().Unique().Filter().Comment("INV-<year>-<n>, given at issue by the SQL of the module, with no gap."),
		z0.Date("issued_on").Optional().Immutable().Comment("The accounting date of the issue, given by issue (the day of the issue when left out); its year picks the number series."),
		z0.Time("due_at").Label("Due").Optional().Filter().Comment("When the customer must have paid; the dunning flow reminds them after it."),
		z0.Decimal("total", 14, 2).Optional().HookSet().Comment("The sum of the lines, set by issue."),
		z0.Enum("status").Values("draft", "issued", "paid", "cancelled").Default("draft").Strict().Filter(),
		z0.Int("dunning_level").Label("Reminders sent").Default(0).Min(0).Strict().Comment("How many reminders the customer was sent."),
	}
}

// Edges: the customer billed.
func (Invoice) Edges() []z0.Edge { return []z0.Edge{z0.To("customer", master.Customer{})} }

// Actions of an invoice: issue, pay, cancel (the credit note's), remind (the dunning flow's), and redate, which moves the due date of an
// issued invoice (an issued invoice is never updated or patched).
func (Invoice) Actions() []z0.Action {
	return []z0.Action{
		z0.Act("issue").Sets("status", "issued").From("draft").Input("issued_on"),
		z0.Act("pay").Sets("status", "paid").From("issued"),
		z0.Act("cancel").Sets("status", "cancelled").From("issued"),
		z0.Act("remind").Input("dunning_level"),
		z0.Act("redate").Input("due_at"),
	}
}

// Hook of an invoice: issue sums the lines into the total and posts the journal entry (receivables against revenue) in the issue's transaction,
// so the invoice is issued with its number and its entry, or nothing is.
func (Invoice) Hook() z0.Hook {
	return func(ctx context.Context, req z0.Request, rec map[string]any) error {
		if req.Action != "issue" {
			return nil
		}
		lines, err := z0.ReaderFrom(ctx).List("invoice_line", 200, z0.Eq("invoice_id", rec["id"]))
		if err != nil {
			return err
		}
		if len(lines) == 0 || len(lines) == 200 { // ponytail: 199 lines at most, the Reader's page; page by created_at when an invoice needs more
			return errors.New("an invoice is issued with 1 to 199 lines")
		}
		total := new(big.Rat)
		for _, l := range lines {
			a, ok := new(big.Rat).SetString(fmt.Sprint(l["amount"]))
			if !ok {
				return errors.New("a line has no amount")
			}
			total.Add(total, a)
		}
		if rec["issued_on"] == nil {
			rec["issued_on"] = req.At.UTC().Format("2006-01-02")
		}
		rec["total"] = total.FloatString(2)
		return journal(ctx, rec["issued_on"], rec["total"], receivables, revenue)
	}
}

// InvoiceLine is a line of an invoice, a part of it: a line written bumps the invoice's version.
type InvoiceLine struct{ z0.Schema }

// Fields of a line; the amount is the database's.
func (InvoiceLine) Fields() []z0.Field {
	return []z0.Field{
		z0.String("description").MaxLen(200),
		z0.Int("qty").Label("Quantity").Min(1),
		z0.Decimal("unit_price", 12, 2).Min(0),
		z0.Decimal("amount", 14, 2).GeneratedAs(`{"*":[{"ref":"$record.qty"},{"ref":"$record.unit_price"}]}`),
	}
}

// Edges: the invoice the line is a part of.
func (InvoiceLine) Edges() []z0.Edge { return []z0.Edge{z0.To("invoice", Invoice{}).Part()} }

// CreditNote cancels an issued invoice whole: it is numbered in its own series (CRN, the SQL), and its Hook posts the reverse entry and cancels
// the invoice, in the transaction of its create.
type CreditNote struct{ z0.Schema }

// Fields of a credit note.
func (CreditNote) Fields() []z0.Field {
	return []z0.Field{
		z0.String("number").MaxLen(40).Generated().Unique().Filter().Comment("CRN-<year>-<n>, given at the create by the SQL of the module."),
		z0.Date("issued_on").Comment("The accounting date of the credit note; its year picks the number series."),
		z0.Decimal("amount", 14, 2).HookSet().Comment("The total of the invoice it cancels."),
	}
}

// Edges: the invoice cancelled, one credit note for each.
func (CreditNote) Edges() []z0.Edge { return []z0.Edge{z0.To("invoice", Invoice{}).Unique()} }

// Hook of a credit note: its create takes the total of the issued invoice, posts the reverse entry and cancels the invoice.
func (CreditNote) Hook() z0.Hook {
	return func(ctx context.Context, req z0.Request, rec map[string]any) error {
		if req.Op != z0.OpCreate {
			return nil
		}
		inv, ok, err := z0.ReaderFrom(ctx).Get("invoice", fmt.Sprint(rec["invoice_id"]))
		if err != nil {
			return err
		}
		if !ok || inv["status"] != "issued" {
			return errors.New("only an issued invoice is credited")
		}
		rec["amount"] = inv["total"]
		if err := journal(ctx, rec["issued_on"], inv["total"], revenue, receivables); err != nil {
			return err
		}
		return z0.WriterFrom(ctx).Patch("invoice", fmt.Sprint(inv["id"]), map[string]any{"status": "cancelled"})
	}
}

// journal writes the journal entry of the document whose Hook calls it on day, of amount: debit the account of code debit, credit that of code
// credit. The entry's Hook names the document from the write it is made for (Request.Outer): no body names it. The writes run in the document's
// transaction, as its writer: the rows of journal_entry and journal_line judge them.
func journal(ctx context.Context, day, amount any, debit, credit string) error {
	r, w := z0.ReaderFrom(ctx), z0.WriterFrom(ctx)
	accounts := map[string]any{}
	for _, code := range []string{debit, credit} {
		got, err := r.List("account", 1, z0.Eq("code", code))
		if err != nil {
			return err
		}
		if len(got) == 0 {
			return fmt.Errorf("no account %s", code)
		}
		accounts[code] = got[0]["id"]
	}
	entry, err := w.Create("journal_entry", map[string]any{"posting_date": day})
	if err != nil {
		return err
	}
	if _, err = w.Create("journal_line", map[string]any{"journal_entry_id": entry, "account_id": accounts[debit], "debit": amount}); err != nil {
		return err
	}
	_, err = w.Create("journal_line", map[string]any{"journal_entry_id": entry, "account_id": accounts[credit], "credit": amount})
	return err
}
