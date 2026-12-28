// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Package app is the ERP: the modules under it (one package each, with its schemas and its seed/*.json), listed by `z0 generate` in All and
// Seed (schemas_gen.go), and the platform beside them: the identity module as the authorization server, the mail, audit and settings plugins, and
// seed/identity.json, the three static clients and the rows the ERP adds to the tables that come with identity and mail: what its flows and its staff do to an
// account, an agent's consent, the names of the clients. main.go and the tests (erptest) assemble the app here, so
// both run the same app.
package app

import (
	"context"
	"slices"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/audit"
	"github.com/agentum-cloud/z0/contrib/identity"
	"github.com/agentum-cloud/z0/contrib/mail"
	"github.com/agentum-cloud/z0/contrib/settings"
	"github.com/agentum-cloud/z0/examples/erp/z0/app/finance"
	"github.com/agentum-cloud/z0/examples/erp/z0/app/ops"
)

// Identity is the identity module of the app, the authorization server on at resource (Issuer): persons sign up through the static
// client erp-web, an agent acts for a person by a consent (a code grant of erp-assistant), and a standing agent signs in as its own user
// (client_credentials). Every operation of the app is a scope it may give.
func Identity(ctx context.Context, resource string) (*identity.Identity, error) {
	return identity.New(ctx, nil, identity.Config{Prefix: "/auth", Resource: resource, Issuer: resource}, identity.WithAppName("ERP"))
}

// Schemas are the resources of the app and identity's, for the screens and a test that names one: z0.Run takes All, and identity's come with its plugin.
func Schemas(id *identity.Identity) []z0.Interface { return slices.Concat(All, id.Resources()) }

// Plugins are the plugins of the app: identity, the audit trail, whose triggers z0/trail prints, the settings an owner changes, the mail, handed to send, and each module's that ships SQL or a handler. An app runs z0.Run(All, Seed...,
// Plugins(id, send)...): Seed first, so a refusal at start counts its WithSeed from there.
func Plugins(id *identity.Identity, send mail.Transport) []z0.Option {
	_, mailPlugin := mail.New(send)
	return []z0.Option{id.Plugin(), audit.Plugin(audit.Of(All)), settings.Plugin(), mailPlugin, finance.Plugin(), ops.Plugin()}
}
