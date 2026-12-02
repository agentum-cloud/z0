# Relations: declaring and using them

z0 has one relation mechanism, the edge `z0.To`, and documents the rest as recipes over it. The Go
block is `examples/relations/relations.go` and the transcripts are what `examples/relations/example_test.go` prints. Every
section runs there but the frozen record, which was run by hand and is not in the example.

```go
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
```

An edge is declared by the resource that holds the key ([schema.md](schema.md#edges)).

## One-to-many

`z0.To("customer", Customer{})` gives `Order` a column `customer_id uuid NOT NULL REFERENCES customers(id)` with an index. The order's
document links to its customer (`_links.customer`) and the customer's to its orders (`_links.orders`, which is
`/orders?customer_id=<id>`). `Optional()` lets the key be null, `Unique()` makes the edge one-to-one, `Immutable()` fixes it at the
create, `Ref("name")` names the back link (needed when two edges name one target).

## Reading across

One run of the example prints this (it covers the sections down to Deleting):

```text
GET /orders?customer_id=<ada>: 200 2 orders
GET /customers?id_in=<ada>,<nobody>: 200 1 customer
GET /orders/<a1>?expand=customer: 200 {"_embedded":{"customer":{"name":"Ada"}},"customer_id":"<ada>","number":"A-1"}
the same in plain JSON: 400 invalid_query
link <a1> and <rush>: 201
link them again: 409 unique_conflict
unlink: 204
batch of a customer and two orders: 200 3 created
the order before its customer: 400 unknown_reference
an order without a number: 400 invalid_batch
then GET of the customer in it: 404
101 operations: 400 invalid_batch
delete <ada> while orders name her: 409 referenced
delete the orders, then <ada>: 204
restore <a1> while <ada> is deleted: 400 unknown_reference
restore <ada>: 200 and her orders: 0
```

- **Link and filter.** Follow the link, or ask `/customers?id_in=a,b,...` for up to 200 ids: N targets cost 2 requests, not N+1.
- **`?expand=customer`**: one hop, on a list and on one record, in `application/vnd.z0+json` only (plain JSON answers 400
  `invalid_query`). The customer is read by the get scope of its own resource: one the actor cannot get is left out, with no
  error. At most 4 edges ([hypermedia.md](hypermedia.md#34-expand)).

## Many-to-many, and an edge with properties

`OrderTag` is a resource of two edges and `z0.Unique("order", "tag")`: link is `POST /order_tags`, unlink is `DELETE
/order_tags/{id}`, the same pair twice is 409 `unique_conflict`.
Give it a field (`z0.String("role")`) and the pair has a property: that is z0's property graph, a typed edge with properties
as a resource. There is no graph engine and no traversal beyond one hop.

## A parent with its children, in one request

`POST /batch` takes up to 100 operations in one transaction. Choose the UUID v4 of the parent yourself; later operations name it.
A child before its parent is 400 `unknown_reference`; a failing item is 400 `invalid_batch` and rolls everything back (`errors[].index`
says which); 101 operations are 400 `invalid_batch`.

## A part of a whole

An order and its lines are separate resources, so a write of a line leaves the order at its version: an approval that carries the
order's If-Match would pass after a line went from 900 to 1. `z0.To("order", Order{}).Part()` says the line is a part of the order:

- a create, update, patch, delete or restore of a line bumps the order's `version`, `updated_at` and `updated_by` in the same transaction
  and the same write path, so a stale If-Match of the order is 412 once any of its lines changed;
- the bump is once for each write, not for each request: a `/batch` of three lines of one order raises the order's version by three, and
  a line that moves to another order bumps both;
- it is a write of the order and nothing more: no hook and no rule of the order is run (the rule of the line decided), and no outbox message
  of the order is enqueued (the line's message says what was written; a consumer that wants the order reads it);
- a write that is refused, or rolled back with its batch, bumps nothing;
- there is no cascade: the order is not deleted with its lines (the key stays `ON DELETE NO ACTION`, and a delete of an order that live
  lines name is 409 `referenced`). An opt-in cascade is for later;
- the chain is followed: an order, its lines and the options of a line are a chain of `Part()` edges, and a write of an option bumps the line and the order, each once for the write (a record that two edges name, or that a cycle of resources comes back to, is bumped once, and the record written is not bumped by its own write). The Lean law `part_bumps_parent` is proved for one level, so the promise for a chain is that same bump at each level, held by tests, not by the proof.

The order is a hot row: every writer of one of its lines updates it, and under SERIALIZABLE two concurrent writers of lines of one order
conflict and one is run again. The retry of the store absorbs it (a write fails with 503 only after its time budget). When lines of one order are
written by many clients at once, measure it with `go test -run TestConcurrentLineWritersOfOneFolio -v`.

A part is a resource with its own rule, and a client who may write lines but only read the order can bump the order without limit (every If-Match of the order goes stale) and enters its writers: the rule of the part should ask for the right to write the whole too.

An order that also keeps its writers (`Writers() bool`, [schema.md](schema.md#writers)) records the actor of each line write in the same UPDATE.

## Deleting

A record that a live record names cannot be deleted: 409 `referenced` (restrict). There is no cascade yet (`OnDelete` is planned).
Delete the children, then the parent; a parent with more than 100 dependants cannot go in one atomic call, so delete the children in
batches first. A restore of the parent does not restore the children, and restoring a child whose parent is deleted is 400
`unknown_reference`. The count of a delete sees records the actor cannot (an accepted disclosure, [policy.md](policy.md)).

## The frozen record

When the target of a record's edge leaves the actor's scope, every PATCH of that record (of any field, even `{}`) and every PUT is
400 `unknown_reference`, because a write re-checks each edge: the actor must be able to get the target. GET and DELETE work. A
rule that also compares the edge, like the one below, answers 403 instead. To change the record, bring the target back into
the scope, or write as an actor who has it.

## Tenancy through an edge

A scope cannot cross an edge yet, so the tenant is a field copied onto every record, and the
rule of the child compares it with the record its edge names. The scope alone is not enough for an actor of several companies:
both records are theirs, but a job of one company could name a client of the other. `Job` and `sameCompany` above. The rule checks
only the write of the child, so the tenant of the parent must be `Immutable()`: else a client moved to another company freezes the jobs that name it.

```text
ann, a job of acme for a client of acme: 201
ann, a job of acme for a client of beta: 403 forbidden
bob, a job of beta for a client of beta: 201
bob, a job of beta for a client of acme: 403
bob lists the jobs: 1
ann moves the client of acme to beta: 400 invalid_record
```

The `Enum` keeps the example short, but each new tenant is then a code change and a migration. When tenants are data, make the company a
resource, give each record an edge `z0.To("company", Company{}).Immutable()` and scope on `company_id` with `z0.In("company_id", ids...)`.
An `In` takes at most 200 ids: a user of more than 200 companies does not fit one scope, so let your middleware set one company for each request.

## What z0 does not do, on purpose

- **Nested routes** (`/customers/{id}/orders`): follow the link; a client that follows links never builds a URL, and a second URL space is one more thing to keep stable and to guard.
- **A hidden join table, `Through`**: it would hide a resource with no id, rule, version or event; the join resource is that, visible.
- **Graph traversal**: one hop (`expand`, a filter) is a mechanism; a path language is a product.
- **`fetch_from`** (copying a target's field into the record): the copy goes stale; `expand` reads it fresh.
- **Dynamic Link** (an edge whose target resource is a field): the target is not known to the schema, so the key, the check and the policy cannot be.
