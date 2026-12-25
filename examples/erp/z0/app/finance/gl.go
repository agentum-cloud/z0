// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package finance

import (
	"context"
	"errors"
	"fmt"

	"github.com/agentum-cloud/z0"
)

// Account is an account of the chart.
type Account struct{ z0.Schema }

// Fields of an account.
func (Account) Fields() []z0.Field {
	return []z0.Field{
		z0.String("code").MaxLen(10).Unique().Filter(),
		z0.String("name").MaxLen(100).Title(),
		z0.Enum("kind").Values("asset", "liability", "equity", "income", "expense"),
	}
}

// JournalEntry is one posting of the ledger, dated; the SQL of the module refuses one into a locked period.
type JournalEntry struct{ z0.Schema }

// Fields of an entry.
func (JournalEntry) Fields() []z0.Field {
	return []z0.Field{z0.Date("posting_date").Filter(), z0.String("memo").MaxLen(200).Optional()}
}

// Edges: the document the entry posts, when one does; a document has one entry. No client body writes them (HookSet): the Hook sets them.
func (JournalEntry) Edges() []z0.Edge {
	return []z0.Edge{z0.To("invoice", Invoice{}).Optional().Unique().HookSet(), z0.To("credit_note", CreditNote{}).Optional().Unique().HookSet()}
}

// Hook of an entry: the document it posts is the write that made it. An entry created by the Writer of an invoice's issue names that invoice,
// one created by the Writer of a credit note's create names that credit note, and any other entry names no document.
func (JournalEntry) Hook() z0.Hook {
	return func(_ context.Context, req z0.Request, rec map[string]any) error {
		o := req.Outer
		if req.Op != z0.OpCreate || o == nil {
			return nil
		}
		switch {
		case o.Resource == "invoice" && o.Action == "issue":
			rec["invoice_id"] = o.New["id"]
		case o.Resource == "credit_note" && o.Op == z0.OpCreate:
			rec["credit_note_id"] = o.New["id"]
		}
		return nil
	}
}

// JournalLine is a line of an entry, a part of it: a debit or a credit of an account. The SQL of the module takes one positive side and balances
// each entry at the commit; the Hook keeps the lines of an entry a document posted to the write that posted it.
type JournalLine struct{ z0.Schema }

// Fields of a line.
func (JournalLine) Fields() []z0.Field {
	return []z0.Field{z0.Decimal("debit", 14, 2).Optional(), z0.Decimal("credit", 14, 2).Optional()}
}

// Edges: the entry, and the account.
func (JournalLine) Edges() []z0.Edge {
	return []z0.Edge{z0.To("journal_entry", JournalEntry{}).Part(), z0.To("account", Account{})}
}

// Hook of a line: a line of an entry a document posted is written only by the Hook's Writer of the write that posted it (the request's Outer
// is that invoice's issue, or that credit note's create). Any other write of such a line (a client's create, replace, patch, delete or restore,
// a move of a line into or out of such an entry, another Hook's inner write) is refused, whatever the rows say. An entry's document is fixed
// at its create (HookSet), so the read cannot race a write that posts it.
func (JournalLine) Hook() z0.Hook {
	return func(ctx context.Context, req z0.Request, rec map[string]any) error {
		for _, id := range []any{rec["journal_entry_id"], req.Old["journal_entry_id"]} {
			if id == nil {
				continue
			}
			e, ok, err := z0.ReaderFrom(ctx).Get("journal_entry", fmt.Sprint(id))
			if err != nil {
				return err
			}
			if ok && !postedBy(req.Outer, e) {
				return errors.New("an entry a document posted takes no line but its own")
			}
		}
		return nil
	}
}

// postedBy tells whether the write o may write the lines of the entry e: any write for a manual entry (no document), and for a posted one only
// the write that posted it, the issue of its invoice or the create of its credit note.
func postedBy(o *z0.Request, e map[string]any) bool {
	switch {
	case e["invoice_id"] != nil:
		return o != nil && o.Resource == "invoice" && o.Action == "issue" && fmt.Sprint(o.New["id"]) == fmt.Sprint(e["invoice_id"])
	case e["credit_note_id"] != nil:
		return o != nil && o.Resource == "credit_note" && o.Op == z0.OpCreate && fmt.Sprint(o.New["id"]) == fmt.Sprint(e["credit_note_id"])
	}
	return true
}

// FiscalPeriod is a period of the books: the flow gl-close opens its close at close_from (the first business day after it, a date the staff
// write), the flow gl-lock locks it when its last close task is done, and the SQL of the module then refuses every posting into it.
type FiscalPeriod struct{ z0.Schema }

// Fields of a period.
func (FiscalPeriod) Fields() []z0.Field {
	return []z0.Field{
		z0.String("code").MaxLen(10).Unique().Filter(),
		z0.Date("starts_on"),
		z0.Date("ends_on"),
		z0.Time("close_from").Filter().Comment("When the close of the period starts (the flow gl-close)."),
		z0.Enum("status").Values("open", "closing", "locked").Default("open").Strict().Filter(),
	}
}

// Actions of a period.
func (FiscalPeriod) Actions() []z0.Action {
	return []z0.Action{
		z0.Act("start_close").Sets("status", "closing").From("open"),
		z0.Act("lock").Sets("status", "locked").From("closing"),
	}
}

// CloseTask is one task of a period's close.
type CloseTask struct{ z0.Schema }

// Fields of a task.
func (CloseTask) Fields() []z0.Field {
	return []z0.Field{
		z0.String("name").MaxLen(100),
		z0.Enum("status").Values("open", "done").Default("open").Strict().Filter(),
	}
}

// Edges: the period.
func (CloseTask) Edges() []z0.Edge { return []z0.Edge{z0.To("fiscal_period", FiscalPeriod{})} }

// Actions of a task.
func (CloseTask) Actions() []z0.Action {
	return []z0.Action{z0.Act("complete").Sets("status", "done").From("open")}
}

// FxRate is the closing rate of a currency for a period: the close revalues each currency that has one.
type FxRate struct{ z0.Schema }

// Comment is what the list is called.
func (FxRate) Comment() string { return "FX rates" }

// Fields of a rate.
func (FxRate) Fields() []z0.Field {
	return []z0.Field{z0.String("currency").MaxLen(3).Filter(), z0.Decimal("rate", 18, 8)}
}

// Edges: the period.
func (FxRate) Edges() []z0.Edge { return []z0.Edge{z0.To("fiscal_period", FiscalPeriod{})} }

// Indexes: one rate of a currency for a period.
func (FxRate) Indexes() []z0.Index { return []z0.Index{z0.Unique("fiscal_period", "currency")} }
