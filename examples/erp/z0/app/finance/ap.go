// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package finance

import (
	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/examples/erp/z0/app/master"
)

// VendorBill is a vendor's bill. A staff member approves it in person, when its vendor is approved, they wrote none of it (its writers set,
// lines included) and its amount is the sum of its lines; over 50,000.00 the approve needs a second person's vote on a cited request, by
// someone who wrote none of it (the approval level). An approved bill is never updated or patched, and no amount is negative. The flow ap-due marks it due a week before its date, and the weekly run (ap-weekly-run) pays the approved bills that are
// due: a list filters by equality only, so "due by next week" is the mark due, set by a date flow.
type VendorBill struct{ z0.Schema }

// Fields of a bill.
func (VendorBill) Fields() []z0.Field {
	return []z0.Field{
		z0.String("reference").MaxLen(60).Title().Comment("The vendor's number of the bill."),
		z0.Decimal("amount", 14, 2).Min(0),
		z0.Time("due_at").Label("Due").Filter().Comment("When the vendor must be paid."),
		z0.Enum("status").Values("new", "approved", "scheduled", "paid").Default("new").Strict().Filter(),
		z0.Enum("due").Label("Due this week").Values("no", "yes").Default("no").Strict().Filter().Comment("yes once the bill falls due within the week (the flow ap-due)."),
	}
}

// Edges: the vendor paid.
func (VendorBill) Edges() []z0.Edge { return []z0.Edge{z0.To("vendor", master.Vendor{})} }

// Writers: the approve row reads who wrote the bill and its lines.
func (VendorBill) Writers() bool { return true }

// Actions of a bill.
func (VendorBill) Actions() []z0.Action {
	return []z0.Action{
		z0.Act("approve").Sets("status", "approved").From("new"),
		z0.Act("schedule").Sets("status", "scheduled").From("approved"),
		z0.Act("pay").Sets("status", "paid").From("scheduled"),
		z0.Act("fall_due").Sets("due", "yes").From("no"),
	}
}

// VendorBillLine is a line of a bill, a part of it.
type VendorBillLine struct{ z0.Schema }

// Fields of a line.
func (VendorBillLine) Fields() []z0.Field {
	return []z0.Field{
		z0.String("description").MaxLen(200),
		z0.Int("qty").Label("Quantity").Min(1),
		z0.Decimal("unit_price", 12, 2).Min(0),
		z0.Decimal("amount", 14, 2).GeneratedAs(`{"*":[{"ref":"$record.qty"},{"ref":"$record.unit_price"}]}`),
	}
}

// Edges: the bill the line is a part of.
func (VendorBillLine) Edges() []z0.Edge { return []z0.Edge{z0.To("vendor_bill", VendorBill{}).Part()} }

// PaymentRun is one weekly run: the flow ap-weekly-run makes it and its payments, a staff member approves it in person (with a second
// person's vote over the weekly limit), and the flow then releases the payments to the bank.
type PaymentRun struct{ z0.Schema }

// Fields of a run.
func (PaymentRun) Fields() []z0.Field {
	return []z0.Field{z0.Enum("status").Values("draft", "submitted", "approved").Default("draft").Strict().Filter()}
}

// Actions of a run.
func (PaymentRun) Actions() []z0.Action {
	return []z0.Action{
		z0.Act("submit").Sets("status", "submitted").From("draft"),
		z0.Act("approve").Sets("status", "approved").From("submitted"),
	}
}

// Payment pays one bill in a run; the handler finance sends a released one to the bank and marks it sent with the bank's reference.
type Payment struct{ z0.Schema }

// Fields of a payment.
func (Payment) Fields() []z0.Field {
	return []z0.Field{
		z0.Decimal("amount", 14, 2),
		z0.Enum("status").Values("draft", "released", "sent").Default("draft").Strict().Filter(),
		z0.String("bank_ref").Label("Bank reference").MaxLen(64).Optional().Comment("The bank's reference of the transfer, given by mark_sent."),
	}
}

// Edges: the run, and the bill paid (once: a bill has one payment).
func (Payment) Edges() []z0.Edge {
	return []z0.Edge{z0.To("payment_run", PaymentRun{}), z0.To("vendor_bill", VendorBill{}).Unique()}
}

// Actions of a payment: release (the run's flow), mark_sent (the bank's handler).
func (Payment) Actions() []z0.Action {
	return []z0.Action{
		z0.Act("release").Sets("status", "released").From("draft"),
		z0.Act("mark_sent").Sets("status", "sent").From("released").Input("bank_ref"),
	}
}

// BankConnection is where the handler finance sends the transfers: the bank's address. A URL the server calls is an SSRF surface, so only the
// owner writes it: the seed lets the handler read it and nobody else, and the owner puts in force the row that names them (a seed cannot name
// the owners).
type BankConnection struct{ z0.Schema }

// Fields of a connection.
func (BankConnection) Fields() []z0.Field {
	return []z0.Field{z0.String("name").MaxLen(100), z0.URL("url").Comment("The address the transfers are posted to.")}
}
