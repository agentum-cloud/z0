// Package schema declares the resources of the orders application.
package schema

import "github.com/agentum-cloud/z0"

// Order is one order of a customer.
type Order struct {
	z0.Schema
	Owned
}

// Fields lists the fields of an order.
func (Order) Fields() []z0.Field {
	return []z0.Field{
		z0.String("number").MaxLen(100).Unique().Filter(),
		z0.Enum("status").Values("new", "paid", "shipped").Default("new").Optional().Filter(),
		z0.Int("total").Min(0).Optional().Filter(),
		z0.Bool("paid").Optional().Filter(),
		z0.Time("placed_at").Optional().Filter(),
		z0.Email("contact").Optional(),
		z0.Phone("phone").Optional(),
		z0.URL("website").Optional(),
		z0.Domain("domain").Optional(),
	}
}

// Edges lists what an order names: its customer, which must be live when the order is written.
func (Order) Edges() []z0.Edge { return []z0.Edge{z0.To("customer", Customer{})} }
