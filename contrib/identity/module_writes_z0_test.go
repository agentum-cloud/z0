// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0"
)

// The module's own writes (the fixtures AddUser and AddClient, one Do of its handler): what the rows judge, and what no other principal can do
// whatever rows the application wrote.

const patchesClients = `{"key":"patches-clients","when":{"all":[{"field":"$request.action","eq":"patch"},{"field":"$request.kind","eq":"person"},{"field":"$actor.id","eq":"00000000-0000-4000-8000-0000000000ad"}]},"then":{"effect":"allow"}}`

// rowsApp puts the given rows of the user and of the client in force over pool (a seed is taken at the first start of a database) and returns
// the app, open until the test ends: what the rows say is all that judges a write of it.
func rowsApp(t *testing.T, pool *pgxpool.Pool, userRows, clientRows []string) *z0.App {
	t.Helper()
	app, err := z0.New([]z0.Interface{User{}, OAuthClient{}, OAuthGrant{}}, z0.WithPool(pool), z0.WithDecisionTables([]string{ownerID}),
		z0.WithSeed([]byte(`[`+userEntry(userRows...)+`,`+clientEntry(clientRows...)+`]`)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	return app
}

// ownerID owns the decision tables of the rows of these tests (the id operatorOnly uses); allowAllRow lets every request.
const (
	ownerID     = "00000000-0000-4000-8000-00000000000a"
	allowAllRow = `{"key":"all","when":{"field":"$request.action","ne":null},"then":{"effect":"allow"}}`
)

// A row that denies the module's create fails it with the engine's error, and nothing is written: the rows are the application's word.
func TestARowThatDeniesTheModulesCreateFailsAndWritesNothing(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := newDB(t, nil)
	rowsApp(t, pool, nil, []string{patchesClients})
	if _, err := AddUser(ctx, pool, "ann@example.com", "correct horse battery"); !errors.Is(err, z0.ErrForbidden) {
		t.Errorf("AddUser under no row that lets it: %v, want z0.ErrForbidden", err)
	}
	if _, _, err := AddClient(ctx, pool, ClientSpec{Name: "conf", RedirectURIs: []string{cb}, Scopes: []string{"a"}}); !errors.Is(err, z0.ErrForbidden) {
		t.Errorf("AddClient under no row that lets it: %v, want z0.ErrForbidden", err)
	}
	if n := count(t, pool, `SELECT (SELECT count(*) FROM users) + (SELECT count(*) FROM identity.password) + (SELECT count(*) FROM oauth_clients)`); n != 0 {
		t.Errorf("a refused create wrote %d rows", n)
	}
}

// The Hook of OAuthClient admits each value only the module gives under its own write: a person, an agent and a service with rows that allow
// everything are refused. The control writes a client with none of the values.
func TestOnlyTheModulesOwnWriteAdmitsTheElevatingValues(t *testing.T) {
	t.Parallel()
	pool := newDB(t, nil)
	app := rowsApp(t, pool, []string{allowAllRow}, []string{allowAllRow})
	ctx := app.Context(context.Background())
	base := func(extra map[string]any) map[string]any {
		r := map[string]any{"name": "c", "redirect_uris": []any{cb}, "allowed_scopes": "a", "kind_ceiling": "agent", "token_endpoint_auth_method": authNone, "pkce_required": true, "trusted": false}
		for k, v := range extra {
			r[k] = v
		}
		return r
	}
	values := map[string]map[string]any{
		"trusted":         {"trusted": true},
		"no PKCE":         {"pkce_required": false, "token_endpoint_auth_method": authBasic, "secret": secretDigestP + "00"},
		"person ceiling":  {"kind_ceiling": "person"},
		"secret":          {"secret": secretDigestP + "00"},
		"auth method":     {"token_endpoint_auth_method": authBasic},
		"resource":        {"resource": "https://rs.example.com", "token_endpoint_auth_method": authBasic},
		"actor":           {"actor": "00000000-0000-4000-8000-0000000000aa"},
		"secret_previous": {"secret_previous": "x", "secret_previous_until": "2030-01-01T00:00:00Z"},
	}
	principals := map[string]z0.Principal{
		"a person":           {Actor: "00000000-0000-4000-8000-0000000000a1", Kind: z0.KindPerson},
		"an agent":           {Actor: "00000000-0000-4000-8000-0000000000a1", Kind: z0.KindAgent, Via: "k"},
		"a service":          {Actor: "00000000-0000-4000-8000-0000000000a1", Kind: z0.KindService},
		"a person named cli": {Actor: "cli", Kind: z0.KindPerson},
	}
	for pname, p := range principals {
		if err := z0.Do(ctx, z0.As(p), func(tx z0.Tx) error { _, e := tx.Create("oauth_client", base(nil)); return e }); err != nil {
			t.Fatalf("%s: the control (a public client with none of the values): %v", pname, err)
		}
		for vname, extra := range values {
			before := count(t, pool, `SELECT count(*) FROM oauth_clients`)
			err := z0.Do(ctx, z0.As(p), func(tx z0.Tx) error { _, e := tx.Create("oauth_client", base(extra)); return e })
			if err == nil || count(t, pool, `SELECT count(*) FROM oauth_clients`) != before {
				t.Errorf("%s created a client with %s: %v", pname, vname, err)
			}
		}
	}
	// a patch of the same values on a client the control made
	var row string
	if err := pool.QueryRow(context.Background(), `SELECT id::text FROM oauth_clients LIMIT 1`).Scan(&row); err != nil {
		t.Fatal(err)
	}
	for vname, extra := range values {
		patch := map[string]any{}
		for k, v := range extra {
			if k != "token_endpoint_auth_method" || vname == "auth method" {
				patch[k] = v
			}
		}
		err := z0.Do(ctx, z0.As(z0.Principal{Actor: "cli", Kind: z0.KindPerson}), func(tx z0.Tx) error { _, e := tx.Patch("oauth_client", row, patch); return e })
		if err == nil {
			t.Errorf("a person patched a client with %s", vname)
		}
	}
	// the id and the source are never the API's word: a create that names them is made with the id z0 gives and the source api
	err := z0.Do(ctx, z0.As(z0.Principal{Actor: "00000000-0000-4000-8000-0000000000a1", Kind: z0.KindPerson}), func(tx z0.Tx) error {
		_, e := tx.Create("oauth_client", base(map[string]any{"source": sourceStatic, "client_id": "cli"}))
		return e
	})
	if err != nil {
		t.Fatal(err)
	}
	if n := count(t, pool, `SELECT count(*) FROM oauth_clients WHERE trusted OR NOT pkce_required OR kind_ceiling = 'person' OR secret IS NOT NULL OR resource IS NOT NULL OR actor IS NOT NULL OR source = 'static' OR client_id = 'cli'`); n != 0 {
		t.Errorf("%d clients carry a value only the module gives", n)
	}
}

// No row grants rights to an actor name: under the shipped rows (testdata/tables.json) a person whose actor is the string cli (an outside
// subject, anyone) creates no client, and the admin the file names does.
func TestAPersonNamedCliCreatesNoClientUnderTheShippedRows(t *testing.T) {
	t.Parallel()
	tables, err := os.ReadFile("testdata/tables.json")
	if err != nil {
		t.Fatal(err)
	}
	var entries []map[string]json.RawMessage
	if err := json.Unmarshal(tables, &entries); err != nil {
		t.Fatal(err)
	}
	var clientTable json.RawMessage
	for _, e := range entries {
		if string(e["name"]) == `"oauth_client"` {
			clientTable, _ = json.Marshal(e)
		}
	}
	pool := newDB(t, nil)
	app, err := z0.New([]z0.Interface{User{}, OAuthClient{}, OAuthGrant{}}, z0.WithPool(pool), z0.WithDecisionTables([]string{ownerID}),
		z0.WithSeed([]byte(`[`+userEntry(moduleWritesUser)+`,`+string(clientTable)+`]`)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	create := func(actor string) error {
		return z0.Do(app.Context(context.Background()), z0.As(z0.Principal{Actor: actor, Kind: z0.KindPerson}), func(tx z0.Tx) error {
			_, e := tx.Create("oauth_client", map[string]any{"name": "c", "redirect_uris": []any{cb}, "allowed_scopes": "a", "kind_ceiling": "agent", "token_endpoint_auth_method": authNone, "pkce_required": true, "trusted": false})
			return e
		})
	}
	if err := create("cli"); !errors.Is(err, z0.ErrForbidden) {
		t.Errorf("a person named cli creates a client: %v, want z0.ErrForbidden", err)
	}
	if err := create(adminActor); err != nil {
		t.Errorf("the admin of the shipped rows creates a client: %v", err)
	}
}

// The members of a user change only by the module's actions (Immutable) or the application's own SQL (HookSet): a principal with a row that
// lets it patch any user cannot change the second factor, the address or the credentials of anyone.
func TestAPrincipalWithRowsPatchesNoProtectedFieldOfAUser(t *testing.T) {
	t.Parallel()
	pool := newDB(t, nil)
	app := rowsApp(t, pool, []string{allowAllRow}, []string{allowAllRow})
	ctx := context.Background()
	acct, err := AddUser(ctx, pool, "ann@example.com", "correct horse battery")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"mfa_confirmed_at", "email_verified_at", "credentials_changed_at", "disabled_at", "external_id", "email", "email_key"} {
		for _, p := range []z0.Principal{{Actor: "cli", Kind: z0.KindPerson}, {Actor: acct.ID, Kind: z0.KindPerson}} {
			var v any = time.Now().UTC().Format(time.RFC3339Nano)
			if f == "external_id" || f == "email" || f == "email_key" {
				v = "x@example.com"
			}
			err := z0.Do(app.Context(ctx), z0.As(p), func(tx z0.Tx) error { _, e := tx.Patch("user", acct.ID, map[string]any{f: v}); return e })
			if err == nil {
				t.Errorf("%s patched %s of a user with no key of the module", p.Actor, f)
			}
		}
	}
}

// A machine's actor is the id of a live user, never a name: a client named cli gets the id z0 makes, a machine whose actor is cli is refused.
func TestAMachineActorIsALiveUser(t *testing.T) {
	t.Parallel()
	pool := newDB(t, nil)
	operatorOnly(t, pool)
	ctx := context.Background()
	id, secret, err := AddClient(ctx, pool, ClientSpec{Name: "cli", RedirectURIs: []string{cb}, Scopes: []string{"a"}, Method: authBasic})
	if err != nil || secret == "" || id == "cli" || len(id) < 24 {
		t.Fatalf("a client named cli: %q %v", id, err)
	}
	if _, _, err := AddClient(ctx, pool, ClientSpec{Name: "m", Scopes: []string{"a"}, Method: authBasic, Actor: "cli"}); !errors.Is(err, errActorNotLive) {
		t.Errorf("a machine whose actor is cli: %v, want errActorNotLive", err)
	}
}
