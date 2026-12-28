# Learn z0 with one small app

You build an app for invoices, one step at a time: you choose who may use them, Bob approves what Ann wrote, a workflow cancels what nobody approves,
and an AI agent works under the same rules. It takes seven short steps, and every step ends in something you can see.

You need Go 1.27 and Docker, and `curl` and `jq` from step 2 on.

## 1. Run it

```sh
go run github.com/agentum-cloud/z0/cmd/z0@latest init shop
cd shop
docker compose up
```

The first start takes a minute or two: it fetches the images and compiles the app. Is a port taken? Change it in `.env`.

You are Ann, who owns this app, and she has no password yet. When it says `serving`, open <http://localhost:8080/forgot> in Chrome or Firefox (Safari
keeps no sign-in from `http://localhost`), give `owner@example.test`, and take the code from the inbox at <http://localhost:8025>: every mail of the app
ends there, and none leaves your machine. Choose a password, and sign in. From then on the app is at <http://localhost:8080/app>.

**Choose who may use the invoices.** Open **Invoices**: nobody may use them yet, not even you. Press **Choose who may use them**, pick **Each their own**, leave
the answers that are ticked, and press **Next: read the rule**. The page says in sentences who may do what. Press **Put in force…**, and say yes.

Now create an invoice, and press **Approve**. At the foot of it, **What happened** says who did what, and when: the app keeps [a trail](audit.md),
and you, its owner, may read it.

`z0 init` wrote these files:

| File | Holds |
|---|---|
| `z0/schema/invoice.go` | what an invoice is, and what can be done with it |
| `z0/migrations/` | the SQL of the tables |
| `main.go`, `deploy.go` | the modules of the app and how its screens look, and what differs from one machine to another |
| `compose.yaml`, `Dockerfile` | how it runs here, and its image |
| `.env` | the keys of this machine. Git leaves it out, and so should you |

There is no handler, no screen and no permission check to write. z0 serves the API and the screens from the first. Who may do what is in no file:
it is data in the app, which you have just chosen, and it is under **System**, **Rules**.

`docker compose down` keeps the people and the invoices. `docker compose down -v` deletes them, and begins again. To give your own address in place of Ann's, make the app
with `init shop --owner you@example.com`: the mail still goes to the inbox alone.

## 2. Say what can happen

An invoice should be cancelled too, if nobody approves it. Replace `z0/schema/invoice.go`:

```go
// Package schema declares the resources of the application.
package schema

import "github.com/agentum-cloud/z0"

// Invoice is one invoice.
type Invoice struct{ z0.Schema }

// Fields lists what an invoice holds.
func (Invoice) Fields() []z0.Field {
	return []z0.Field{
		z0.String("customer").MaxLen(200).Title().Search().Filter(),
		z0.Decimal("amount", 10, 2).Filter().Sort(),
		z0.Date("issued").Label("Date").Filter().Sort(),
		z0.Text("note").Optional(),
		z0.Enum("status").Values("new", "approved", "cancelled").Default("new").Strict().Filter(),
	}
}

// Actions lists the steps of an invoice.
func (Invoice) Actions() []z0.Action {
	return []z0.Action{
		z0.Act("approve").Sets("status", "approved").From("new"),
		z0.Act("cancel").Sets("status", "cancelled").From("new").HighImpact(),
	}
}

// Writers keeps who wrote an invoice, so that a rule can ask.
func (Invoice) Writers() bool { return true }
```

`Strict()` says that the status changes by an action and in no other way, and `HighImpact()` that a person is asked before it is done.
Each action is a route of its own
(`POST /invoices/{id}/approve`), a button on the screen, and something an AI agent can be offered. More: [resources](schema.md).

The database must learn of it. In a second terminal, in the directory `shop`:

```sh
(set -a; . ./.env; go run . migrate diff cancel)
sleep 1; go run ./z0/trail > z0/migrations/$(date -u +%Y%m%d%H%M%S)_cancel_trail.sql
(set -a; . ./.env; go run . migrate hash)
```

That wrote two files of SQL into `z0/migrations`: what changes in the tables, and the triggers that keep [who changed what](audit.md). Read them.
z0 never runs them: you do, and then you start the new app.

```sh
cat z0/migrations/*_cancel*.sql | docker compose exec -T trial-db psql -U app -v ON_ERROR_STOP=1 -1
docker compose up --build --force-recreate --detach app
```

**Make new invoices from here on.** The app keeps who wrote an invoice from now, and of an older one it does not know. By the rule of the next step nobody approves
such a one, for it cannot tell whose it is ([how to say it for old records](policy-reference.md#separation-of-duties-the-writers-of-a-record)).

## 3. Say who may do it

By the rule you chose people work with their own invoices, only an owner approves, and what is approved stays. The action `cancel`, which is new, is
nobody's but an owner's until a rule gives it to others.
Now Bob joins, and the two work together: both read and write every invoice. But nobody approves an invoice they wrote.

**Invite Bob.** On the screen, under "People" in the menu, open **Invitations** and create one for `bob@example.test`. The inbox has his mail. Open its
link in a private window, so that you stay Ann in the first, and choose a password for him.
A new database can invite its people by itself: [several people from the first start](identity.md#several-people-from-the-first-start).

**Choose their rule.** As Ann, open **Rules**, then **Invoice**, and press **Choose another rule**. Pick **Everybody together**. For "Who may approve?" tick
**Somebody who did not write it**, leave the other answers, read the rule, and put it in force. It counts from that moment: nothing is built or started again.

**What the page wrote** is data too, a table of rows. This is how you, a program or an AI write a rule that no page offers. Save it as `rule.json`:

```json
{"hit": "PRIORITY",
  "outputs": [{"name": "effect", "values": ["deny", "allow"]}],
  "default": {"effect": "deny"},
  "rows": [
    {"key": "approved-stays", "then": {"effect": "deny"}, "when": {"all": [
      {"field": "$request.action", "in": ["update", "patch", "delete"]}, {"field": "$old.status", "eq": "approved"}]}},
    {"key": "cancelled-stays", "then": {"effect": "deny"}, "when": {"all": [
      {"field": "$request.action", "in": ["update", "patch", "delete"]}, {"field": "$old.status", "eq": "cancelled"}]}},
    {"key": "approved-by-the-step-alone", "then": {"effect": "deny"}, "when": {"all": [
      {"field": "$request.action", "in": ["create", "update", "patch"]}, {"field": "$new.status", "eq": "approved"},
      {"any": [{"field": "$old.status", "eq": null}, {"field": "$old.status", "ne": "approved"}]}]}},
    {"key": "cancelled-by-the-step-alone", "then": {"effect": "deny"}, "when": {"all": [
      {"field": "$request.action", "in": ["create", "update", "patch"]}, {"field": "$new.status", "eq": "cancelled"},
      {"any": [{"field": "$old.status", "eq": null}, {"field": "$old.status", "ne": "cancelled"}]}]}},
    {"key": "only-an-owner", "then": {"effect": "deny"}, "when":
      {"all": [{"field": "$request.action", "in": ["cancel"]}, {"field": "$actor.owner", "eq": false}]}},
    {"key": "not-your-own", "then": {"effect": "deny"}, "when": {"all": [
      {"field": "$request.action", "in": ["approve"]},
      {"field": "$request.writers", "intersects": {"set": [{"ref": "$actor.id"}, {"ref": "$actor.via"}]}}]}},
    {"key": "a-person-decides", "then": {"effect": "deny"}, "when": {"all": [
      {"field": "$request.action", "in": ["approve", "cancel"]}, {"field": "$request.kind", "ne": "person"}]}},
    {"key": "owners", "then": {"effect": "allow"}, "when": {"field": "$actor.owner", "eq": true}},
    {"key": "everybody", "then": {"effect": "allow"}, "when": {"all": [
      {"field": "$request.kind", "in": ["person", "agent"]},
      {"field": "$request.action", "in": ["get", "list", "create", "update", "patch"]}]}},
    {"key": "somebody-else-decides", "then": {"effect": "allow"}, "when":
      {"all": [{"field": "$actor.present", "eq": true}, {"field": "$request.action", "in": ["approve"]}]}}
  ]}
```

- A row has a name, a condition and an effect. A `deny` row wins over every `allow` row, and what no row allows is refused.
- `everybody` admits every person who signs in, and an AI that works for one: right for the two of them, and too much for a real app.
- `not-your-own` keeps an approval from whoever wrote the invoice. `approved-by-the-step-alone` belongs to it: without it Bob could send another amount
  and `approved` in one request.

**Save it, and put it in force.** Those are two requests: whoever writes the rules saves a version, and a person puts it in force. In the second
terminal, give yourself a short way to send a request as somebody, with the passwords the two chose (a sign-in lasts an hour):

```sh
sign_in() { curl -s localhost:8080/auth/login -H 'Content-Type: application/json' -d "{\"email\": \"$1\", \"password\": \"$2\"}" | jq -r .access_token; }
ANN=$(sign_in owner@example.test 'the password of Ann')
BOB=$(sign_in bob@example.test 'the password of Bob')
as() { who=$1; shift; curl -s -H "Authorization: Bearer $who" -H 'Content-Type: application/json' "$@"; }
```

`RULE` is the rule of the invoice, which the page has made. (For a resource that has none, `POST /decisions` with `{"name": "who-may-use-invoices", "resource": "invoice"}` makes it.)
What cannot be saved is not put in force, and the answer says why:

```sh
RULE=$(as $ANN 'localhost:8080/decisions?resource=invoice' | jq -r '.items[0].id')
save_rule() {
  saved=$(jq --arg r "$RULE" '{decision_id: $r, table: .}' rule.json | as $ANN localhost:8080/decision_versions -d @-)
  NEW=$(printf '%s' "$saved" | jq -er .id) || { printf '%s\n' "$saved"; return 1; }
}
put_in_force() {
  now=$(as $ANN localhost:8080/decisions/$RULE | jq .version)
  as $ANN -X POST localhost:8080/decisions/$RULE/activate -H "If-Match: \"$now\"" -d "{\"active_version_id\": \"$NEW\"}"
}
save_rule && put_in_force
```

That is the rule of before, so nothing has changed yet. Ann writes an invoice and tries to approve it:

```sh
ID=$(as $ANN localhost:8080/invoices -d '{"customer": "Florist", "issued": "2026-01-15", "amount": "150.00"}' | jq -r .id)
as $ANN -X POST localhost:8080/invoices/$ID/approve -H 'If-Match: "1"' -d '{}'
```

```json
{"code":"forbidden","decision":"who-may-use-invoices","detail":"a policy refused the request","row":"not-your-own","status":403,"title":"Forbidden"}
```

The answer names the row that refused, and her screen has lost the button. Bob may:

```sh
as $BOB -X POST localhost:8080/invoices/$ID/approve -H 'If-Match: "1"' -d '{}' | jq .status
```

```json
"approved"
```

`If-Match` is the version you read. If somebody changed the invoice since, the answer is a 412, and nothing is overwritten.

## 4. Change a rule while the app runs

A large invoice should say why. No page offers that, so write it. Put this row first in the `rows` of `rule.json`, with a comma after it:

```json
{"key": "say-why-over-1000", "then": {"effect": "deny"}, "when": {"all": [
  {"field": "$request.action", "eq": "approve"}, {"field": "amount", "gt": 1000}, {"field": "note", "eq": null}]}}
```

Save it, and put it in force:

```sh
save_rule && put_in_force
```

No restart. Ann writes a large invoice with no note, and Bob tries to approve it:

```sh
ID=$(as $ANN localhost:8080/invoices -d '{"customer": "Carpenter", "issued": "2026-01-16", "amount": "5000.00"}' | jq -r .id)
as $BOB -X POST localhost:8080/invoices/$ID/approve -H 'If-Match: "1"' -d '{}' | jq .row
```

```json
"say-why-over-1000"
```

A version is never edited. To go back, put an older one in force. Bob cannot do any of this. On the screen the versions are under **Rules**, each in
sentences. More: [policy](policy.md).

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
FLOW=$(as $ANN localhost:8080/flows -d '{"name": "cancel-late", "title": "Cancel what nobody approves"}' | jq -r .id)
use_flow() {
  new=$(jq --arg f "$FLOW" '{flow_id: $f, definition: .}' flow.json | as $ANN localhost:8080/flow_versions -d @- | jq -r .id)
  now=$(as $ANN localhost:8080/flows/$FLOW | jq .version)
  as $ANN -X POST localhost:8080/flows/$FLOW/activate -H "If-Match: \"$now\"" -d "{\"active_version_id\": \"$new\"}"
}
use_flow
```

A workflow has an account of its own, and no rights: it is no person and no agent, so the row `everybody` does not admit it. Add this row
to `rows`:

```json
{"key": "cancel-late", "then": {"effect": "allow"}, "when": {"all": [
  {"field": "$actor.id", "eq": {"flow": "cancel-late"}}, {"field": "$request.action", "in": ["get", "cancel"]}]}}
```

And a `deny` row wins. Two of them keep `cancel` for an owner in person: except the workflow from both, then save the rule and put it in force:

```sh
jq '(.rows[] | select(.key == "only-an-owner" or .key == "a-person-decides") | .when.all) += [{"field": "$actor.id", "ne": {"flow": "cancel-late"}}]' \
  rule.json > rule.new && mv rule.new rule.json
save_rule && put_in_force
```

Create an invoice, wait half a minute, and look:

```sh
as $ANN localhost:8080/invoices -d '{"customer": "Bakery", "issued": "2026-01-16", "amount": "20.00"}'
sleep 30
as $ANN 'localhost:8080/invoices?customer=Bakery' | jq '.items[0].status'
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
claude mcp add --transport http shop http://localhost:8080/mcp --header "Authorization: Bearer $ANN"
```

Ask it to create an invoice and approve it. It creates one. It approves none, not even one that Bob wrote: the row `a-person-decides` keeps that for a person,
and the document it reads does not offer `approve`. (The token of Ann is for this trial. Give an agent that stays [a key of its own](identity.md#making-a-key), of the kind `agent`.)

**Ask it to change the rule**, in your words, such as "Bob approves up to 2,000". It saves a version, as you did
above, and there it stops: what an AI puts in force waits for [the yes of a person](policy.md#approvals). Under **Rules** you read which lines change, and
press **Put in force…**, or leave it.

z0 knows an agent by the door it comes through, or by the key that was made for it. An AI that holds a person's own token and calls the API directly passes for that person
([who is calling](auth.md#who-is-calling-the-kind)). More: [MCP](mcp.md).

An agent can also write the app with you. `z0 init` left an `AGENTS.md` that leads it to the [guide](../AGENTS.md) of your version.

## 7. Before you serve anyone

1. **The address.** The `Dockerfile` is for a server as it is, behind a proxy that ends TLS; `compose.yaml` is for your own machine. A server sets
   `PUBLIC_URL`, the one address of the app, the addresses of the proxy, its own mail server, sender, owner, key and database: `.env.example` says what
   each is. At any address but your own machine the start refuses the inbox and the owner of the trial.
2. **Rules.** `everybody` now opens every invoice to every account that can sign in. Say who works with invoices: [the people in a list](ui.md#choosing-who-may-use-a-resource).
   Nobody gets an account without an [invitation](identity.md#invitations), until you say so.
3. **Migrations.** What you did in step 2 is the whole way: `migrate diff NAME` writes a file, you read it, and the tool of your team applies it, with the
   triggers, before the new app starts ([in which order](deploy.md)). Nobody may use a new resource until Ann has chosen who may. `(set -a; . ./.env; go run . migrate lint)` says what it does to the data. The [guide](../AGENTS.md#add-a-resource) has the rest.
4. **Tests.** Test the refusals too. The [guide](../AGENTS.md) has a whole test to copy, and `.env` the database it runs on:
   `(set -a; . ./.env; go test ./...)`.
5. **The server.** The first version on a server, each one after it, and the way back: [Deploy](deploy.md). TLS, host names and time limits: [operating an app](operating.md).
6. **The limits.** z0 is before 1.0 and has had no outside audit. It enforces the rules you write; it cannot know that you wrote the right
   ones. Read [what it does not protect](threat-model.md) and [what may still change](stability.md).

The `ui.New` of `main.go` says how the screens look: the groups of the menu, the icons, and the colours of a status
([z0 UI](ui.md#what-you-say-in-go)). `cancelled`, which you added, has none yet:

```go
ui.Resource("invoice", ui.Icon("receipt-text"),
	ui.Tones("status", map[string]string{"new": "info", "approved": "success", "cancelled": "danger"})),
```

Where to go next:

| You want to | Read |
|---|---|
| connect records: customers, lines, owners | [Relations](relations.md) |
| put it on a server, and change it there | [Deploy](deploy.md) |
| count points, stock or money | [Keep a balance right](balances.md) |
| ask a second person before a rule changes | [Approvals](policy.md#approvals) |
| send mail or call a service after a save | [Outbox](outbox.md) |
| sign people in through a provider you have | [Sign-in through another provider](identity.md#sign-in-through-another-provider) |
| build your own screens | [Your own front end](frontend.md) |
| see a larger app | [The example ERP](../examples/erp/README.md) |
