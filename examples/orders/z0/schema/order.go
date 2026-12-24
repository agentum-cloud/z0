// Package schema declares the resources of the orders application.
package schema

import "github.com/agentum-cloud/z0"

// Order is one order of a customer.
type Order struct {
	z0.Schema
}

// Fields lists the fields of an order.
func (Order) Fields() []z0.Field {
	return []z0.Field{
		z0.String("number").MaxLen(100).Unique().Title().Filter().Search(),
		z0.Enum("status").Values("new", "paid", "shipped", "cancelled", "returned").Default("new").Strict().Filter(),
		z0.Int("total").Min(0).Optional().Filter(),
		z0.Time("placed_at").Optional().Filter(),
		z0.Email("contact").Optional(),
		z0.Phone("phone").Optional(),
		z0.URL("website").Optional(),
		z0.Domain("domain").Optional(),
		z0.Text("note").Optional().MaxLen(2000),
		z0.Text("return_reason").Optional().MaxLen(2000).Strict().Comment("What was wrong, in the words of the customer."),
	}
}

// Edges lists what an order names: its customer, which must be live when the order is written.
func (Order) Edges() []z0.Edge { return []z0.Edge{z0.To("customer", Customer{})} }

// Actions lists the steps of an order, the only ways its Strict status changes: pay moves a new order to paid (POST /orders/{id}/pay, or
// a PATCH that makes the same step), ship a paid one to shipped. An order starts new. cancel ends a new order, and no action leads back:
// HighImpact makes every client ask the person first. return takes back a shipped one, and is the one thing that writes return_reason: it is
// Strict, and the Input of this action.
func (Order) Actions() []z0.Action {
	return []z0.Action{
		z0.Act("pay").Sets("status", "paid").From("new"),
		z0.Act("ship").Sets("status", "shipped").From("paid"),
		z0.Act("cancel").Sets("status", "cancelled").From("new").HighImpact(),
		z0.Act("return").Sets("status", "returned").From("shipped").Input("return_reason"),
	}
}

// Writers keeps who wrote an order, and the agent each acted through, so a row of the policy can read them ($request.writers).
func (Order) Writers() bool { return true }
