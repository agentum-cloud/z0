// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Command erp is the ERP acceptance build of z0 (the twenty cases of README.md): business modules under z0/app, each its
// schemas and its seed, and every rule of the business as data (tables, flows, SQL). The assembly is z0/app (app.go), which the tests share.
package main

import (
	"context"
	"encoding/hex"
	"log"
	"os"
	"slices"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/mail"
	"github.com/agentum-cloud/z0/examples/erp/z0/app"
)

//go:generate go run github.com/agentum-cloud/z0/cmd/z0 generate ./z0/app/...

func main() {
	resource := env("Z0_RESOURCE", "http://localhost:8080") // the address clients use: the audience of the tokens and the issuer
	id, err := app.Identity(context.Background(), resource)
	if err != nil {
		log.Fatal(err)
	}
	// with neither variable set it is the Mailpit of the compose.yaml of z0; the staff join through the client erp-web of seed/identity.json
	send, err := mail.SMTP(env("SMTP_URL", "smtp://127.0.0.1:1025"), env("MAIL_FROM", "ERP <noreply@example.test>"), id.MailText("erp-web"))
	if err != nil {
		log.Fatal(err)
	}
	screens, err := app.Screens(id)
	if err != nil {
		log.Fatal(err)
	}
	z0.Run(app.All, slices.Concat(app.Seed, app.Plugins(id, send), kek(), []z0.Option{screens, z0.WithAuth(resource, id.Verify, id.Issuer())})...)
}

// kek is the key encryption key of the app, 64 hex digits in APP_KEK: the provider's signing keys and the mailed codes are Secret fields, sealed
// at rest under it. Keep it out of git. With none the start of serve is refused, and ddl, which seals nothing, runs. A value that is not 64 hex
// digits is refused by every command.
func kek() []z0.Option {
	v := os.Getenv("APP_KEK")
	if v == "" {
		return nil
	}
	k, _ := hex.DecodeString(v) // a value that is no hex is short of 32 bytes: WithKeyEncryptionKey refuses it
	return []z0.Option{z0.WithKeyEncryptionKey(k)}
}

func env(name, def string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return def
}
