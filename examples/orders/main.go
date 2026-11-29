// Command orders serves the resources of its schema package.
package main

import (
	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/examples/orders/z0/schema"
)

//go:generate go tool z0 generate ./z0/schema

func main() { z0.Run(schema.All) }
