// Command orders serves one resource, order, with its OpenAPI spec at /openapi.json.
// Run: Z0_STORE=memory go run ./examples/orders
package main

import (
	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/examples/orders/z0/schema"
)

func main() { z0.Run(schema.All) }
