// Command memberships serves teams, their memberships and the docs of a team: who is who is data of the application, and who may do what is
// data too: policy/seed.json, put in force at the first start.
package main

import (
	"fmt"
	"log"
	"os"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/examples/memberships/z0/schema"
)

//go:generate go tool z0 generate ./z0/schema

func main() {
	schemas, _, err := engine() // the resources and the three of the policy
	if err != nil {
		log.Fatal(err)
	}
	opts, err := options()
	if err != nil {
		fmt.Fprintln(os.Stderr, "memberships:", err)
		os.Exit(2)
	}
	z0.Run(schemas, opts...)
}

// engine is the resources and the options of the policy: the first start puts the tables of policy/seed.json in force, beside those of the
// decisions themselves, which the owners manage.
func engine() ([]z0.Interface, []z0.Option, error) {
	seed, err := os.ReadFile("policy/seed.json")
	if err != nil {
		return nil, nil, err
	}
	return schema.All, []z0.Option{z0.WithDecisionTables([]string{"admin"}), z0.WithSeed(seed)}, nil
}

// options is the engine (the first start puts policy/seed.json in force) and, only when MEMBERSHIPS_DEV_LOGIN is set, the trial login of dev.go.
func options() ([]z0.Option, error) {
	if os.Getenv("Z0_STORE") == "memory" {
		return nil, fmt.Errorf("the policy is read from policy/seed.json at the first start, and the memory store does not run the seed: every resource would be closed. Use PostgreSQL (DATABASE_URL, see README.md)")
	}
	_, opts, err := engine()
	if err != nil {
		return nil, err
	}
	if os.Getenv("MEMBERSHIPS_DEV_LOGIN") == "" {
		return opts, nil // no login: a request with no user is refused (put z0.WithAuth here in a real application)
	}
	login, err := trialLogin(os.Getenv("Z0_LISTEN"))
	if err != nil {
		return nil, err
	}
	return append(opts, login...), nil
}
