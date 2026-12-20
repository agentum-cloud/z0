// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package finance

import "github.com/agentum-cloud/z0"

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

// Edges: the document the entry posts, when one does; a document has one entry.
func (JournalEntry) Edges() []z0.Edge {
	return []z0.Edge{z0.To("invoice", Invoice{}).Optional().Unique(), z0.To("credit_note", CreditNote{}).Optional().Unique()}
}

// JournalLine is a line of an entry, a part of it: a debit or a credit of an account. The SQL of the module takes one positive side, balances
// each entry at the commit, and adds no line to an entry a document posted.
type JournalLine struct{ z0.Schema }

// Fields of a line.
func (JournalLine) Fields() []z0.Field {
	return []z0.Field{z0.Decimal("debit", 14, 2).Optional(), z0.Decimal("credit", 14, 2).Optional()}
}

// Edges: the entry, and the account.
func (JournalLine) Edges() []z0.Edge {
	return []z0.Edge{z0.To("journal_entry", JournalEntry{}).Part(), z0.To("account", Account{})}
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

// Fields of a rate.
func (FxRate) Fields() []z0.Field {
	return []z0.Field{z0.String("currency").MaxLen(3).Filter(), z0.Decimal("rate", 18, 8)}
}

// Edges: the period.
func (FxRate) Edges() []z0.Edge { return []z0.Edge{z0.To("fiscal_period", FiscalPeriod{})} }

// Indexes: one rate of a currency for a period.
func (FxRate) Indexes() []z0.Index { return []z0.Index{z0.Unique("fiscal_period", "currency")} }
