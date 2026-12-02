# orders

Customers, products and orders, served by `z0.Run`. Who may do what is data: `policy/seed.json` holds the decision tables of the templates `z0/owner-only`
(a signed-in caller reads and changes only the records they created) and `z0/person-only` (only a person approves a change of the policy). The
first start puts it in force; after that the policy is changed through the API (`contrib/policy`), never by editing the file again. The resources
carry no rule of their own.

This example is a module of its own (it imports `contrib/policy`). The engine reads its seed from PostgreSQL: with `Z0_STORE=memory` the app refuses to start and says why.

```
createdb orders
DATABASE_URL=postgres://localhost/orders go run . ddl | psql orders
cat ../../contrib/policy/migrations/*.sql | psql orders
DATABASE_URL=postgres://localhost/orders go run .
```

There is no open mode: with nothing else set, a request with no user is refused, and so is every other.

## A trial login

To try the app by hand, set `ORDERS_DEV_LOGIN=1`. This is a TRIAL, never for a deployment: the bearer token is the user, `alice` or `bob` (both persons, so
either can approve a change of the policy), and the login believes whatever the caller writes. So it refuses to start unless `Z0_LISTEN` is empty
or a loopback address, and it refuses every request from another machine and every request that carries `Forwarded`, `X-Forwarded-For` or `X-Real-IP`.
Put `z0.WithAuth` with a real verifier in `main.go` before you serve anyone.

```
ORDERS_DEV_LOGIN=1 DATABASE_URL=postgres://localhost/orders go run .
curl -H 'Authorization: Bearer alice' -H 'Content-Type: application/json' -d '{"name":"Acme"}' localhost:8080/customers
curl -H 'Authorization: Bearer bob' localhost:8080/customers   # bob sees none of alice's customers
```

`go test ./...` runs against the PostgreSQL of `Z0_TEST_PG` (default `127.0.0.1:5464`): `golden_test.go` asks the same requests of every kind of caller
(an owner, another person, an agent, a service, an unknown caller, no token) and compares the answers with `testdata/golden.txt`, recorded from the Go
rule these resources had before their policy moved to data.
