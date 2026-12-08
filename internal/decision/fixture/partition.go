// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package fixture

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"

	"github.com/agentum-cloud/z0"
)

// The partitioning fixture: firms share one app. A person enters a firm through a seat; an invoice belongs to the firm of its edge; a
// currency belongs to none.

// Firm is the root of the partitioning: it declares nothing, its records are partitioned by their own id.
type Firm struct{ z0.Schema }

// Fields of a firm.
func (Firm) Fields() []z0.Field { return []z0.Field{z0.String("name").MaxLen(40)} }

// Person is a user: Global.
type Person struct{ z0.Schema }

// Fields of a person.
func (Person) Fields() []z0.Field { return []z0.Field{z0.String("name").MaxLen(40)} }

// Partition makes a person Global.
func (Person) Partition() z0.Partition { return z0.Global() }

// Seat says a person may enter a firm: the entitlement. Global, one for a person and a firm.
type Seat struct{ z0.Schema }

// Fields of a seat.
func (Seat) Fields() []z0.Field { return []z0.Field{z0.String("title").MaxLen(40).Optional()} }

// Edges of a seat.
func (Seat) Edges() []z0.Edge { return []z0.Edge{z0.To("user", Person{}), z0.To("firm", Firm{})} }

// Indexes of a seat: one for a person and a firm.
func (Seat) Indexes() []z0.Index { return []z0.Index{z0.Unique("user", "firm")} }

// Partition makes a seat Global.
func (Seat) Partition() z0.Partition { return z0.Global() }

// Invoice belongs to the partition of its firm.
type Invoice struct{ z0.Schema }

// Fields of an invoice: its total, and a scan of the paper.
func (Invoice) Fields() []z0.Field {
	return []z0.Field{z0.Int("total"), z0.File("scan").Optional().MaxSize(1 << 10).Accept("image/png")}
}

// MarkedHookRuns counts the calls of the hook of an invoice that holds the total 77 (see [Invoice.Hook]).
var MarkedHookRuns atomic.Int64

// Hook of an invoice refuses what it writes with the total 13, and a delete of one with the total 99: a hook that refuses is the 422 of a
// record the actor can get. A call on the total 77 is counted (MarkedHookRuns) and writes a currency "HK" through its Writer: app code
// that reads and writes raw, which must never run on a record of another partition.
func (Invoice) Hook() z0.Hook {
	return func(ctx context.Context, req z0.Request, rec map[string]any) error {
		bad := "13"
		if req.Op == z0.OpDelete {
			bad = "99"
		}
		switch fmt.Sprint(rec["total"]) {
		case bad:
			return errors.New("an unlucky total")
		case "77":
			MarkedHookRuns.Add(1)
			_, err := z0.WriterFrom(ctx).Create("currency", map[string]any{"code": "HK"})
			return err
		}
		return nil
	}
}

// Edges of an invoice: its firm, which never changes.
func (Invoice) Edges() []z0.Edge { return []z0.Edge{z0.To("firm", Firm{}).Immutable()} }

// Partition puts an invoice in the partition of its firm.
func (Invoice) Partition() z0.Partition { return z0.PartitionBy("firm") }

// Currency is shared by every firm.
type Currency struct{ z0.Schema }

// Fields of a currency.
func (Currency) Fields() []z0.Field { return []z0.Field{z0.String("code").MaxLen(3)} }

// Partition makes a currency Global.
func (Currency) Partition() z0.Partition { return z0.Global() }

// Line is a line of an invoice: one hop to its firm.
type Line struct{ z0.Schema }

// Fields of a line.
func (Line) Fields() []z0.Field { return []z0.Field{z0.String("text").MaxLen(40)} }

// Edges of a line: its invoice, which never changes.
func (Line) Edges() []z0.Edge { return []z0.Edge{z0.To("invoice", Invoice{}).Immutable()} }

// Partition puts a line in the partition of the firm of its invoice.
func (Line) Partition() z0.Partition { return z0.PartitionBy("invoice.firm") }

// Entry is an entry of a line: two hops to its firm.
type Entry struct{ z0.Schema }

// Fields of an entry.
func (Entry) Fields() []z0.Field { return []z0.Field{z0.String("text").MaxLen(40)} }

// Edges of an entry: its line, which never changes.
func (Entry) Edges() []z0.Edge { return []z0.Edge{z0.To("line", Line{}).Immutable()} }

// Partition puts an entry in the partition of the firm of the invoice of its line.
func (Entry) Partition() z0.Partition { return z0.PartitionBy("line.invoice.firm") }

// Note is a note of an entry: three hops to its firm.
type Note struct{ z0.Schema }

// Fields of a note.
func (Note) Fields() []z0.Field { return []z0.Field{z0.String("text").MaxLen(40)} }

// Edges of a note: its entry, which never changes.
func (Note) Edges() []z0.Edge { return []z0.Edge{z0.To("entry", Entry{}).Immutable()} }

// Partition puts a note in the partition of its path.
func (Note) Partition() z0.Partition { return z0.PartitionBy("entry.line.invoice.firm") }

// Mark is a mark of a note: four hops to its firm, the most a path may have.
type Mark struct{ z0.Schema }

// Fields of a mark.
func (Mark) Fields() []z0.Field { return []z0.Field{z0.String("text").MaxLen(40)} }

// Edges of a mark: its note, which never changes.
func (Mark) Edges() []z0.Edge { return []z0.Edge{z0.To("note", Note{}).Immutable()} }

// Partition puts a mark in the partition of its path.
func (Mark) Partition() z0.Partition { return z0.PartitionBy("note.entry.line.invoice.firm") }

// Region is a Global resource that names its firm: a path may run through it.
type Region struct{ z0.Schema }

// Fields of a region.
func (Region) Fields() []z0.Field { return []z0.Field{z0.String("name").MaxLen(40)} }

// Edges of a region: its firm (the root), which never changes.
func (Region) Edges() []z0.Edge { return []z0.Edge{z0.To("firm", Firm{}).Immutable()} }

// Partition makes a region Global.
func (Region) Partition() z0.Partition { return z0.Global() }

// Shipment is shipped from a region: one hop, through a Global resource, to its firm.
type Shipment struct{ z0.Schema }

// Fields of a shipment.
func (Shipment) Fields() []z0.Field { return []z0.Field{z0.String("text").MaxLen(40)} }

// Edges of a shipment: its region, which never changes.
func (Shipment) Edges() []z0.Edge { return []z0.Edge{z0.To("region", Region{}).Immutable()} }

// Partition puts a shipment in the partition of the firm of its region.
func (Shipment) Partition() z0.Partition { return z0.PartitionBy("region.firm") }

// Credit is a credit note of a firm. Its partition is its own firm (direct path). Its other edges are off the path: a required one to an
// invoice, optional ones to a line (one hop to a firm) and to an entry (two hops), and one to a partner firm (the root: an intercompany
// credit). Its reference is unique within a firm.
type Credit struct{ z0.Schema }

// Fields of a credit.
func (Credit) Fields() []z0.Field { return []z0.Field{z0.String("ref").MaxLen(20)} }

// Edges of a credit: its firm, which never changes, and the rest, which may.
func (Credit) Edges() []z0.Edge {
	return []z0.Edge{
		z0.To("firm", Firm{}).Immutable(),
		z0.To("invoice", Invoice{}),
		z0.To("line", Line{}).Optional(),
		z0.To("entry", Entry{}).Optional(),
		z0.To("partner", Firm{}).Optional().Ref("partner_credits"),
		z0.To("currency", Currency{}).Optional(),
	}
}

// Indexes of a credit: the reference is unique within a firm.
func (Credit) Indexes() []z0.Index { return []z0.Index{z0.Unique("firm", "ref")} }

// Partition puts a credit in the partition of its firm.
func (Credit) Partition() z0.Partition { return z0.PartitionBy("firm") }

// Receipt is the one receipt of an invoice: its partition is its own firm, and its unique is over one edge to a record of a partition (an
// invoice has one receipt, whatever the firm). That unique holds the partition only because a receipt names an invoice of its own firm.
type Receipt struct{ z0.Schema }

// Fields of a receipt.
func (Receipt) Fields() []z0.Field { return []z0.Field{z0.String("number").MaxLen(20)} }

// Edges of a receipt: its firm and its invoice, which never change.
func (Receipt) Edges() []z0.Edge {
	return []z0.Edge{z0.To("firm", Firm{}).Immutable(), z0.To("invoice", Invoice{}).Immutable()}
}

// Indexes of a receipt: an invoice has one.
func (Receipt) Indexes() []z0.Index { return []z0.Index{z0.Unique("invoice")} }

// Partition puts a receipt in the partition of its firm.
func (Receipt) Partition() z0.Partition { return z0.PartitionBy("firm") }

// PartitionSchemas are the schemas of the partitioning fixture.
func PartitionSchemas() []z0.Interface {
	return []z0.Interface{Firm{}, Person{}, Seat{}, Invoice{}, Currency{}, Line{}, Entry{}, Note{}, Mark{}, Region{}, Shipment{}, Credit{}, Receipt{}}
}

// PartitionOption is the partitioning of the fixture: Strict, a person enters a firm through a seat.
func PartitionOption() z0.Option {
	return z0.WithPartitioning(z0.Strict, z0.Entitled("seat", "user", "firm"))
}
