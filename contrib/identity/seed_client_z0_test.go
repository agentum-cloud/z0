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
)

// A static client is a seed record: {"name", "resource": "oauth_client", "record"} of z0.WithSeed, made once at the first install, in the
// declaration's transaction, as the identity module, and judged by the seed tables of the app. The deploy holds no secret: a confidential client's is
// made through the API.

// seedClient is the record of a static client with the sign-up mode given ("" gives none), a public client of one redirect address.
func seedClient(id, mode string) string {
	signup := ""
	if mode != "" {
		signup = `,"signup_mode":"` + mode + `"`
	}
	return `{"name":"` + id + `","resource":"oauth_client","record":{"client_id":"` + id + `","source":"static","name":"Web","redirect_uris":["https://app.example.com/cb"],"allowed_scopes":"notes:read"` + signup + `}}`
}

// startSeeded starts an app of a provider module on pool with the seed entries given, on the rig's tables whose table of oauth_client (the seed
// table the record is judged by) is edited as given; it closes it at once and returns the error of the start.
func startSeeded(t *testing.T, pool *pgxpool.Pool, entries []string, clientEdit ...func([]identity.Row) []identity.Row) error {
	t.Helper()
	m, err := identity.New(context.Background(), pool, identity.Config{Prefix: "/auth", Resource: resource, Issuer: "http://localhost"}, identity.WithScopes("notes:read"))
	if err != nil {
		t.Fatal(err)
	}
	identity.AtEnd(t, m.Close)
	seed := identity.RigSeed(m, map[string][]func([]identity.Row) []identity.Row{"oauth_client": clientEdit}, entries...)
	app, err := identity.NewApp(m.Resources(), m.Plugin(), z0.WithPool(pool), z0.WithSeed([]byte(seed)))
	if err == nil {
		app.Close()
	}
	return err
}

// The module reads a client as itself (check A of the consent's grant, the account page), so {oauth_client, get} is a Need of a provider's
// start: a table of oauth_client with no row for the module's get refuses the start, naming the resource and the get; with identity-reads-clients it starts.
func TestTheStartNeedsTheModulesGetOfOAuthClient(t *testing.T) {
	t.Parallel()
	entry := []string{seedClient("seed-need", "closed")}
	err := startSeeded(t, identity.NewDB(t, nil), entry, identity.Drop("identity-reads-clients"))
	if err == nil || !strings.Contains(err.Error(), "oauth_client") || !strings.Contains(err.Error(), "get") || !strings.Contains(err.Error(), "identity") {
		t.Fatalf("the start with no row for the module's get of a client: %v, want a refusal naming the handler, the resource oauth_client and the get", err)
	}
	if err := startSeeded(t, identity.NewDB(t, nil), entry); err != nil {
		t.Errorf("the start with identity-reads-clients: %v", err)
	}
}

func clientsWhere(t *testing.T, pool *pgxpool.Pool, where string, args ...any) (n int) {
	t.Helper()
	if err := pool.QueryRow(context.Background(), `SELECT count(*) FROM oauth_clients WHERE `+where, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// Go test 1: a seeded client is made at the first install as the module (source static, the client_id as given, the mode it names), and a later
// start does not make it again: what was changed since stands, and a client deleted since stays deleted. Law: Accounts.picked_mode_breaks.
func TestASeededClientIsMadeAtTheFirstInstallAndNeverAgain(t *testing.T) {
	t.Parallel()
	pool := identity.NewDB(t, nil)
	entries := []string{seedClient("seed-closed", "closed"), seedClient("seed-invite", "invitation_only"), seedClient("seed-open", "open")}
	if err := startSeeded(t, pool, entries); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"closed", "invitation_only", "open"} {
		if n := clientsWhere(t, pool, `client_id = $1 AND source = 'static' AND signup_mode = $2 AND version = 1`, "seed-"+strings.Replace(mode, "invitation_only", "invite", 1), mode); n != 1 {
			t.Errorf("the seeded client with the mode %s: %d rows as made, want 1", mode, n)
		}
	}
	if _, err := pool.Exec(context.Background(), `UPDATE oauth_clients SET name = 'Renamed here' WHERE client_id = 'seed-closed'; UPDATE oauth_clients SET deleted_at = now() WHERE client_id = 'seed-open'`); err != nil {
		t.Fatal(err)
	}
	if err := startSeeded(t, pool, entries); err != nil {
		t.Fatal(err)
	}
	if n := clientsWhere(t, pool, `true`); n != 3 {
		t.Errorf("a restart made a client again: %d rows, want 3", n)
	}
	if n := clientsWhere(t, pool, `client_id = 'seed-closed' AND name = 'Renamed here'`); n != 1 {
		t.Error("a restart changed the seeded client")
	}
	if n := clientsWhere(t, pool, `client_id = 'seed-open' AND deleted_at IS NOT NULL`); n != 1 {
		t.Error("a restart made a client deleted since live again")
	}
}

// Go test 3: a record the seed tables refuse (no row of the module's create, or a row that refuses its values), or whose mode is none there is, stops
// the first install, names the entry, and leaves no client behind. One with no sign-up mode is by invitation, and a row that admits another mode alone refuses it.
func TestASeededClientTheRowsOrTheHookRefuseStopsTheInstall(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		entry string
		edit  []func([]identity.Row) []identity.Row
	}{
		"no row for the module's create": {seedClient("seed-norow", "closed"), []func([]identity.Row) []identity.Row{identity.Drop("module-creates-clients")}},
		"a row that refuses the values": {seedClient("seed-values", "open"), []func([]identity.Row) []identity.Row{identity.Replace("module-creates-clients",
			`{"key":"module-creates-closed","when":{"all":[{"field":"$request.handler","eq":"identity"},{"field":"$request.action","eq":"create"},{"field":"signup_mode","eq":"closed"}]},"then":{"effect":"allow"}}`)}},
		"a mode that is none": {seedClient("seed-badmode", "sometimes"), nil},
		"no mode, where a row admits closed alone": {seedClient("seed-unsaid", ""), []func([]identity.Row) []identity.Row{identity.Replace("module-creates-clients",
			`{"key":"module-creates-closed","when":{"all":[{"field":"$request.handler","eq":"identity"},{"field":"$request.action","eq":"create"},{"field":"signup_mode","eq":"closed"}]},"then":{"effect":"allow"}}`)}},
	} {
		pool := identity.NewDB(t, nil)
		err := startSeeded(t, pool, []string{c.entry}, c.edit...)
		if id := strings.SplitN(strings.TrimPrefix(c.entry, `{"name":"`), `"`, 2)[0]; err == nil || !strings.Contains(err.Error(), id) {
			t.Errorf("%s: err = %v, want the install refused naming %s", name, err, id)
		}
		if n := clientsWhere(t, pool, `true`); n != 0 {
			t.Errorf("%s: the refused install left %d clients", name, n)
		}
	}
	pool := identity.NewDB(t, nil)
	if err := startSeeded(t, pool, []string{seedClient("seed-nomode", "")}); err != nil || clientsWhere(t, pool, `client_id = 'seed-nomode' AND signup_mode = 'invitation_only'`) != 1 {
		t.Errorf("a client of the deploy with no sign-up mode: %v", err)
	}
}

// Go test 4: a seeded confidential client has no secret (the deploy holds none): a person with a row makes it through the API, it is shown once, and
// /token accepts it.
func TestASeededConfidentialClientGetsItsSecretThroughTheAPI(t *testing.T) {
	t.Parallel()
	conf := `{"name":"seed-conf","resource":"oauth_client","record":{"client_id":"seed-conf","source":"static","name":"Backend","redirect_uris":["https://app.example.com/cb"],"allowed_scopes":"notes:read","token_endpoint_auth_method":"client_secret_basic","signup_mode":"closed"}}`
	r := newSecretRigWith(t, []z0.Option{z0.WithSeed([]byte("[" + conf + "]"))}, false)
	_, tok := r.person(t, "ann@example.com")
	auth := []string{"Authorization", "Bearer " + tok}
	if n := r.rowsN(t, `SELECT count(*) FROM oauth_client_secrets`); n != 0 {
		t.Fatalf("the install made %d secrets: the deploy holds none", n)
	}
	var id string
	if err := r.pool.QueryRow(context.Background(), `SELECT id::text FROM oauth_clients WHERE client_id = 'seed-conf' AND source = 'static'`).Scan(&id); err != nil {
		t.Fatalf("the seeded client is not there: %v", err)
	}
	c, out, _ := r.do(t, "POST", "/oauth_client_secrets", "application/json", `{"oauth_client_id":"`+id+`"}`, auth...)
	secret := s(out, "secret")
	if c != 201 || secret == "" {
		t.Fatalf("a person makes the secret: %d %v", c, out)
	}
	if !r.authed(t, "seed-conf", secret) || r.authed(t, "seed-conf", secret+"x") {
		t.Error("the secret made through the API opens /token for the seeded client, and only the secret")
	}
}
