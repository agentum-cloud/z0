// Package relations declares the relations of docs/relations.md: a one-to-many edge, a join resource, and a rule that keeps a tenant's records together.
package relations

import (
	"context"

	"github.com/agentum-cloud/z0"
)

// ownerRule lets a signed-in actor read and change the records they created, and nobody else: these four resources are about edges,
// and this is the smallest real rule (Client and Job below carry a rule of their own).
func ownerRule(_ context.Context, _ z0.Reader, req z0.Request) (z0.Decision, error) {
	if req.Actor == "" {
		return z0.Deny(), nil
	}
	return z0.Allow(z0.Eq("created_by", req.Actor)), nil
}

// Policy of Customer, Order, Tag and OrderTag is ownerRule.
func (Customer) Policy() z0.Rule { return ownerRule }

// Policy of Order is ownerRule.
func (Order) Policy() z0.Rule { return ownerRule }

// Policy of Tag is ownerRule.
func (Tag) Policy() z0.Rule { return ownerRule }

// Policy of OrderTag is ownerRule.
func (OrderTag) Policy() z0.Rule { return ownerRule }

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

// Member is the companies of an actor. A real application reads them from a resource of its own, through the Reader.
var Member = map[string][]any{"ann": {"acme", "beta"}, "bob": {"beta"}}

// Client belongs to a company.
type Client struct{ z0.Schema }

// Fields lists the fields of a client. Its company is fixed at the create: the rule below checks the writes of the child only.
func (Client) Fields() []z0.Field {
	return []z0.Field{z0.Enum("company").Values("acme", "beta").Immutable().Filter()}
}

// Policy is the rule of Client: an actor sees the clients of their companies.
func (Client) Policy() z0.Rule { return sameCompany("", "") }

// Job belongs to a company and names a client.
type Job struct{ z0.Schema }

// Fields lists the fields of a job; the company is copied from the client by the writer, since a scope cannot cross an edge.
func (Job) Fields() []z0.Field { return []z0.Field{z0.Enum("company").Values("acme", "beta").Filter()} }

// Edges names the client of a job.
func (Job) Edges() []z0.Edge { return []z0.Edge{z0.To("client", Client{})} }

// Policy is the rule of Job.
func (Job) Policy() z0.Rule { return sameCompany("client", "client") }

// sameCompany lets an actor act on the records of their companies, and refuses a write whose edge names a record of
// another company: the actor may get both, so the scope alone would let them mix.
func sameCompany(edge, target string) z0.Rule {
	return func(_ context.Context, r z0.Reader, req z0.Request) (z0.Decision, error) {
		mine := Member[req.Actor]
		if len(mine) == 0 {
			return z0.Deny(), nil
		}
		if req.New != nil && edge != "" {
			id, _ := req.New[edge+"_id"].(string)
			t, ok, err := r.Get(target, id)
			if err != nil || !ok || t["company"] != req.New["company"] {
				return z0.Deny(), err
			}
		}
		return z0.Allow(z0.In("company", mine...)), nil
	}
}
