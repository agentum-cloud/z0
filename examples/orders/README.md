# orders

Customers, products and orders, with their screens. One person writes an order, and somebody else pays it:

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="../../docs/screens/order-alice-dark.webp">
  <img src="../../docs/screens/order-alice-light.webp" width="413" alt="Alice wrote this order, so she gets no Pay. Her screen of the new order SO-2026-0199 says: not possible for you now, Pay: âNot by who wrote itâ, with a link to the rule. It has Edit, Cancel, and a menu that holds Delete alone.">
</picture>
<picture>
  <source media="(prefers-color-scheme: dark)" srcset="../../docs/screens/order-bob-dark.webp">
  <img src="../../docs/screens/order-bob-light.webp" width="413" alt="Bob did not write it, so he may pay it. His screen of the same order has one button, Pay.">
</picture>

## Run it

You need Go 1.27 and PostgreSQL 18 with its `psql`. In this folder of a clone of z0:

```sh
createdb orders
export DATABASE_URL=postgres://localhost/orders ORDERS_DEV_LOGIN=1 Z0_OWNER=alice,bob
go run . ddl | psql "$DATABASE_URL"
go run .
```

Open <http://localhost:8080/app> in Chrome or Firefox (Safari keeps no `Secure` cookie from `http://localhost`) and choose Alice. Make a customer, then an order for them: the order has no "Pay".
Sign out at the foot of the menu, be Bob, and open the order: he has "Pay", and nothing else.

| File | What it is |
|---|---|
| `z0/schema/` | what a customer, a product and an order are, and what can happen to an order |
| `rules.json` | who may do what |
| `screens.go` | what z0 cannot know of the screens: the name of the app, the icons, the colours of a status ([z0 UI](../../docs/ui.md)) |
| `main.go` | the start of the program |
| `dev.go` | the trial login, which puts the rules in force as Alice |

**`ORDERS_DEV_LOGIN=1` is a trial login with no password,** for your own machine and never for a deployment: whoever chooses a name is that person, and the name is their bearer token too. It refuses to start
unless `Z0_LISTEN` is empty or a loopback address, and it refuses every request from another machine and every request that carries `Forwarded`, `X-Forwarded-For` or `X-Real-IP`. A proxy or a tunnel on this
machine that adds none of them is not seen: never put one in front of it. Without the variable there is no login and no page of the app, and no open mode: every request for a record is refused. Put [`contrib/identity`](../../docs/identity.md)
or your own sign-in in its place before you serve anyone.

## Hiding the button is not what stops her

In a second terminal, with `curl` and `jq`, send the payment as Alice:

```sh
as() { who=$1; shift; curl -s -H "Authorization: Bearer $who" -H 'Content-Type: application/json' "$@"; }
CUSTOMER=$(as alice localhost:8080/customers -d '{"name": "Acme"}' | jq -r .id)
ORDER=$(as alice localhost:8080/orders -d "{\"number\": \"SO-1\", \"customer_id\": \"$CUSTOMER\", \"total\": 4200}" | jq -r .id)
as alice -X POST localhost:8080/orders/$ORDER/pay -H 'If-Match: "1"' | jq .
```

The answer is 403, and names the row that refused: `not-by-who-wrote-it`. `alice-agent`, Alice's AI, is refused too, and over MCP (`/mcp`) it is not offered the payment: what it writes is hers. Give the command `bob`, and the order is paid.

## Alice's AI asks to change the rule

The rule is data, so Alice's AI can write a version of it without the row `not-by-who-wrote-it`, and try to put it in force:

```sh
RULE=$(as alice-agent 'localhost:8080/decisions?resource=order' | jq -r '.items[0].id')
NOW=$(as alice-agent localhost:8080/decisions/$RULE | jq -r .active_version_id)
NEW=$(as alice-agent localhost:8080/decision_versions/$NOW |
  jq '{decision_id, reason: "Alice pays her orders herself", table: (.table | .rows |= map(select(.key != "not-by-who-wrote-it")))}' |
  as alice-agent localhost:8080/decision_versions -d @- | jq -r .id)
VERSION=$(as alice-agent localhost:8080/decisions/$RULE | jq .version)
as alice-agent localhost:8080/decisions/$RULE/activate -H "If-Match: \"$VERSION\"" -d "{\"active_version_id\": \"$NEW\"}" | jq .
```

This is 403 too, by the row `a-person-confirms`, which is in the first tables of every z0 application: what an AI puts in force waits for a person's yes. So the AI asks for one:

```sh
jq -n --arg rule "$RULE" --arg new "$NEW" '{operation: "activate_decision", record_id: $rule, input: {active_version_id: $new}, expires_at: (now + 86400 | todate)}' |
  as alice-agent localhost:8080/approval_requests -d @- | jq .status
```

Sign in as Bob. "Approvals", the first in the menu, has the number 1: he reads who asks and which line goes, and has "Approve" and "Reject…". Reject it, and nothing has changed. (Had he approved it, the AI could
put this one version in force, once, by the same `activate` with the header `Approval-Request` and the id of its request.)

The token of the agent has the scopes of the customers, the orders and the products, and of the policy six: to find a rule, read it, write a version, try to put it in force and ask. It has none to vote.

**An owner is not asked.** Alice may say yes to what her own AI asks for, and her screen tells her so. Alice and Bob are the owners of the rules (`Z0_OWNER`), and out of the box each of them can put in force, alone and in person, a version without `not-by-who-wrote-it`, and then pay their own
order. That a second person must say yes to that as well is a row too, on `activate` of a `decision` ([Approvals](../../docs/policy.md#approvals)).

## The rules

`rules.json` holds a table for each resource. A signed-in caller reads and changes only the records they created, and an order has three more rows: every person reads and pays one;
`not-by-who-wrote-it` refuses the payment (the action `pay`) to whoever wrote the order or had an agent write it; and `paid-stays` refuses every edit and the delete of an order that is no longer `new` (`ship`
still works). A `new` order can also be cancelled, by whoever wrote it: no step leads back, so `cancel` is `HighImpact()` and a client asks the person first. A shipped one can come back: `return` takes the
reason (`return_reason`), which nothing else writes, because it is `Strict()`.

**No file is read to decide.** On the first start of the trial `openShop` in `dev.go` does what Alice would do on her first day, as Alice: it makes the rule of each resource, saves a version of it, and
puts that in force. From then on the rules are data in the database, which Alice and Bob change on the screen or through the API; a change of the file changes nothing there. An application of your own has no
such file: [an owner chooses the rules](../../docs/ui.md#choosing-who-may-use-a-resource), or an AI saves one and stops. The resources declare no rule of their own.

## The tests

This example is a module of its own. `go test ./...` runs against the PostgreSQL of `Z0_TEST_PG` (default `127.0.0.1:5464`):

- `readme_test.go` runs the commands of this page in an empty database;
- `demo_test.go` runs the payment: alice and alice-agent are refused alice's order on the route `POST /orders/{id}/pay`, a `PATCH` to `paid`, MCP's `run` and the missing control, and bob pays it. The status is
  `Strict`, so `pay` is the only way to `paid`: a create that is not `new`, a `PATCH` to `shipped` and a `ship` before the payment are refused. alice and her agent are refused every edit and the delete of
  the order bob paid. What alice-agent asks to put in force waits for a person;
- `golden_test.go` asks the same requests of every kind of caller (an owner, another person, an agent, a service, an unknown caller, no token) and compares the answers with `testdata/golden.txt`;
- `webui_test.go` uses the screens with a browser (`bin/check --web-e2e`).
