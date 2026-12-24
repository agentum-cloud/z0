# orders

Customers, products and orders, served by `z0.Run`. Who may do what is data: `policy/seed.json` holds owner-only decision tables
(a signed-in caller reads and changes only the records they created), and three more rows for an order: every person reads and pays one,
the row `four-eyes` refuses the payment (the action `pay`) to whoever wrote the order or had an agent write it, and the row `paid-stays` refuses every edit
and the delete of an order that is no longer `new` (`ship` still works). A `new` order can also be cancelled, by whoever wrote it: no step leads back, so
`cancel` is `HighImpact()` and a client asks the person first. A shipped one can come back: `return` takes the reason (`return_reason`), which nothing else
writes, because it is `Strict()`. The first start puts them in force, beside the tables of the decisions
themselves, which `alice` and `bob` manage (`Z0_OWNER=alice,bob`; the tables are `z0.WithSeed`); after that a table is changed through the API, never by
editing the file again. The resources declare no rule of their own.

A row binds while its table is in force. Whoever may activate a table, here `alice` and `bob`, can put in force one without `four-eyes` and then pay their own
order; a second person for that change is a row too, on `activate` of a `decision` (`docs/policy.md`, "Approvals").

This example is a module of its own. The engine reads its seed from PostgreSQL, so `DATABASE_URL` must name a database.

```
createdb orders
DATABASE_URL=postgres://localhost/orders go run . ddl | psql orders
DATABASE_URL=postgres://localhost/orders go run .
```

There is no open mode: with nothing else set, a request with no user is refused, and so is every other.

## A trial login

To try the app by hand, set `ORDERS_DEV_LOGIN=1`. This is a TRIAL, never for a deployment: the bearer token is the user, `alice` or `bob` (both persons and
both owners of the decisions), or `alice-agent` (an AI agent acting for alice). The rows for alice match her agent too, so its token
holds only the scopes of the customers, the orders and the products, none of the policy. The login believes whatever the caller writes, so it refuses to start unless `Z0_LISTEN` is empty
or a loopback address, and it refuses every request from another machine and every request that carries `Forwarded`, `X-Forwarded-For` or `X-Real-IP`.
A proxy or a tunnel on this machine that adds none of them is not seen: never put one in front of it.
Put `z0.WithAuth` with a real verifier in `main.go` before you serve anyone.

```
ORDERS_DEV_LOGIN=1 DATABASE_URL=postgres://localhost/orders go run .
curl -H 'Authorization: Bearer alice' -H 'Content-Type: application/json' -d '{"name":"Acme"}' localhost:8080/customers
curl -H 'Authorization: Bearer bob' localhost:8080/customers   # bob sees none of alice's customers
```

`demo_test.go` runs the payment: alice and alice-agent are refused alice's order on the route `POST /orders/{id}/pay`, a `PATCH` to
`paid`, MCP's `run` and the missing control, and bob pays it. The status is `Strict`, so `pay` is the only way to `paid`: a create that is
not `new`, a `PATCH` to `shipped` and a `ship` before the payment are refused. alice-agent is refused a new version of the orders table, and
alice and her agent are refused every edit and the delete of the order bob paid.

`go test ./...` runs against the PostgreSQL of `Z0_TEST_PG` (default `127.0.0.1:5464`): `golden_test.go` asks the same requests of every kind of caller
(an owner, another person, an agent, a service, an unknown caller, no token) and compares the answers with `testdata/golden.txt`.
