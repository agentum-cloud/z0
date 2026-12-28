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

(The pictures are of the rules of the tests, in which somebody gave each line a name of its own. The rule that Alice chooses below refuses her the same payment, and calls it "Not your own".)

## Run it

You need Go 1.27 and PostgreSQL 18 with its `psql`. In this folder of a clone of z0:

```sh
createdb orders
export DATABASE_URL=postgres://localhost/orders ORDERS_DEV_LOGIN=1 Z0_OWNER=alice,bob
go run . ddl | psql "$DATABASE_URL"
go run .
```

Open <http://localhost:8080/app> in Chrome or Firefox (Safari keeps no `Secure` cookie from `http://localhost`) and choose Alice.

**It is closed.** Nobody may use anything yet, not Alice either, until an owner has chosen who may do what. She is one (`Z0_OWNER`), so she chooses:

1. "Customers" is in the menu, "not open yet". Open it, and press "Choose who may use them".
2. Pick "Everybody together", and press "Next: read the rule". It says in sentences who may do what. Press "Put in force…", and "Put in force".
3. The same for "Orders", with one answer more: under "Who may pay?" pick "Somebody who did not write it".

Make a customer, then an order for them: the order has no "Pay". Sign out at the foot of the menu, be Bob, and open the order: he has "Pay". (Products are still closed. Choose for them when you want some.)

| File | What it is |
|---|---|
| `z0/schema/` | what a customer, a product and an order are, and what can happen to an order |
| `screens.go` | what z0 cannot know of the screens: the name of the app, the icons, the colours of a status ([z0 UI](../../docs/ui.md)) |
| `main.go` | the start of the program |
| `dev.go` | the trial login |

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

The answer is 403, and names the row that refused: `not-your-own`. `alice-agent`, Alice's AI, is refused too, and over MCP (`/mcp`) it is not offered the payment: what it writes is hers. Give the command `bob`, and the order is paid.

## Alice's AI asks to change the rule

The rule is data, so Alice's AI can write a version of it without the row `not-your-own`, and try to put it in force:

```sh
RULE=$(as alice-agent 'localhost:8080/decisions?resource=order' | jq -r '.items[0].id')
NOW=$(as alice-agent localhost:8080/decisions/$RULE | jq -r .active_version_id)
NEW=$(as alice-agent localhost:8080/decision_versions/$NOW |
  jq '{decision_id, reason: "Alice pays her orders herself", table: (.table | .rows |= map(select(.key != "not-your-own")))}' |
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

**An owner is not asked.** Alice may say yes to what her own AI asks for, and her screen tells her so. Alice and Bob are the owners of the rules (`Z0_OWNER`), and out of the box each of them can put in force, alone and in person, a version without `not-your-own`, and then pay their own
order. That a second person must say yes to that as well is a row too, on `activate` of a `decision` ([Approvals](../../docs/policy.md#approvals)).

## The rules

**They are data in the database, and no file of the program says one.** Alice and Bob change them on the screen or through the API, while it runs. [An owner chooses one of five](../../docs/ui.md#choosing-who-may-use-a-resource),
or has an AI write one, which stops before it is in force.

By the rule that Alice chose for the orders everybody who signs in reads, makes and changes one, and:

- `not-your-own` refuses the payment (the action `pay`) to whoever wrote the order or had an agent write it;
- an owner alone takes the other steps: `ship`, `cancel` and `return`. That is what was ticked;
- once an order is paid, shipped, cancelled or returned, nobody edits or deletes it: `paid-stays` and its like.

What an order is, whoever asks, is in `z0/schema/order.go`: a `new` one can be cancelled, and no step leads back, so `cancel` is `HighImpact()` and a client asks the person first. A shipped one can come back: `return` takes the
reason (`return_reason`), which nothing else writes, because it is `Strict()`.

## The tests

This example is a module of its own. `go test ./...` runs against the PostgreSQL of `Z0_TEST_PG` (default `127.0.0.1:5464`):

- `readme_test.go` runs the commands of this page in an empty database;
- `dev_test.go` holds that a new shop is closed to everybody, and that a second start changes nothing of what an owner chose;
- `demo_test.go` runs the payment, by rules that the tests' own Alice puts in force with the requests that a screen sends: alice and alice-agent are refused alice's order on the route `POST /orders/{id}/pay`, a `PATCH` to `paid`, MCP's `run` and the missing control, and bob pays it. The status is
  `Strict`, so `pay` is the only way to `paid`: a create that is not `new`, a `PATCH` to `shipped` and a `ship` before the payment are refused. alice and her agent are refused every edit and the delete of
  the order bob paid. What alice-agent asks to put in force waits for a person;
- `golden_test.go` asks the same requests of every kind of caller (an owner, another person, an agent, a service, an unknown caller, no token) and compares the answers with `testdata/golden.txt`;
- `webui_test.go` uses the screens with a browser (`bin/check --web-e2e`), and there Alice chooses by the steps above.
