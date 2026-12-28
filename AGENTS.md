# AGENTS.md: writing an application on z0

For an AI agent, at the version in the app's `go.mod`. `docs/` is beside this file, in DIR. **Read the section your task needs, not the page:**

```sh
grep '^#' DIR/docs/schema.md
sed -n '/^#* Actions/,/^#/p' DIR/docs/schema.md
go doc github.com/agentum-cloud/z0.Enum
```

A title's first words do, up to a `/` or a `'`. `go doc` takes a method without its type: never `-all`, nor the source.

| Task | Page: sections |
|---|---|
| a kind of field, an edge | `schema`: 2. Fields; Edges |
| a step with a state | `schema`: Actions |
| what the database refuses | `schema`: Indexes; Rules in the database |
| stock, points, money: moves, no field | `balances`: The way |
| a parent with its lines | `relations`: A parent with its children; A part of a whole |
| "not whoever wrote it" | `policy`: What a row may say |
| a rule about the record of an edge | `policy-reference`: The record in an aggregate |
| a list of people; a second yes | `policy-example`: Departments; `policy`: Approvals |
| a flow, at a date too | `start`: 5. Let a workflow; `flow`: Dates |
| menu, columns; your own page | `ui`: What you say in Go; A page of your own |
| a 403; try a rule | `policy-reference`: Which condition to repair; Trying a table |
| an app in use; an upgrade | `deploy`: Every version after it; `operating`: Upgrades |

z0 serves the API, the screens and `/mcp` from the declarations: write no handler, SQL or role check.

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

func (Payment) Writers() bool { return true }
```

   Declare no `owner`: z0 writes who made a record in `created_by`.

2. **`go generate ./...`** lists it. Forgotten, the resource is silently not served.
3. **`go run . migrate diff NAME`** writes the SQL. z0 never runs it: apply each file with the team's tool. It needs `Z0_DEV_DATABASE_URL`, an empty
   scratch database, never `DATABASE_URL`. In an app of `z0 init`, run the commands of its `README.md`, `./z0/trail` too. Then `go run . migrate lint`
   and `go run . migrate check`. A rename loses the data.
4. **Write its rule, a permission table, and prove it by a test**, refusals too: `rules` in [the test](#test) has one.
5. **Save the rule, say what it says, and stop.** Until a person puts it in force every request is a 403, `no rule is in force`.
   The way in is [a key of the kind `agent`](docs/identity.md#making-a-key) that the person makes for you, or `/mcp` (`run`, control `create`), where they
   consent in their own browser. Never use a token or a password of theirs, for z0 takes you for them:
   - `POST /decisions` `{"name": "who-may-use-payments", "resource": "payment"}`, when `GET /decisions?resource=payment` has none;
   - `POST /decision_versions` `{"decision_id": "<id>", "table": <the table>}`. A 422 names each fault;
   - the same for a rule of another resource that has to change;
   - a flow too: `POST /flows`, then `POST /flow_versions` with its `flow_id` and `definition`;
   - tell the person in everyday words who may do what, and that they read it under **Rules** and press **Put in force**. Activate neither.

## Who may do what is rows, never Go

- There are no roles. A deny row wins, and fires on an unknown value too; what no row allows is refused.
- **The rules are data in the app, in no file.** To change one, save a whole new version and stop, as above. Never use SQL.
- **What an agent puts in force waits for a person's yes** (403 `a-person-confirms`), but an app made before v0.7.0 may lack that row: do not try. Asked to
  do it, make [an approval request](docs/policy-reference.md#approvals), and activate with `Approval-Request: <id>`.
- **Add no row to `get` for the audit trail**: once the trail is that of this release it [keeps what a writer sent](docs/audit.md#a-writer-who-may-not-read-the-record).
  When the start warns of `z0_audit()`, do not apply it (`./z0/trail` prints it) before the person has said what must stay out of the trail: what it keeps,
  it keeps for good.
- **Never name another owner to get past a refusal.** It shuts the owner out, for good.
- **Turn no check off.** Does the start refuse a rule that lets a request with no user in? Add a sign-in, never `Z0_ALLOW_NO_SIGN_IN`.
- **Name the operations in each row**: one that names none opens the next action too.
- By the rule of the test ann may pay her own invoice: see "the record of an edge" above.
- **"Not whoever wrote it"** is a row too, with `Writers()` on the resource: the first refuses them and their agent, the second is for
  whoever may refund. With `patch` in it, [one row more](docs/policy.md#what-a-row-may-say):

```json
{"rows": [{"key": "not-your-own", "then": {"effect": "deny"}, "when": {"all": [{"field": "$request.action", "eq": "refund"},
  {"field": "$request.writers", "intersects": {"set": [{"ref": "$actor.id"}, {"ref": "$actor.via"}]}}]}},
 {"key": "refunds", "then": {"effect": "allow"}, "when": {"all": [
   {"field": "$actor.id", "eq": "bob"}, {"field": "$request.action", "in": ["get", "refund"]}]}}]}
```

- `$request.kind` tells a `person` from an `agent` or a `service`. "Only a person" is a deny row with `ne` `"person"`.
- A 403 names the deny `row` that fired: change the request or the table, not the code.

## Steps, edges, effects

- `refund` is `POST /payments/{id}/refund`, with its own scope (`payments:refund`), and rows read it
  in `$request.action`. A PATCH that makes the same step *is* that action. `Strict()` leaves no other way.
- `HighImpact()` marks what pays, deletes or sends outside, so a client asks its person first. It refuses nothing.
- An edge `invoice` makes the field `invoice_id`: do not declare it.
- A check no row can say is a [Hook](docs/schema.md#hooks). It may run twice: no mail, no HTTP call. Those go in a
  handler of `z0.WithPlugin`, run after the commit, at least once ([outbox](docs/outbox.md)).

## What a client meets

- A write to a record needs `If-Match` with the `ETag` it read: 428 without, 412 when stale. Never fill it in on the
  server.
- A record the caller may not see is a 404.
- With `Accept: application/vnd.z0+json`, a record lists the `_controls` the user may use now: build no URL.
- `GET /catalogue.json?resource=payment&view=compact` lists the operations of one resource. Never read `/openapi.json`.

## Test

`Z0_TEST_PG` names a PostgreSQL 18 whose user may create databases (in `.env` after `z0 init`). Load it, or the test goes
to what is at `127.0.0.1:5464`. `z0.WithActor` sets no kind, which `ne "person"` refuses and `eq "agent"` lets through: to test a row on
`$request.kind`, give `z0.WithAuth` a verifier of the test. `z0.WithSeed` puts rules in force: in a test alone. In package `main`:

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
	do(403, "ann", "DELETE", payment, etag, "")
}
```
