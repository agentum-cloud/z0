// Command orders serves two resources, order and product, with its OpenAPI spec at /openapi.json.
//
// On a memory store (data lost at exit): Z0_STORE=memory go run ./examples/orders
//
// On PostgreSQL: print the tables with `go run ./examples/orders ddl`, apply them with your own tool
// (psql, or `migrate diff NAME` into a directory), then DATABASE_URL=postgres://... go run ./examples/orders.
// The program checks the database against the declarations at start and refuses to serve when a table
// or column is missing, saying what to run. `go run ./examples/orders` with neither variable set exits 1.
package main

import (
	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/examples/orders/z0/schema"
)

func main() { z0.Run(schema.All) }
