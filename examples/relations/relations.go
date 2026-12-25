// Package relations declares the relations of docs/relations.md: a one-to-many edge, a join resource, and the tables of policy/seed.json that keep a tenant's records together.
package relations

import "github.com/agentum-cloud/z0"

// Customer is named by orders.
type Customer struct{ z0.Schema }

// Fields lists the fields of a customer.
func (Customer) Fields() []z0.Field { return []z0.Field{z0.String("name").MaxLen(100).Filter()} }

// Order names its customer: the key customer_id is on the order, the customer gets the link back, orders.
type Order struct{ z0.Schema }

// Fields lists the fields of an order.
func (Order) Fields() []z0.Field { return []z0.Field{z0.String("number").MaxLen(50).Filter()} }

// Edges names the customer of an order.
func (Order) Edges() []z0.Edge { return []z0.Edge{z0.To("customer", Customer{})} }

// Tag labels orders.
type Tag struct{ z0.Schema }

// Fields lists the fields of a tag.
func (Tag) Fields() []z0.Field { return []z0.Field{z0.String("name").MaxLen(50).Filter()} }

// OrderTag is the join resource: an order has many tags and a tag many orders. It has no field; a field of it, a role say,
// is a property of the pair.
type OrderTag struct{ z0.Schema }

// Fields lists nothing: the pair is the record.
func (OrderTag) Fields() []z0.Field { return nil }

// Edges names the two ends of the pair.
func (OrderTag) Edges() []z0.Edge { return []z0.Edge{z0.To("order", Order{}), z0.To("tag", Tag{})} }

// Indexes lets a pair be linked once.
func (OrderTag) Indexes() []z0.Index { return []z0.Index{z0.Unique("order", "tag")} }

// Client belongs to a company.
type Client struct{ z0.Schema }

// Fields lists the fields of a client. Its company is fixed at the create: the table of the job checks the writes of the child only.
func (Client) Fields() []z0.Field {
	return []z0.Field{z0.Enum("company").Values("acme", "beta").Immutable().Filter()}
}

// Job belongs to a company and names a client.
type Job struct{ z0.Schema }

// Fields lists the fields of a job; the company is copied from the client by the writer, since a scope cannot cross an edge.
func (Job) Fields() []z0.Field { return []z0.Field{z0.Enum("company").Values("acme", "beta").Filter()} }

// Edges names the client of a job.
func (Job) Edges() []z0.Edge { return []z0.Edge{z0.To("client", Client{})} }
