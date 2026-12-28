# Learn z0 with one small app

You build an app for invoices, one step at a time: you choose who may use them, Bob approves what Ann wrote, and an AI agent works under the same rules.
It takes five short steps, and every step ends in something you can see.

You need Go 1.27 and Docker, and `curl` and `jq` in step 4.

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
(set -a; . ./.env; go run . migrate diff cancel) &&
sleep 1 &&
go run ./z0/trail > z0/migrations/$(date -u +%Y%m%d%H%M%S)_cancel_trail.sql &&
(set -a; . ./.env; go run . migrate hash)
```

That wrote two files of SQL into `z0/migrations`: what changes in the tables, and the triggers that keep [who changed what](audit.md). Read them.
z0 never runs them: you do, and then you start the new app.

```sh
cat z0/migrations/*_cancel*.sql | docker compose exec -T trial-db psql -U app -v ON_ERROR_STOP=1 -1 &&
docker compose up --build --force-recreate --detach app
```

**Make new invoices from here on.** The app keeps who wrote an invoice from now, and of an older one it does not know. By the rule of the next step nobody approves
such a one, for it cannot tell whose it is ([how to say it for old records](policy-reference.md#separation-of-duties-the-writers-of-a-record)).

## 3. Say who may do it

By the rule you chose people work with their own invoices, only an owner approves, and what is approved stays. The action `cancel`, which is new, is
nobody's but an owner's until a rule gives it to others.
Now Bob joins, and the two work together: both read and write every invoice. But nobody approves an invoice they wrote.

**Invite Bob.** On the screen, under "People" in the menu, open **Invitations** and create one for `bob@example.test`. The inbox has his mail. Open its
link in a private window, so that you stay Ann in the first, and choose a password for him. As Ann, create an invoice that he will approve.
An owner can [invite more people](identity.md#inviting-more-people) on the screen.

**Choose their rule.** As Ann, open **Rules**, then **Invoice**, and press **Choose another rule**. Pick **Everybody together**. For "Who may approve?" tick
**Somebody who did not write it**, leave the other answers, read the rule, and put it in force. It counts from that moment: nothing is built or started again.

**Try it.** Open the invoice that Ann wrote. Her page of it has no **Approve** now, and says why. Bob's page of the same invoice has it: press it there. The API answers the same, to a
program and to an AI too: it refuses Ann, and names the line of the rule that did.

A rule that no page offers, and a workflow that waits for days, you write [by hand](by-hand.md), or [an AI drafts them for you](mcp.md#an-ai-that-operates-an-application) in the running app.

## 4. Let an AI agent in

The app is an MCP server already, at `/mcp`. An agent comes in as an agent and never as you, so give it neither your password nor a token of yours. Here it gets a key of its own,
which Ann makes in the second terminal, with `curl` and `jq`:

```sh
ANN=$(curl -s localhost:8080/auth/login -H 'Content-Type: application/json' -d '{"email": "owner@example.test", "password": "the password of Ann"}' | jq -r .access_token)
KEY=$(curl -s localhost:8080/api_keys -H "Authorization: Bearer $ANN" -H 'Content-Type: application/json' -d '{"name": "My agent", "kind": "agent",
  "audience": "http://localhost:8080/mcp", "scopes": "invoices:list invoices:read invoices:approve"}' | jq -r .digest)
```

The key is good for `/mcp` alone and for what its scopes name. It ends after 90 days, or with a new password of Ann's. In Claude Code, for example, and in an empty folder of its own: in
`shop` it would read the `AGENTS.md` of whoever writes the code.

```sh
mkdir ../shop-agent
(cd ../shop-agent; claude mcp add --transport http shop http://localhost:8080/mcp --header "Authorization: Bearer $KEY")
```

Open Claude Code in `shop-agent`, and ask it which invoices are new, and to approve them. It reads them, Bob's too. It approves none, not even one that Bob wrote: the rule you chose keeps that for a person, and the document it reads
does not offer `approve`.

z0 knows an agent by the door it comes through, or by the key that was made for it. An AI that holds a person's own token and calls the API directly passes for that person
([who is calling](auth.md#who-is-calling-the-kind)). More: [MCP](mcp.md).

**An agent can also write the code of the app with you.** `z0 init` left an `AGENTS.md` that leads it to the [guide](../AGENTS.md) of your version. It writes no rule and no flow: what you
tell it of them it hands back to you in your words, for you to set in the app.

## 5. Before you serve anyone

1. **The address.** The `Dockerfile` is for a server as it is, behind a proxy that ends TLS; `compose.yaml` is for your own machine. A server sets
   `PUBLIC_URL`, the one address of the app, the addresses of the proxy, its own mail server, sender, owner, key and database: `.env.example` says what
   each is. At any address but your own machine the start refuses the inbox and the owner of the trial.
2. **Rules.** The rule you chose opens every invoice to every account that can sign in. Say who works with invoices: [the people in a list](ui.md#choosing-who-may-use-a-resource).
   Nobody gets an account without an [invitation](identity.md#invitations), until you say so.
3. **Migrations.** What you did in step 2 is the whole way: `migrate diff NAME` writes a file, you read it, and the tool of your team applies it, with the
   triggers, before the new app starts ([in which order](deploy.md)). Nobody may use a new resource until Ann has chosen who may. `(set -a; . ./.env; go run . migrate lint)` says what it does to the data. The [guide](../AGENTS.md#add-a-resource) has the rest.
4. **Tests.** The [guide](../AGENTS.md#test) has a whole test of a resource to copy, and `.env` the database it runs on: `(set -a; . ./.env; go test ./...)`.
   A rule is tried [in the app](policy-reference.md#trying-a-table-evaluate), before it is in force.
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
| write a rule that no page offers, or a workflow | [By hand](by-hand.md) |
| connect records: customers, lines, owners | [Relations](relations.md) |
| put it on a server, and change it there | [Deploy](deploy.md) |
| count points, stock or money | [Keep a balance right](balances.md) |
| ask a second person before a rule changes | [Approvals](policy.md#approvals) |
| send mail or call a service after a save | [Outbox](outbox.md) |
| sign people in through a provider you have | [Sign-in through another provider](identity.md#sign-in-through-another-provider) |
| build your own screens | [Your own front end](frontend.md) |
| see a larger app | [The example ERP](../examples/erp/README.md) |
