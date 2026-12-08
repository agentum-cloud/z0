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

// The partitioning fixture: firms share one app. A person enters a firm through a seat; every resource that is not Global belongs to a
// firm by the edge firm that z0 adds to it; a currency belongs to none.

// Firm is the root of the partitioning: it declares nothing, its records are partitioned by their own id.
type Firm struct{ z0.Schema }

// Fields of a firm.
func (Firm) Fields() []z0.Field { return []z0.Field{z0.String("name").MaxLen(40)} }

// Person is a user: Global.
type Person struct{ z0.Schema }

// Fields of a person.
func (Person) Fields() []z0.Field { return []z0.Field{z0.String("name").MaxLen(40)} }

// Global makes a person Global.
func (Person) Global() bool { return true }

// Seat says a person may enter a firm: the entitlement. Global, one for a person and a firm.
type Seat struct{ z0.Schema }

// Fields of a seat.
func (Seat) Fields() []z0.Field { return []z0.Field{z0.String("title").MaxLen(40).Optional()} }

// Edges of a seat.
// The sponsor is another person the seat names: no seat of its own, and the first unique over the firm is theirs, declared before the
// unique of the user and the firm, so a list of partitions that guessed the user from the uniques would read the sponsors.
func (Seat) Edges() []z0.Edge {
	return []z0.Edge{z0.To("user", Person{}), z0.To("firm", Firm{}), z0.To("sponsor", Person{}).Optional().Ref("sponsored_seats")}
}

// Indexes of a seat: one for a sponsor and a firm, then one for a person and a firm.
func (Seat) Indexes() []z0.Index {
	return []z0.Index{z0.Unique("firm", "sponsor"), z0.Unique("user", "firm")}
}

// Global makes a seat Global.
func (Seat) Global() bool { return true }

// Hook of a seat: a seat titled "grant-writes" writes an invoice of its firm through the Writer when it is created, and one titled
// "revoke-writes" does when it is deleted: the write is judged as the actor of the seat's own write, after the seat is stored.
func (Seat) Hook() z0.Hook {
	return func(ctx context.Context, req z0.Request, rec map[string]any) error {
		if (rec["title"] != "grant-writes" || req.Op != z0.OpCreate) && (rec["title"] != "revoke-writes" || req.Op != z0.OpDelete) {
			return nil
		}
		firm, _ := rec["firm_id"].(string)
		_, err := z0.WriterFrom(ctx).Create("invoice", map[string]any{"total": 5, "firm_id": firm})
		return err
	}
}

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

// Currency is shared by every firm.
type Currency struct{ z0.Schema }

// Fields of a currency.
func (Currency) Fields() []z0.Field { return []z0.Field{z0.String("code").MaxLen(3)} }

// Global makes a currency Global.
func (Currency) Global() bool { return true }

// Line is a line of an invoice: its firm is the one z0 adds, like any other.
type Line struct{ z0.Schema }

// Fields of a line.
func (Line) Fields() []z0.Field { return []z0.Field{z0.String("text").MaxLen(40)} }

// Edges of a line: its invoice, which never changes.
func (Line) Edges() []z0.Edge { return []z0.Edge{z0.To("invoice", Invoice{}).Immutable()} }

// Entry is an entry of a line.
type Entry struct{ z0.Schema }

// Fields of an entry.
func (Entry) Fields() []z0.Field { return []z0.Field{z0.String("text").MaxLen(40)} }

// Edges of an entry: its line, which never changes.
func (Entry) Edges() []z0.Edge { return []z0.Edge{z0.To("line", Line{}).Immutable()} }

// Note is a note of an entry.
type Note struct{ z0.Schema }

// Fields of a note.
func (Note) Fields() []z0.Field { return []z0.Field{z0.String("text").MaxLen(40)} }

// Edges of a note: its entry, which never changes.
func (Note) Edges() []z0.Edge { return []z0.Edge{z0.To("entry", Entry{}).Immutable()} }

// Mark is a mark of a note: four levels under the invoice.
type Mark struct{ z0.Schema }

// Fields of a mark.
func (Mark) Fields() []z0.Field { return []z0.Field{z0.String("text").MaxLen(40)} }

// Edges of a mark: its note, which never changes.
func (Mark) Edges() []z0.Edge { return []z0.Edge{z0.To("note", Note{}).Immutable()} }

// Region is a Global resource that names its firm.
type Region struct{ z0.Schema }

// Fields of a region.
func (Region) Fields() []z0.Field { return []z0.Field{z0.String("name").MaxLen(40)} }

// Edges of a region: its firm (the root), which never changes.
func (Region) Edges() []z0.Edge { return []z0.Edge{z0.To("firm", Firm{}).Immutable()} }

// Global makes a region Global.
func (Region) Global() bool { return true }

// Shipment is shipped from a region, a Global resource; its firm is its own column.
type Shipment struct{ z0.Schema }

// Fields of a shipment.
func (Shipment) Fields() []z0.Field { return []z0.Field{z0.String("text").MaxLen(40)} }

// Edges of a shipment: its region, which never changes.
func (Shipment) Edges() []z0.Edge { return []z0.Edge{z0.To("region", Region{}).Immutable()} }

// Credit is a credit note of a firm. Its other edges are required to an invoice, optional to a line and to an entry, to a partner firm
// (the root: an intercompany credit) and to a currency. Its reference is unique within a firm: z0 puts the firm first in the unique.
type Credit struct{ z0.Schema }

// Fields of a credit.
func (Credit) Fields() []z0.Field { return []z0.Field{z0.String("ref").MaxLen(20).Unique()} }

// Edges of a credit: the others may change.
func (Credit) Edges() []z0.Edge {
	return []z0.Edge{
		z0.To("invoice", Invoice{}),
		z0.To("line", Line{}).Optional(),
		z0.To("entry", Entry{}).Optional(),
		z0.To("partner", Firm{}).Optional().Ref("partner_credits"),
		z0.To("currency", Currency{}).Optional(),
	}
}

// Receipt is the one receipt of an invoice of its firm: its unique is over one edge to a record of a partition, and holds the firm first.
type Receipt struct{ z0.Schema }

// Fields of a receipt.
func (Receipt) Fields() []z0.Field { return []z0.Field{z0.String("number").MaxLen(20)} }

// Edges of a receipt: its invoice, which never changes.
func (Receipt) Edges() []z0.Edge { return []z0.Edge{z0.To("invoice", Invoice{}).Immutable()} }

// Indexes of a receipt: an invoice has one.
func (Receipt) Indexes() []z0.Index { return []z0.Index{z0.Unique("invoice")} }

// Memo is a record that is never stored (no table, no route): a module asks z0.Allowed about one. It says nothing, so it is partitioned, and
// the record handed to Allowed holds the text field firm_id that z0 adds.
type Memo struct{ z0.Schema }

// Fields of a memo.
func (Memo) Fields() []z0.Field { return []z0.Field{z0.String("text").MaxLen(40)} }

// Unstored makes a memo a record that is asked about and never stored.
func (Memo) Unstored() bool { return true }

// Node is a node of a tree of a firm: its parent is another node, so the edge is a self edge, and it may change.
type Node struct{ z0.Schema }

// Fields of a node.
func (Node) Fields() []z0.Field { return []z0.Field{z0.String("name").MaxLen(40)} }

// Edges of a node: its parent, a node.
func (Node) Edges() []z0.Edge { return []z0.Edge{z0.To("parent", Node{}).Optional().Ref("children")} }

// PartitionSchemas are the schemas of the partitioning fixture.
func PartitionSchemas() []z0.Interface {
	return []z0.Interface{Firm{}, Person{}, Seat{}, Invoice{}, Currency{}, Line{}, Entry{}, Note{}, Mark{}, Region{}, Shipment{}, Credit{}, Receipt{}, Memo{}, Node{}}
}

// PartitionOption is the partitioning of the fixture: a person enters a firm through a seat.
func PartitionOption() z0.Option {
	return z0.WithPartitioning(z0.Entitled("seat", "user", "firm"))
}
