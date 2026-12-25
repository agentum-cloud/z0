// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Package app is the ERP: the modules under it (one package each, with its schemas and its seed/*.json), listed by `z0 generate` in All and
// Seed (schemas_gen.go), and the platform beside them: the identity module as the authorization server, the mail, audit and settings plugins, and
// seed/identity.json, the tables of identity's resources and the two static clients. main.go and the tests (erptest) assemble the app here, so
// both run the same app.
package app

import (
	"context"
	"slices"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/audit"
	"github.com/agentum-cloud/z0/contrib/identity"
	"github.com/agentum-cloud/z0/contrib/mail"
	"github.com/agentum-cloud/z0/contrib/settings"
	"github.com/agentum-cloud/z0/contrib/ui"
	"github.com/agentum-cloud/z0/examples/erp/z0/app/finance"
	"github.com/agentum-cloud/z0/examples/erp/z0/app/ops"
)

// Identity is the identity module of the app on pool, the authorization server on at resource (Issuer): persons sign up through the static
// client erp-web, an agent acts for a person by a consent (a code grant of erp-assistant), and a standing agent signs in as its own user
// (client_credentials). Every operation of the app is a scope it may give.
func Identity(ctx context.Context, pool *pgxpool.Pool, resource string) (*identity.Identity, error) {
	scopes, err := z0.Scopes(slices.Concat(All, []z0.Interface{identity.User{}, identity.APIKey{}, identity.Invitation{}, identity.OAuthClient{}, identity.OAuthGrant{}, identity.Session{}}))
	if err != nil {
		return nil, err
	}
	return identity.New(ctx, pool, identity.Config{Prefix: "/auth", Resource: resource, Issuer: resource}, identity.WithScopes(scopes...), identity.WithAppName("ERP"))
}

// Schemas are the resources of the app: the modules' and identity's.
func Schemas(id *identity.Identity) []z0.Interface { return slices.Concat(All, id.Resources()) }

// Screens is z0 UI at /app, with the session of identity's sign-in, its sign-out and the page of the person's own account. It is given every resource
// of the app, for an edge of a module names identity's user; identity's own stand with core's in the group "System" of the menu.
func Screens(id *identity.Identity) (z0.Option, error) {
	u, err := ui.New(Schemas(id), ui.WithName("ERP"), ui.WithSystem(id.Resources()...), ui.WithSession(id.Session()), ui.WithLogout("/end_session"), ui.WithAccount("/account"))
	if err != nil {
		return nil, err
	}
	return u.Plugin(), nil
}

// Plugins are the plugins of the app: identity, the audit trail, the settings an owner changes, the mail, handed to send, and each module's that ships SQL or a handler. An app runs z0.Run(Schemas(id), Seed...,
// Plugins(id, send)...): Seed first, so a refusal at start counts its WithSeed from there.
func Plugins(id *identity.Identity, send mail.Transport) []z0.Option {
	_, mailPlugin := mail.New(send)
	return []z0.Option{id.Plugin(), audit.Plugin(), settings.Plugin(), mailPlugin, finance.Plugin(), ops.Plugin()}
}
