// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Package payroll is the monthly pay of the ERP: a profile for each payee, a run for each month, and the payslips the flow payroll-run makes of
// the active profiles (an each, the tax an expression of the step). A staff member approves the run in person, with a second person's vote when
// the total moves more than a tenth from the month before; the flow then releases the run to the bank (the handler finance). Who may do what,
// and the flow, are the owners' to say.
package payroll

import "github.com/agentum-cloud/z0"

// PayrollProfile is a payee: their monthly gross and the rate of tax withheld.
type PayrollProfile struct{ z0.Schema }

// Fields of a profile.
func (PayrollProfile) Fields() []z0.Field {
	return []z0.Field{
		z0.String("name").MaxLen(200).Title(),
		z0.Decimal("gross", 12, 2).Min(0),
		z0.Decimal("tax_rate", 5, 4).Min(0).Max(1).Comment("The share of the gross withheld, 0.2000 for a fifth."),
		z0.Enum("status").Values("active", "left").Default("active").Filter(),
	}
}

// PayrollRun is the pay of one month, with the run of the month before (the variance row compares the two).
type PayrollRun struct{ z0.Schema }

// Fields of a run.
func (PayrollRun) Fields() []z0.Field {
	return []z0.Field{
		z0.String("period").MaxLen(7).Unique().Filter().Title().Comment("The month paid, 2026-12."),
		z0.Enum("status").Values("draft", "computed", "approved", "released", "sent").Default("draft").Strict().Filter(),
		z0.String("bank_ref").Label("Bank reference").MaxLen(64).Optional().Comment("The bank's reference of the transfer, given by mark_sent."),
	}
}

// Edges: the run of the month before, when there is one. A run is the previous of one run at most, a run is approved only when its previous is
// approved, and after the first approved run none is approved with no previous, whatever the votes: so the approved runs are one chain and
// the variance row compares with the last approved run.
func (PayrollRun) Edges() []z0.Edge {
	return []z0.Edge{z0.To("previous", PayrollRun{}).Optional().Unique().Ref("next_run")}
}

// Writers: the four-eyes row reads who opened the run.
func (PayrollRun) Writers() bool { return true }

// Actions of a run.
func (PayrollRun) Actions() []z0.Action {
	return []z0.Action{
		z0.Act("compute").Sets("status", "computed").From("draft"),
		z0.Act("approve").Sets("status", "approved").From("computed"),
		z0.Act("release").Sets("status", "released").From("approved"),
		z0.Act("mark_sent").Sets("status", "sent").From("released").Input("bank_ref"),
	}
}

// Payslip is the pay of one payee in a run; the net is the database's.
type Payslip struct{ z0.Schema }

// Fields of a payslip.
func (Payslip) Fields() []z0.Field {
	return []z0.Field{
		z0.Decimal("gross", 12, 2),
		z0.Decimal("tax", 12, 2),
		z0.Decimal("net", 12, 2).GeneratedAs(`{"-":[{"ref":"$record.gross"},{"ref":"$record.tax"}]}`),
	}
}

// Edges: the run and the payee. A payslip goes with its run (Cascade): the cancel of a run not approved deletes its payslips, each judged by
// its own rows, which allow a payslip's delete only once its run is gone.
func (Payslip) Edges() []z0.Edge {
	return []z0.Edge{z0.To("payroll_run", PayrollRun{}).Cascade(), z0.To("payroll_profile", PayrollProfile{})}
}

// Indexes: one payslip of a payee in a run.
func (Payslip) Indexes() []z0.Index { return []z0.Index{z0.Unique("payroll_run", "payroll_profile")} }
