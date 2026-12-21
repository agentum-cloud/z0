# Relations: declaring and using them

z0 has one relation mechanism, the edge `z0.To`, and documents the rest as recipes over it. The Go
block is `examples/relations/relations.go` and the transcripts are what `examples/relations/example_test.go` prints, against a PostgreSQL (the policy is
`policy/seed.json`: see its README). Every section runs there but "A target that leaves the scope", which the tests of core run (`TestAKeptReferenceIsNotJudgedAndANamedOneIsUnknownWhateverItsState`).

```go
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
- it is a write of the order and nothing more: no hook and no table of the order is run (the table of the line decided), and no outbox message
  of the order is enqueued (the line's message says what was written; a consumer that wants the order reads it);
- a write that is refused, or rolled back with its batch, bumps nothing;
- `Part()` is no cascade: the order is not deleted with its lines (the key stays `ON DELETE NO ACTION`, and a delete of an order that live
  lines name is 409 `referenced`), unless the edge also says `Cascade()` (see "Deleting");
- the chain is followed: an order, its lines and the options of a line are a chain of `Part()` edges, and a write of an option bumps the line and the order, each once for the write (a record that two edges name, or that a cycle of resources comes back to, is bumped once, and the record written is not bumped by its own write). The Lean law `part_bumps_parent` is proved for one level, so the promise for a chain is that same bump at each level, held by tests, not by the proof.

The order is a hot row: every writer of one of its lines updates it, and under SERIALIZABLE two concurrent writers of lines of one order
conflict and one is run again. The retry of the store absorbs it (a write fails with 503 only after its time budget). When lines of one order are
written by many clients at once, measure it with `go test -run TestConcurrentLineWritersOfOneFolio -v`.

A part is a resource with its own table, and a client who may write lines but only read the order can bump the order without limit (every If-Match of the order goes stale) and enters its writers: the table of the part should ask for the right to write the whole too.

An order that also keeps its writers (`Writers() bool`, [schema.md](schema.md#writers)) records the actor of each line write in the same UPDATE.

## Deleting

A record that a live record names cannot be deleted: 409 `referenced` (restrict, the default): delete the children, then the parent; a parent with more than 100 dependants cannot go in one atomic call, so
delete the children in batches first. An
edge declared `z0.To(...).Cascade()` deletes the children with the parent instead, each by its own delete, in the parent's transaction
([schema.md](schema.md), "Edges"). The children of an edge have no cap on their number, so one request's cascade is bounded by its depth (more
than 4 levels is 409 `referenced`) and by its time: the request's 30-second deadline cancels the statement, and a cascade that runs past it
fails whole and deletes nothing. A restore of the parent does not restore the children, and restoring a child whose parent is deleted is 400
`unknown_reference`. The count of a delete sees records the actor cannot (an accepted disclosure, [policy-reference.md](policy-reference.md#what-a-policy-does-not-do)).

## A target that leaves the scope

When the target of a record's edge leaves the actor's scope, a PATCH of another field and an action on the record still commit: a write
judges only the edges it names ([schema.md](schema.md), "Edges"), and an edge it keeps is live while the record names it, since the target
cannot be deleted meanwhile. The record keeps the target; the answer reads nothing of it. A write that names the edge (a PUT, which sends
every field; a PATCH that sends the target again or a new one), a Hook that moves it, and a restore of the record are judged, and a target
the actor cannot get answers 400 `unknown_reference` at the field, hidden, deleted or absent alike. To name it again, bring the target back
into the scope, or write as an actor who has it.

## Tenancy through an edge

A scope cannot cross an edge yet, so the tenant is a field copied onto every record, and the
table of the child compares it with the record its edge names. The scope alone is not enough for an actor of several companies:
both records are theirs, but a job of one company could name a client of the other. The `job-company` table of `policy/seed.json` counts the
client the job names if it is of the job's own company, and ann's row asks for one:

```json
"inputs": [{"name": "client", "value": {"count": {"resource": "client", "where": {"all": [
  {"field": "id", "eq": {"ref": "$record.client_id"}}, {"field": "company", "eq": {"ref": "$record.company"}}]}}}}],
"rows": [{"key": "ann-write", "then": {"effect": "allow"}, "when": {"all": [
  {"field": "$request.action", "in": ["create", "update", "patch"]}, {"field": "$actor.id", "eq": "ann"},
  {"field": "$input.client", "gte": 1}, {"field": "company", "in": ["acme", "beta"]}]}}]
```

([policy-reference.md](policy-reference.md#the-record-in-an-aggregate), "The record in an aggregate"). The table checks
only the write of the child, so the tenant of the parent must be `Immutable()`: else a client moved to another company freezes the jobs that name it.
An action whose `Input` names the tenant still moves the record ([schema.md](schema.md#actions)): its own row of the table judges that move,
so give such an action only to whom may move records between companies, or declare none.

```text
ann, a job of acme for a client of acme: 201
ann, a job of acme for a client of beta: 403 forbidden
bob, a job of beta for a client of beta: 201
bob, a job of beta for a client of acme: 403
bob lists the jobs: 1
ann moves the client of acme to beta: 400 invalid_record
```

The `Enum` keeps the example short, but each new tenant is then a code change and a migration. When tenants are data, make the company a
resource, give each record an edge `z0.To("company", Company{}).Immutable()` and give its table a row on `company_id` (`in` a list of ids);
an action that names the edge in its `Input` moves the record to another company, judged by that action's row, as above.
An `in` takes at most 200 values: a user of more than 200 companies does not fit one row, so let your middleware set one company for each request.

## What z0 does not do, on purpose

- **Nested routes** (`/customers/{id}/orders`): follow the link; a client that follows links never builds a URL, and a second URL space is one more thing to keep stable and to guard.
- **A hidden join table, `Through`**: it would hide a resource with no id, rule, version or event; the join resource is that, visible.
- **Graph traversal**: one hop (`expand`, a filter) is a mechanism; a path language is a product.
- **`fetch_from`** (copying a target's field into the record): the copy goes stale; `expand` reads it fresh.
- **Dynamic Link** (an edge whose target resource is a field): the target is not known to the schema, so the key, the check and the policy cannot be.
