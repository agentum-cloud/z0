# AGENTS.md: writing an application on z0

For an AI agent, at the version in the app's `go.mod`; the links are files beside it, in the directory
`go list -m -f '{{.Dir}}' github.com/agentum-cloud/z0` prints. `go doc -all github.com/agentum-cloud/z0` lists every name.
[One small app](docs/start.md) shows every part.

z0 serves the API, OpenAPI, hypermedia, `/mcp` and `/_explorer` from the declarations: write no handler, SQL or role check.

## Add a resource

1. **Declare it**, one file in `z0/schema/`:

```go
package schema

import "github.com/agentum-cloud/z0"

type Payment struct{ z0.Schema }

func (Payment) Fields() []z0.Field {
	return []z0.Field{
		z0.Decimal("amount", 10, 2).Check(`{"field": "amount", "gt": 0}`), // Min(0) would take 0
		z0.Enum("status").Values("received", "refunded").Default("received").Strict().Filter(),
		z0.Text("refund_reason").Optional(),
	}
}

func (Payment) Edges() []z0.Edge { return []z0.Edge{z0.To("invoice", Invoice{}).Immutable()} }

func (Payment) Actions() []z0.Action {
	return []z0.Action{z0.Act("refund").Sets("status", "refunded").From("received").Input("refund_reason").HighImpact()}
}

func (Payment) Writers() bool { return true } // keeps who wrote it, for a rule to ask
```

   What people add to and take from (points, stock, money) is no field: [keep its moves](docs/balances.md).
   Declare no `owner`: z0 writes who made a record in `created_by`.

2. **`go generate ./...`** lists it. Forgotten, the resource is silently not served. In CI: `go tool z0 generate -check ./z0/schema`.
3. **`go run . migrate diff NAME`** writes the SQL. z0 never runs it: apply each file with the team's tool. It needs `Z0_DEV_DATABASE_URL`, an empty
   scratch database, never `DATABASE_URL`. In an app of `z0 init`, run the commands of its `README.md`, `./z0/trail` too. Then `go run . migrate lint` and `go run . migrate check`. A rename loses the data ([migrations](docs/schema.md#5-migrations-and-the-check-at-start)).
4. **Write its rule, a permission table, and prove it by a test**, refusals too: `rules` in [the test](#test) has one.
5. **Save the rule, say what it says, and stop.** Until a person puts it in force every request is a 403, `no rule is in force`.
   On the running app, over `/mcp` ([how](docs/start.md#6-let-an-ai-agent-in); `run`, control `create`), or over the API with
   [a key of the kind `agent`](docs/identity.md#making-a-key). Ask the person for it, never for a password:
   - `POST /decisions` `{"name": "who-may-use-payments", "resource": "payment"}`, when `GET /decisions?resource=payment` has none;
   - `POST /decision_versions` `{"decision_id": "<id>", "table": <the table>}`. A 422 names each fault;
   - the same for a rule of another resource that has to change: who may read an invoice;
   - tell the person in everyday words who may do what, and that they read it under **Rules** and press **Put in force**. Do not activate it.

## Who may do what is rows, never Go

- There are no roles. A deny row wins, and fires on an unknown value too; what no row allows is refused ([policy](docs/policy.md)).
- **The rules are data in the app, in no file.** To change one, save a whole new version and stop, as above. Never use SQL.
- **What an agent puts in force waits for a person's yes**, where the sign-in tells a person: else a 403 `a-person-confirms`. Asked to do it, make
  [an approval request](docs/policy-reference.md#approvals), and activate with `Approval-Request: <id>`.
- **Never name another owner to get past a refusal.** It shuts the owner out, drops the rows they added
  to core's tables, and cannot be undone.
- **A module brings its own tables**, in force at once: [sign-in](docs/identity.md#install), mail, audit, settings, z0 UI.
- **Name the operations in each row**: one that names none opens the next action too.
- **A rule about the record an edge names** counts it in an input ([aggregates](docs/policy-reference.md#the-record-in-an-aggregate)). By the rule
  of the test ann may record a payment of her own invoice. These two members refuse that; whoever may pay needs a row to read the invoice:

```json
{"inputs": [{"name": "mine", "value": {"count": {"resource": "invoice", "where": {"all": [
  {"field": "id", "eq": {"ref": "$record.invoice_id"}}, {"field": "created_by", "eq": {"ref": "$actor.id"}}]}}}}],
 "rows": [{"key": "not-my-invoice", "then": {"effect": "deny"}, "when": {"all": [
   {"field": "$request.action", "in": ["create", "update", "patch"]}, {"field": "$input.mine", "gte": 1}]}}]}
```

- **"Not whoever wrote it"** is a row too, with `Writers()` on the resource. The first row refuses a refund to whoever wrote the payment, their
  agent included ([writers](docs/policy-reference.md#separation-of-duties-the-writers-of-a-record)). Whoever may refund
  needs a row to `get` and `refund`, like the second. With `patch` in it, [one row more](docs/policy.md#what-a-row-may-say):

```json
{"rows": [{"key": "not-your-own", "then": {"effect": "deny"}, "when": {"all": [{"field": "$request.action", "eq": "refund"},
  {"field": "$request.writers", "intersects": {"set": [{"ref": "$actor.id"}, {"ref": "$actor.via"}]}}]}},
 {"key": "refunds", "then": {"effect": "allow"}, "when": {"all": [
   {"field": "$actor.id", "eq": "bob"}, {"field": "$request.action", "in": ["get", "refund"]}]}}]}
```

- `$request.kind` tells a `person` from an `agent` or a `service`. "Only a person" is a deny row with `ne` `"person"`.
  An AI with a person's token on the API passes for them ([auth](docs/auth.md)).
- A 403 names the deny `row` that fired: change the request or the table, not the code.

## Steps, edges, effects

- A step of a record is a declared action. `refund` is `POST /payments/{id}/refund`, with its own scope (`payments:refund`), and rows read it
  in `$request.action`. A PATCH that makes the same step *is* that action. `Strict()` leaves no other way
  ([actions](docs/schema.md#actions)).
- `HighImpact()` marks what pays, deletes or sends outside, so a client asks its person first. It refuses nothing.
- An edge `invoice` makes the field `invoice_id`: do not declare it. A body that names a record the caller cannot get is a 400
  `unknown_reference`.
- A check no row can say is a [Hook](docs/schema.md#hooks). It may run twice: no mail, no HTTP call. Those go in a
  handler of `z0.WithPlugin`, run after the commit, at least once ([outbox](docs/outbox.md)).

## What a client meets

- A write to a record needs `If-Match` with the `ETag` it read: 428 without, 412 when stale. Never fill it in on the
  server. To retry safely, send an `Idempotency-Key`.
- A record the caller may not see is a 404. The next page is in the `Link` header.
- With `Accept: application/vnd.z0+json`, a record lists its `_controls`, those the user may use now: build no URL
  ([hypermedia](docs/hypermedia.md#6-controls)). `GET /catalogue.json` lists every operation.

## When it does not start

- *does not match the declarations*: apply the migration.
- *let a request with no user in*: add a sign-in ([auth](docs/auth.md)).

## Test

`Z0_TEST_PG` names a PostgreSQL 18 whose user may create databases (in `.env` after `z0 init`). `z0.WithActor` sets no kind: to test a row on
`$request.kind`, give `z0.WithAuth` a verifier of the test. `z0.WithSeed` puts rules in force for a test. In package `main`:

```go
package main

import (
	"net/http/httptest"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"

	"example.com/shop/z0/schema"
	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/pgtest"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestMain(m *testing.M) { os.Exit(pgtest.Run(m)) }

const rules = `[{"name": "i", "resource": "invoice", "table": {
  "hit": "PRIORITY", "outputs": [{"name": "effect", "values": ["deny", "allow"]}],
  "rows": [{"key": "test", "then": {"effect": "allow"}, "when": {"field": "$request.action", "in": ["create", "get"]}}]}},
 {"name": "p", "resource": "payment", "table": {
  "hit": "PRIORITY", "outputs": [{"name": "effect", "values": ["deny", "allow"]}], "default": {"effect": "deny"},
  "rows": [
    {"key": "refunded-stays", "then": {"effect": "deny"}, "when": {"all": [
      {"field": "$request.action", "in": ["update", "patch", "delete"]}, {"field": "$old.status", "eq": "refunded"}]}},
    {"key": "own", "then": {"effect": "allow"}, "when": {"all": [
      {"field": "$request.action", "in": ["get", "list", "create", "patch", "delete", "refund"]},
      {"field": "created_by", "eq": {"ref": "$actor.id"}}]}}]}}]`

func TestRefund(t *testing.T) {
	var tables []string
	files, _ := filepath.Glob("z0/migrations/*.sql")
	for _, f := range files {
		sql, _ := os.ReadFile(f)
		tables = append(tables, string(sql))
	}
	pool, err := pgxpool.New(t.Context(), pgtest.FromDDL(t, tables...))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	app, err := z0.New(schema.All, z0.WithSeed([]byte(rules)), z0.WithPool(pool))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	do := func(want int, actor, method, url, etag, body string) (location, newTag string) {
		t.Helper()
		r := httptest.NewRequest(method, url, strings.NewReader(body))
		r.Host = "localhost"
		r.Header.Set("Content-Type", "application/json")
		if etag != "" {
			r.Header.Set("If-Match", etag)
		}
		w := httptest.NewRecorder()
		app.ServeHTTP(w, r.WithContext(z0.WithActor(r.Context(), actor)))
		if w.Code != want {
			t.Fatalf("%s %s as %s: %d, want %d: %s", method, url, actor, w.Code, want, w.Body)
		}
		return w.Header().Get("Location"), w.Header().Get("ETag")
	}
	invoice, _ := do(201, "ann", "POST", "/invoices", "", `{"customer":"Ada","issued":"2026-01-02","amount":"10.00"}`)
	payment, etag := do(201, "ann", "POST", "/payments", "", `{"amount":"10.00","invoice_id":"`+path.Base(invoice)+`"}`)
	do(404, "bob", "GET", payment, "", "")
	do(428, "ann", "POST", payment+"/refund", "", `{}`)
	_, etag = do(200, "ann", "POST", payment+"/refund", etag, `{}`)
	do(403, "ann", "DELETE", payment, etag, "") // the row refunded-stays
}
```
