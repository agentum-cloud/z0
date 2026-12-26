# Learn z0 with one small app

You build an app for invoices, one step at a time: Ann writes an invoice, Bob approves it, a workflow cancels what nobody approves, and an
AI agent works under the same rules. It takes seven short steps, and every step ends in something you can see.

You need Go 1.27, PostgreSQL 18 with its `psql`, `curl` and `jq`.

## 1. Run it

In an empty directory:

```sh
mkdir shop && cd shop
go mod init example.com/shop
go get -tool github.com/agentum-cloud/z0/cmd/z0
go tool z0 init
go mod tidy
go generate ./...
createdb shop
export DATABASE_URL=postgres://localhost/shop
go run . ddl | psql "$DATABASE_URL"
go run . init --owner ann
DEV_LOGIN=1 go run .
```

Open <http://localhost:8080/_explorer>, give the token `ann`, open `/invoices` and create an invoice. Then give the token `bob`: he does
not see it.

`z0 init` wrote three files that matter:

| File | Holds |
|---|---|
| `z0/schema/invoice.go` | what an invoice is |
| `policy/seed.json` | who may do what with it |
| `main.go` | the start of the program; you will not touch it here |

There is no handler, no SQL and no permission check to write. z0 serves the API from the first two.

`DEV_LOGIN=1` is a trial login **with no password**, for your own machine only: never put a proxy or a tunnel in front of it. Step 7 replaces it.

## 2. Say what can happen

An invoice should be approved, or cancelled. Replace `z0/schema/invoice.go`:

```go
// Package schema declares the resources of the application.
package schema

import "github.com/agentum-cloud/z0"

// Invoice is one invoice.
type Invoice struct{ z0.Schema }

// Fields lists what an invoice holds.
func (Invoice) Fields() []z0.Field {
	return []z0.Field{
		z0.String("number").MaxLen(100).Unique().Filter(),
		z0.Date("issued").Filter().Sort(),
		z0.Decimal("amount", 10, 2).Filter().Sort(),
		z0.Text("note").Optional(),
		z0.Enum("status").Values("new", "approved", "cancelled").Default("new").Strict().Filter(),
	}
}

// Actions lists the steps of an invoice.
func (Invoice) Actions() []z0.Action {
	return []z0.Action{
		z0.Act("approve").Sets("status", "approved").From("new"),
		z0.Act("cancel").Sets("status", "cancelled").From("new"),
	}
}

// Writers keeps who wrote an invoice, so that a rule can ask.
func (Invoice) Writers() bool { return true }
```

`Strict()` says that the status changes by an action and in no other way. Each action is now a route of its own
(`POST /invoices/{id}/approve`), a line in the OpenAPI document and something an AI agent can be offered. More: [resources](schema.md).

Do not start it yet: the app has a new action, and no rule about it.

## 3. Say who may do it

Everything is closed until a row opens it. Ann and Bob work together, so both may read and write invoices. But nobody approves an invoice
they wrote. Replace `policy/seed.json`:

```json
[{"name": "invoices", "resource": "invoice", "table": {
  "hit": "PRIORITY",
  "outputs": [{"name": "effect", "values": ["deny", "allow"]}],
  "default": {"effect": "deny"},
  "rows": [
    {"key": "not-your-own", "then": {"effect": "deny"}, "when": {"all": [
      {"field": "$request.action", "eq": "approve"},
      {"field": "$request.writers", "intersects": {"set": [{"ref": "$actor.id"}, {"ref": "$actor.via"}]}}]}},
    {"key": "signed-in", "then": {"effect": "allow"}, "when": {"all": [
      {"field": "$request.kind", "in": ["person", "agent"]},
      {"field": "$request.action", "in": ["create", "get", "list", "patch", "approve"]}]}}
  ]}}]
```

A row has a name, a condition and an effect. A `deny` row wins over every `allow` row. The row `signed-in` admits every person who signs in,
and an AI that works for one: right for the two of them, and too much for a real app.

The table in the database lacks the new column. While you learn, make the database again: stop the app with Ctrl-C, then

```sh
dropdb --force shop && createdb shop
go run . ddl | psql "$DATABASE_URL"
go run . init --owner ann
DEV_LOGIN=1 go run .
```

In a second terminal, in the same directory, give yourself a short way to send a request as somebody:

```sh
as() { who=$1; shift; curl -s -H "Authorization: Bearer $who" -H 'Content-Type: application/json' "$@"; }
```

Ann writes an invoice and tries to approve it:

```sh
ID=$(as ann localhost:8080/invoices -d '{"number": "A-1", "issued": "2026-01-15", "amount": "150.00"}' | jq -r .id)
as ann -X POST localhost:8080/invoices/$ID/approve -H 'If-Match: "1"' -d '{}'
```

```json
{"code":"forbidden","decision":"invoices","detail":"a policy refused the request","row":"not-your-own","status":403,"title":"Forbidden"}
```

The answer names the row that refused. Bob may:

```sh
as bob -X POST localhost:8080/invoices/$ID/approve -H 'If-Match: "1"' -d '{}' | jq .status
```

```json
"approved"
```

`If-Match` is the version you read. If somebody changed the invoice since, the answer is a 412, and nothing is overwritten.

## 4. Change a rule while the app runs

Bob approved 150. Nothing stops Ann from making it 900 now:

```sh
as ann -X PATCH localhost:8080/invoices/$ID -H 'If-Match: "2"' -d '{"amount": "900.00"}' | jq .amount
```

What is decided should stay. Put this row first in the `rows` of `policy/seed.json`, with a comma after it:

```json
{"key": "decided-stays", "then": {"effect": "deny"}, "when": {"all": [
  {"field": "$request.action", "in": ["patch", "cancel"]}, {"field": "$old.status", "in": ["approved", "cancelled"]}]}}
```

The file is only the first table of a new database. The rules in force are data in the running app, and Ann owns them (`init --owner ann`).
She saves a new version, then puts it in force. What cannot be saved is not put in force, and the answer says why:

```sh
TABLE=$(as ann 'localhost:8080/decisions?name=invoices' | jq -r '.items[0].id')
use_rules() {
  saved=$(jq --arg t "$TABLE" '{decision_id: $t, table: .[0].table}' policy/seed.json | as ann localhost:8080/decision_versions -d @-)
  new=$(printf '%s' "$saved" | jq -er .id) || { printf '%s\n' "$saved"; return 1; }
  now=$(as ann localhost:8080/decisions/$TABLE | jq .version)
  as ann -X POST localhost:8080/decisions/$TABLE/activate -H "If-Match: \"$now\"" -d "{\"active_version_id\": \"$new\"}"
}
use_rules
```

No restart. The next change is refused:

```sh
as ann -X PATCH localhost:8080/invoices/$ID -H 'If-Match: "3"' -d '{"amount": "1.00"}' | jq .row
```

```json
"decided-stays"
```

A version is never edited. To go back, activate an older one. Bob cannot do any of this. More: [policy](policy.md).

## 5. Let a workflow do the waiting

An invoice that nobody approves should not stay open for ever. A workflow is data too. Save this as `flow.json`:

```json
{"trigger": {"type": "invoice.create"},
 "steps": [
  {"stepId": "approval", "expect": ["wait_timeout"],
   "wait": {"record": {"resource": "invoice", "id": "$input.id"}, "until": {"field": "status", "eq": "approved"}, "timeout": "20s"}},
  {"stepId": "cancel", "when": {"field": "$steps.approval.code", "ne": null},
   "operationId": "cancel_invoice", "parameters": {"id": "$input.id"}}]}
```

It starts when an invoice is created, waits for the approval, and cancels the invoice if the wait ran out. Twenty seconds is for the trial;
a real one says `"72h"`, and the wait survives a restart.

```sh
FLOW=$(as ann localhost:8080/flows -d '{"name": "cancel-late", "title": "Cancel what nobody approves"}' | jq -r .id)
use_flow() {
  new=$(jq --arg f "$FLOW" '{flow_id: $f, definition: .}' flow.json | as ann localhost:8080/flow_versions -d @- | jq -r .id)
  now=$(as ann localhost:8080/flows/$FLOW | jq .version)
  as ann -X POST localhost:8080/flows/$FLOW/activate -H "If-Match: \"$now\"" -d "{\"active_version_id\": \"$new\"}"
}
use_flow
```

A workflow has an account of its own, and no rights: it is no person and no agent, so the row `signed-in` does not admit it. Add this row
to `rows`, and run `use_rules` again:

```json
{"key": "cancel-late", "then": {"effect": "allow"}, "when": {"all": [
  {"field": "$actor.id", "eq": {"flow": "cancel-late"}}, {"field": "$request.action", "in": ["get", "cancel"]}]}}
```

Create an invoice, wait half a minute, and look:

```sh
as ann localhost:8080/invoices -d '{"number": "A-2", "issued": "2026-01-16", "amount": "20.00"}'
sleep 30
as ann 'localhost:8080/invoices?number=A-2' | jq '.items[0].status'
```

```json
"cancelled"
```

`/flow_runs` and `/flow_steps` show what each run did. Now give the wait its real length, or it cancels what you make in the next step:

```sh
sed -i.bak 's/"20s"/"72h"/' flow.json && use_flow
```

More: [flows](flow.md).

## 6. Let an AI agent in

The app is an MCP server already, at `/mcp`. In Claude Code, for example:

```sh
claude mcp add --transport http shop http://localhost:8080/mcp --header "Authorization: Bearer ann"
```

Ask it to create an invoice and approve it. It creates one. It cannot approve it: the agent acts for Ann, so the row `not-your-own` holds
for it, and the document it reads does not even offer `approve`.

An agent of Bob could approve Ann's invoice. If only a person may, say so. Add this row and run `use_rules`:

```json
{"key": "people-approve", "then": {"effect": "deny"}, "when": {"all": [
  {"field": "$request.action", "eq": "approve"}, {"field": "$request.kind", "ne": "person"}]}}
```

z0 knows an agent by the door it comes through, or by the key that was made for it. An AI that holds a person's own token and calls the API directly passes for that person
([who is calling](auth.md#who-is-calling-the-kind)). More: [MCP](mcp.md).

An agent can also write the app with you. `z0 init` left an `AGENTS.md` that leads it to the [guide](../AGENTS.md) of your version.

## 7. Before you serve anyone

1. **Sign-in.** Delete `dev.go` and its call in `main.go`. Then either connect the [identity provider](auth.md) you have, or list the module of
   [users, passkeys and API keys](identity.md#install) in `main.go`, and the one that mails its codes through [any SMTP server](identity.md#mail): a line each, for they bring their own rules. Begin with a new database, whose owner is a real account
   (`go run . init --owner ID`): nobody is `ann` any more.
2. **Rules.** `signed-in` now opens every invoice to every account that can sign in. Say who works with invoices ([policy](policy.md)).
   With an account you have screens too, and write no front end: [z0 UI](ui.md) draws the lists, the forms and the approvals from `z0/schema`. You say what the
   documents cannot, such as an icon and a colour:

   ```go
   ui.New(schema.All, ui.WithSession(id.Session()),
   	ui.Resource("invoice", ui.Icon("receipt-text"), ui.Tones("status", map[string]string{"approved": "success"})))
   ```
3. **Migrations.** Do not drop a database that holds data. `go run . migrate diff NAME` writes the SQL of a change; it needs an empty scratch
   database in `Z0_DEV_DATABASE_URL`. You apply the file with the tool of your team. The [guide](../AGENTS.md#add-a-resource) says how to begin.
4. **Tests.** Test the refusals too. The [guide](../AGENTS.md) has a whole test to copy.
5. **The server.** TLS, host names, time limits and stopping: [operating an app](operating.md).
6. **The limits.** z0 is before 1.0 and has had no outside audit. It enforces the rules you write; it cannot know that you wrote the right
   ones. Read [what it does not protect](threat-model.md) and [what may still change](stability.md).

Where to go next:

| You want to | Read |
|---|---|
| connect records: customers, lines, owners | [Relations](relations.md) |
| ask a second person before a rule changes | [Approvals](policy.md#approvals) |
| send mail or call a service after a save | [Outbox](outbox.md) |
| have screens with no front end to write | [z0 UI](ui.md) |
| build your own screens | [Your own front end](frontend.md) |
| see a larger app | [The example ERP](../examples/erp/README.md) |
