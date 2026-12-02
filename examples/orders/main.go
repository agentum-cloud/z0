// Command orders serves the resources of its schema package. Who may do what is data: policy/seed.json, put in force at the first start.
package main

import (
	"fmt"
	"log"
	"os"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/policy"
	"github.com/agentum-cloud/z0/examples/orders/z0/schema"
)

//go:generate go tool z0 generate ./z0/schema

func main() {
	schemas, err := policy.Schemas(schema.All) // the resources and the four of the policy
	if err != nil {
		log.Fatal(err)
	}
	opts, err := options()
	if err != nil {
		fmt.Fprintln(os.Stderr, "orders:", err)
		os.Exit(2)
	}
	z0.Run(schemas, opts...)
}

// options is the engine (the first start puts policy/seed.json in force) and, only when ORDERS_DEV_LOGIN is set, the trial login of dev.go.
func options() ([]z0.Option, error) {
	if os.Getenv("Z0_STORE") == "memory" {
		return nil, fmt.Errorf("the policy is read from policy/seed.json at the first start, and the memory store does not run the seed: every resource would be closed. Use PostgreSQL (DATABASE_URL, see README.md)")
	}
	opts := policy.Options(policy.WithPopulation(people))
	if os.Getenv("ORDERS_DEV_LOGIN") == "" {
		return opts, nil // no login: a request with no user is refused (put z0.WithAuth here in a real application)
	}
	login, err := trialLogin(os.Getenv("Z0_LISTEN"))
	if err != nil {
		return nil, err
	}
	return append(opts, login...), nil
}
