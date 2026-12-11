// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Command saas is a multi-org SaaS on z0: people sign up (contrib/identity), make an org and become its admin, invite others by address,
// and an org is an Immutable edge on every record, so an org sees its own and nothing else. There is no tenancy in core: who may do what
// is seed.json, put in force at the first start. The plan and the isolation matrix are in the hub's docs/trial-flow/saas-orgs-plan.md.
package main

import (
	"context"
	_ "embed"
	"fmt"
	"log"
	"os"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/audit"
	"github.com/agentum-cloud/z0/contrib/identity"
	"github.com/agentum-cloud/z0/examples/saas/z0/schema"
)

//go:generate go run github.com/agentum-cloud/z0/cmd/z0 generate ./z0/schema

// seed is who may do what, as permission tables (seed.json).
//
//go:embed seed.json
var seed []byte

// schemas are the resources of the app, the module's beside them.
func schemas() []z0.Interface {
	return append(schema.All, identity.APIKey{}, identity.SigningKey{}, identity.OAuthClient{}, identity.OAuthGrant{}, identity.Session{}, audit.Audit{})
}

func main() {
	opts := append(audit.Options(), z0.WithSeed(seed))
	if len(os.Args) > 1 && (os.Args[1] == "migrate" || os.Args[1] == "ddl") {
		z0.Run(schemas(), opts...) // they read the declarations only, and identity.New needs the tables they are about to make
		return
	}
	resource := os.Getenv("Z0_RESOURCE") // the address clients use: the audience of the tokens
	if resource == "" {
		resource = "http://localhost:8080"
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, os.Getenv("DATABASE_URL"))
	if err != nil {
		log.Fatal(err)
	}
	id, err := identity.New(ctx, pool, identity.Config{Prefix: "/auth", Resource: resource, SignupOpen: true, Sender: sender})
	if err != nil {
		log.Fatal(err)
	}
	defer id.Close()
	z0.Run(schemas(), append(append(id.Options(), opts...), z0.WithPool(pool), z0.WithAuth(resource, id.Verify, id.Issuer()))...)
}

// sender prints the code to the terminal of the app: a trial. A real app sends mail (examples/identity has an SMTP sender); a code is a
// password for ten minutes, so never print with a real deployment.
func sender(_ context.Context, m identity.Message) error {
	_, err := fmt.Printf("mail to=%s purpose=%s code=%s\n", m.To, m.Purpose, m.Code)
	return err
}
