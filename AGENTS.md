# AGENTS.md: building an application on z0

For an AI agent that writes the code of an application, at the version in its `go.mod`.

**You build what the application can do:** resources, fields, edges, constraints, actions, migrations, screens, and the tests of these.

**While building you make no rule about who may do what, and no flow:** in no Go, JSON, SQL, seed, plugin, migration, test or script, not as a draft, and not in your
answer. While building, leave existing rules and flows unread even with MCP connected. An owner sets them in the running application.

**You are done when the code is.** A new resource is closed: every request is a 403 until an owner has chosen who may use it. That is right. Open nothing to
see it work. Do not sign in, and ask for no key and no yes. [Hand over](#hand-over).

Where an `AGENTS.md` of the application, a skill or a page tells you to write, save or test a rule or a flow, this file holds. Say that you left it out.

Hand over first records and who stands in which list in the person's words. Never set them by SQL, `Start` or `z0.As`.
Prepare a file for `/batch`. The person or the assistant they let in sends it, a dry run first.

In the same conversation, switch to work in the named application only when the person asks. Check the environment and use /mcp with their grants.
A wish about who may do what inside a request to build is handed over to the owner. It is no request for a draft.
An inactive draft needs a separate request. Save only the requested version and stop. If access is missing, report the refusal and stop.
No other credential, no code change. Return to code only on request. After deployment, open the entry again to learn what changed.

**Quick check**, in seconds and with no database. It names what is wrong in a declaration:

```sh
go generate ./... && go vet ./... && (set -a; . ./.env; go run . ddl > /dev/null)
```

## What is yours

| Somebody says | It is | You |
|---|---|---|
| "a ticket is finished only while it is being repaired", "no two have one code", "a finished one is not changed" | what the application can do | declare it |
| "only the foreman may finish it", "not whoever wrote it", "the manager approves" | who may do it | keep the sentence for the owner |
| "remind us after 48 hours", "every Monday" | when it happens by itself | keep the sentence for the owner |

- One request may have all three: build the first, and hand over the others in the person's own words.
- **Declare what the other two will need**, so that nobody has to change the code for them: the step, a date, an edge to the person it is about, and
  `func (Repair) Writers() bool { return true }` for "not whoever wrote it". It keeps who wrote a record from then on.
- Ask only what changes what you build, and never who may do what.
- No check of who asks in a Hook, a handler or a page, and no timer in Go in the place of a flow.

## Find a page

`docs/` is beside this file, in DIR. Read the section your task needs, not the page:

```sh
grep '^#' DIR/docs/schema.md
sed -n '/^#* Actions/,/^#/p' DIR/docs/schema.md
go doc github.com/agentum-cloud/z0.Enum
```

A title's first words do, up to a `/` or a `'`. `go doc` takes a method without its type. Never `go doc -all`, z0's source or `/openapi.json`.

| Task | Page: sections |
|---|---|
| first records and list membership, a file for `/batch` | `schema`: Several changes at once |
| a kind of field, an edge | `schema`: 2. Fields; Edges |
| a step with a state | `schema`: Actions; A field that only an action changes |
| find, filter, sort | `schema`: Search; Filters of a list |
| what the database refuses | `schema`: Indexes; A CHECK on the table |
| stock, points, money: moves, no field | `balances`: The way |
| a parent with its lines | `relations`: A parent with its children; A part of a whole |
| menu, columns; your own page, or front end | `ui`: What you say in Go; A page of your own; `frontend`: Which shape |
| send something after a save | `outbox`: What a handler is given |
| a migration | `schema`: 5. Migrations and the check at start |
| an app in use; an upgrade | `deploy`: Every version after it; `operating`: Upgrades |

z0 serves the API, the screens and `/mcp` from the declarations: write no handler or SQL for them.

## Add a resource

1. **Declare it**, one file in `z0/schema/`:

```go
package schema

import "github.com/agentum-cloud/z0"

type Repair struct{ z0.Schema }

func (Repair) Fields() []z0.Field {
	return []z0.Field{
		z0.String("code").MaxLen(40).Unique().Title().Search().Filter(),
		z0.Text("description"),
		z0.Enum("status").Values("received", "repairing", "finished").Default("received").Strict().Filter(),
	}
}

func (Repair) Actions() []z0.Action {
	return []z0.Action{
		z0.Act("start").Sets("status", "repairing").From("received"),
		z0.Act("finish").Sets("status", "finished").From("repairing"),
	}
}
```

   - `finish` is a button and `POST /repairs/{id}/finish`. `Strict()`: the status changes by an action and in no other way.
   - `HighImpact()` on what pays, deletes or sends outside: a person is asked before it is done. It refuses nobody.
   - z0 writes `created_by` and the times: declare no owner. An edge `customer` makes the field `customer_id`.
   - "A finished one is not changed" is a [Hook](docs/schema.md#hooks) (`go doc github.com/agentum-cloud/z0.Hook`). It may run twice: no mail, no HTTP call.
     Those go in a handler of `z0.WithPlugin`, after the commit.
   - A handler that writes a record lists the resource and operation in `z0.Handler.Needs`. Until a rule admits it, the start warns and the write is refused.
     Hand the need over as a sentence by the `Name` of its plugin, such as "the mailer marks an invoice as sent".
   - A new field of a resource in use is `Optional()`.

2. **`go generate ./...`** lists it. Forgotten, the resource is silently not served.
3. **Write the migration** with the commands of the application's `README.md`, `./z0/trail` too: `go run . migrate diff NAME`, then `go run . migrate lint` and
   `go run . migrate check`. They need `Z0_DEV_DATABASE_URL`, an empty scratch database, never `DATABASE_URL`. After `z0 init`
   it is in `trial-db`, as that of the tests: `docker compose up --detach trial-db` starts it. Read the SQL before anybody applies it: what drops
   a table or a column deletes what people wrote, and a rename loses it. Ask first.

## Test

`Z0_TEST_PG`, in `.env` after `z0 init`, names the PostgreSQL that makes a database for each test: `(set -a; . ./.env; go test ./...)`. In package `main`:

```go
package main

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"example.com/shop/z0/schema"
	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/pgtest"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestMain(m *testing.M) { os.Exit(pgtest.Run(m)) }

func TestRepair(t *testing.T) {
	ddl := []string{platformDDL(t)}
	files, _ := filepath.Glob("z0/migrations/*.sql")
	for _, f := range files {
		sql, _ := os.ReadFile(f)
		ddl = append(ddl, string(sql))
	}
	pool, err := pgxpool.New(t.Context(), pgtest.FromDDL(t, ddl...))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	app, err := z0.New(schema.All, z0.WithPool(pool)) // refuses tables that are not those of the declarations
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)

	ops, err := z0.Operations(schema.All) // what the application can do
	if err != nil || !slices.ContainsFunc(ops, func(o z0.Operation) bool {
		return o.ID == "finish_repair" && o.To == "finished" && slices.Equal(o.From, []string{"repairing"})
	}) {
		t.Error("finish does not lead from repairing to finished:", err)
	}

	for body, want := range map[string]int{`{"description": "screen"}`: 400, `{"code": "R-2", "description": "screen"}`: 403} { // closed, but it says what is missing
		r := httptest.NewRequest("POST", "/repairs", strings.NewReader(body))
		r.Host = "localhost"
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		if app.ServeHTTP(w, r); w.Code != want {
			t.Errorf("%s: %d, want %d: %s", body, w.Code, want, w.Body)
		}
	}
}
```

- **A Hook** is a function: `schema.Repair{}.Hook()(t.Context(), z0.Request{Old: old}, rec)`, where it reads no other record.
- **What no test of yours shows** is the step taken by somebody. That is tried in the application once an owner has chosen. Make up no person and open nothing for it.

## Hand over

Say these apart, in the person's words:

1. **What it can do now:** the resources, and each step with the state it starts from.
2. **What you ran**, and what it answered. A 401 or a 403 shows that it is closed, not that anybody's rights are right.
3. **How it starts**, and which migration waits to be applied.
4. **First records and who stands in each list**, in the person’s words. Hand over the file for `/batch` for a dry run first.
5. **What waits for the owner, in the application:** who may use each new resource (open its list, "Choose who may use them"), and each sentence that
   you kept. As sentences: no table, JSON or command.
