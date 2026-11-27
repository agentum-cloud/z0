# z0

z0 is an open-source, full-stack Go library for business applications on PostgreSQL.

Phase 1 is under way: declare resources and fields as plain Go structs and get a CRUD HTTP API, its OpenAPI 3.1
description and the PostgreSQL DDL.

```go
orders := []z0.Resource{{
	Name: "order", Plural: "orders",
	Fields: []z0.Field{
		{Name: "number", Type: z0.String, Unique: true, Filter: true},
		{Name: "total", Type: z0.Int, Optional: true, Filter: true},
		{Name: "contact", Type: z0.Email, Optional: true},
	},
}}
api, _ := z0.Handler(orders, z0.NewMemoryStore(orders...)) // or postgres.New(pool, orders)
spec, _ := z0.OpenAPI(orders)
ddl, _ := z0.SQL(orders)
```

`go run ./examples/orders [-db postgres://user:pass@host:port/dbname]` runs a full example. `go test ./...` needs a
PostgreSQL 18 for the `postgres` tests (they are skipped without one; `Z0_TEST_PG` names it).

The package documentation (`go doc github.com/agentum-cloud/z0`) lists what a resource can declare. The specification is
still being written.
