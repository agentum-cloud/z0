# z0

z0 is an open-source, full-stack Go library for business applications on PostgreSQL.

Phase 1 is under way: declare resources and fields as plain Go structs and get a CRUD HTTP API, its OpenAPI 3.1
description and the PostgreSQL DDL.

```go
// schema/order.go
type Order struct{ z0.Schema }

func (Order) Fields() []z0.Field {
	return []z0.Field{z0.String("number").Unique().Filter(), z0.Int("total").Min(0).Optional()}
}

// main.go: schema.All is z0_gen.go, written by go generate
func main() { z0.Run(schema.All) }
```

A new resource is a new file in the schema package, then `go generate ./...` (the directive is
`//go:generate go run github.com/agentum-cloud/z0/cmd/z0 generate .`). In CI, `go generate ./... && git diff --exit-code`
fails when the list is out of date.

`Z0_STORE=memory go run ./examples/orders` runs a full example. `go test ./...` needs a
PostgreSQL 18 for the `postgres` tests (they are skipped without one; `Z0_TEST_PG` names it).

The package documentation (`go doc github.com/agentum-cloud/z0`) lists what a resource can declare. The specification is
still being written.
