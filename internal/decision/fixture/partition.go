// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package fixture

import "github.com/agentum-cloud/z0"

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

// Fields of an invoice.
func (Invoice) Fields() []z0.Field { return []z0.Field{z0.Int("total")} }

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

// PartitionSchemas are the schemas of the partitioning fixture.
func PartitionSchemas() []z0.Interface {
	return []z0.Interface{Firm{}, Person{}, Seat{}, Invoice{}, Currency{}}
}

// PartitionOption is the partitioning of the fixture: Strict, a person enters a firm through a seat.
func PartitionOption() z0.Option {
	return z0.WithPartitioning(z0.Strict, z0.Entitled("seat", "user", "firm"))
}
