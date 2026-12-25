// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Command erp is the ERP acceptance build of z0 (the twenty cases of README.md): business modules under z0/app, each its
// schemas and its seed, and every rule of the business as data (tables, flows, SQL). The assembly is z0/app (app.go), which the tests share.
package main

import (
	"context"
	"encoding/hex"
	"fmt"
	"log"
	"os"
	"slices"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/mail"
	"github.com/agentum-cloud/z0/examples/erp/z0/app"
)

//go:generate go run github.com/agentum-cloud/z0/cmd/z0 generate ./z0/app/...

func main() {
	resource := os.Getenv("Z0_RESOURCE") // the address clients use: the audience of the tokens and the issuer
	if resource == "" {
		resource = "http://localhost:8080"
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, os.Getenv("DATABASE_URL")) // it connects at its first use: migrate and ddl never use it
	if err != nil {
		log.Fatal(err)
	}
	id, err := app.Identity(ctx, pool, resource)
	if err != nil {
		log.Fatal(err)
	}
	defer id.Close()
	opts := append(slices.Clone(app.Seed), app.Plugins(id, sender)...)
	if len(os.Args) > 1 && (os.Args[1] == "migrate" || os.Args[1] == "ddl") {
		z0.Run(app.Schemas(id), opts...) // they read the declarations only
		return
	}
	screens, err := app.Screens(id)
	if err != nil {
		log.Fatal(err)
	}
	z0.Run(app.Schemas(id), append(opts, screens, z0.WithPool(pool), z0.WithAuth(resource, id.Verify, id.Issuer()), kek())...)
}

// kek is the key encryption key of the app, 64 hex digits in APP_KEK: the provider's signing keys and the mailed codes are Secret fields, sealed
// at rest under it. Keep it out of git. A value that is not 64 hex digits, or none, is refused at the start of serve.
func kek() z0.Option {
	k, _ := hex.DecodeString(os.Getenv("APP_KEK")) // a value that is no hex is short of 32 bytes: WithKeyEncryptionKey refuses it
	return z0.WithKeyEncryptionKey(k)
}

// sender is the Transport of the mail plugin: it prints the message to the terminal of the app, a trial. A code is a password for ten minutes,
// so a real deployment sends mail (examples/identity has an SMTP Transport) and never prints.
func sender(_ context.Context, m mail.Message) error {
	_, err := fmt.Printf("mail to=%s purpose=%s code=%s\n", m.To, m.Purpose, m.Code)
	return err
}
