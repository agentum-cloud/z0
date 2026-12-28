// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"context"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/identity"
	"github.com/agentum-cloud/z0/internal/platform/platformtest"
)

// startWithClient starts a provider with the edited table of oauth_client.
func startWithClient(t *testing.T, pool *pgxpool.Pool, clientEdit ...func([]identity.Row) []identity.Row) error {
	t.Helper()
	m, err := identity.New(context.Background(), pool, identity.Config{Prefix: "/auth", Resource: resource, Issuer: "http://localhost"}, identity.WithOwnClient("web"))
	if err != nil {
		t.Fatal(err)
	}
	identity.AtEnd(t, m.Close)
	seed := identity.RigSeed(m, map[string][]func([]identity.Row) []identity.Row{"oauth_client": clientEdit})
	app, err := identity.NewApp(m.Resources(), m.Plugin(), z0.WithPool(pool), platformtest.Fixture([]byte(seed)))
	if err == nil {
		app.Close()
	}
	return err
}

// The module reads a client as itself (check A of the consent's grant, the account page), so {oauth_client, get} is a Need of a provider's
// start: a table of oauth_client with no row for the module's get refuses the start, naming the resource and the get; with identity-reads-clients it starts.
func TestTheStartNeedsTheModulesGetOfOAuthClient(t *testing.T) {
	t.Parallel()

	err := startWithClient(t, identity.NewDB(t, nil), identity.Drop("identity-reads-clients"))
	if err == nil || !strings.Contains(err.Error(), "oauth_client") || !strings.Contains(err.Error(), "get") || !strings.Contains(err.Error(), "identity") {
		t.Fatalf("the start with no row for the module's get of a client: %v, want a refusal naming the handler, the resource oauth_client and the get", err)
	}
	if err := startWithClient(t, identity.NewDB(t, nil)); err != nil {
		t.Errorf("the start with identity-reads-clients: %v", err)
	}
}

func TestTheOwnClientNeedsTheModulesCreate(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func([]identity.Row) []identity.Row{
		"no create": identity.Drop("module-creates-clients"),
		"closed only": identity.Replace("module-creates-clients",
			`{"key":"module-creates-closed","when":{"all":[{"field":"$request.handler","eq":"identity"},{"field":"$request.action","eq":"create"},{"field":"signup_mode","eq":"closed"}]},"then":{"effect":"allow"}}`),
	} {
		pool := identity.NewDB(t, nil)
		if err := startWithClient(t, pool, change); err == nil || !strings.Contains(err.Error(), "web") {
			t.Errorf("%s: the start without the module's create: %v", name, err)
		}
		if clientsWhere(t, pool, "true") != 0 {
			t.Errorf("%s: the refused client was made", name)
		}
	}
}

func TestTheOwnClientNeedsAnIssuerAndAnID(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ issuer, id string }{
		{"", "web"}, {resource, ""}, {resource, "web/another"}, {resource, strings.Repeat("w", 65)},
	} {
		m, err := identity.New(t.Context(), nil, identity.Config{Prefix: "/auth", Resource: resource, Issuer: c.issuer}, identity.WithOwnClient(c.id))
		if m != nil {
			m.Close()
		}
		if err == nil || !strings.Contains(err.Error(), "WithOwnClient") {
			t.Errorf("issuer %q and client %q: %v", c.issuer, c.id, err)
		}
	}
}

func clientsWhere(t *testing.T, pool *pgxpool.Pool, where string, args ...any) (n int) {
	t.Helper()
	if err := pool.QueryRow(context.Background(), `SELECT count(*) FROM oauth_clients WHERE `+where, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// A static confidential client has no secret (the deploy holds none): a person with a row makes it through the API, it is shown once, and
// /token accepts it.
func TestAStaticConfidentialClientGetsItsSecretThroughTheAPI(t *testing.T) {
	t.Parallel()
	r := newSecretRig(t)
	if err := r.m.PutClient(identity.ClientSpec{ID: "seed-conf", Name: "Backend", RedirectURIs: []string{"https://app.example.com/cb"}, Scopes: []string{"notes:read"}, Method: "client_secret_basic", Signup: "closed"}); err != nil {
		t.Fatal(err)
	}
	_, tok := r.person(t, "ann@example.com")
	auth := []string{"Authorization", "Bearer " + tok}
	if n := r.rowsN(t, `SELECT count(*) FROM oauth_client_secrets`); n != 0 {
		t.Fatalf("the install made %d secrets: the deploy holds none", n)
	}
	var id string
	if err := r.pool.QueryRow(context.Background(), `SELECT id::text FROM oauth_clients WHERE client_id = 'seed-conf' AND source = 'static'`).Scan(&id); err != nil {
		t.Fatalf("the static client is not there: %v", err)
	}
	c, out, _ := r.do(t, "POST", "/oauth_client_secrets", "application/json", `{"oauth_client_id":"`+id+`"}`, auth...)
	secret := s(out, "secret")
	if c != 201 || secret == "" {
		t.Fatalf("a person makes the secret: %d %v", c, out)
	}
	if !r.authed(t, "seed-conf", secret) || r.authed(t, "seed-conf", secret+"x") {
		t.Error("the secret made through the API opens /token for the static client, and only the secret")
	}
}
