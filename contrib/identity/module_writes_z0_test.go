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
	app, err := z0.New([]z0.Interface{User{}, OAuthClient{}, OAuthGrant{}}, z0.WithPool(pool), withHandler(z0.Handler{Name: moduleName}), z0.WithDecisionTables([]string{ownerID}),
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

// shippedClientTable is the seed entry of oauth_client of the example (examples/identity/testdata/seed.json): the rows a registrant meets.
func shippedClientTable(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("../../examples/identity/testdata/seed.json")
	if err != nil {
		t.Fatal(err)
	}
	var entries []map[string]json.RawMessage
	if err := json.Unmarshal(b, &entries); err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if string(e["resource"]) == `"oauth_client"` {
			out, _ := json.Marshal(e)
			return string(out)
		}
	}
	t.Fatal("the example's seed has no table of oauth_client")
	return ""
}

// registrantBody is a client a registrant may make (a public client of the ceiling agent), with extra values over it.
func registrantBody(extra map[string]any) map[string]any {
	r := map[string]any{"name": "c", "redirect_uris": []any{cb}, "allowed_scopes": "a", "kind_ceiling": "agent", "token_endpoint_auth_method": authNone, "pkce_required": true, "trusted": false}
	for k, v := range extra {
		r[k] = v
	}
	return r
}

// The floor of a registrant is the rows': under the shipped rows (the example's seed) a person and an agent are refused, one field at a time,
// each value that widens a client (trusted, PKCE off, a person ceiling, a secret, a resource, an actor, a way of authenticating but none), on a
// create (the row's conditions on the record) and on a patch of their own client (the row's `fields`). The control makes a client with none.
// A Secret never steers a row: a patch with secret or secret_previous* is refused by what the registrant's rows leave out of `fields`, a create by
// the Hook of the client (the members are the module's own write).
func TestARegistrantIsRefusedEachWideningFieldUnderTheShippedRows(t *testing.T) {
	t.Parallel()
	pool := newDB(t, nil)
	app, err := z0.New([]z0.Interface{User{}, OAuthClient{}, OAuthGrant{}}, z0.WithPool(pool), withHandler(z0.Handler{Name: moduleName}), z0.WithDecisionTables([]string{ownerID}),
		z0.WithSeed([]byte(`[`+userEntry(moduleWritesUser)+`,`+shippedClientTable(t)+`]`)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	ctx := app.Context(context.Background())
	values := map[string]map[string]any{
		"trusted":         {"trusted": true},
		"no PKCE":         {"pkce_required": false},
		"person ceiling":  {"kind_ceiling": "person"},
		"secret":          {"secret": secretDigestP + "00"},
		"auth method":     {"token_endpoint_auth_method": authBasic},
		"resource":        {"resource": "https://rs.example.com"},
		"actor":           {"actor": "00000000-0000-4000-8000-0000000000aa", "redirect_uris": []any{}, "token_endpoint_auth_method": authBasic}, // the Hook wants a machine confidential
		"secret_previous": {"secret_previous": "x", "secret_previous_until": "2030-01-01T00:00:00Z"},
	}
	for pname, p := range map[string]z0.Principal{
		"a person": {Actor: "00000000-0000-4000-8000-0000000000a1", Kind: z0.KindPerson},
		"an agent": {Actor: "00000000-0000-4000-8000-0000000000a2", Kind: z0.KindAgent, Via: "k"},
	} {
		var id string
		if err := z0.Do(ctx, z0.As(p), func(tx z0.Tx) error {
			rec, e := tx.Create("oauth_client", registrantBody(nil))
			if e == nil {
				id, _ = rec["id"].(string)
			}
			return e
		}); err != nil || id == "" {
			t.Fatalf("%s: the control (a public client with none of the values): %q %v", pname, id, err)
		}
		for vname, extra := range values {
			// no row can judge a Secret (L89, a Secret never steers a row, a create has no `fields`): the Hook of the client refuses those members
			// first, on a create and on a patch, so the refusal is the Hook's and not the rows' 403
			hookOnly := vname == "secret" || vname == "secret_previous"
			refusedRight := func(err error) bool {
				if hookOnly {
					return err != nil && !errors.Is(err, z0.ErrForbidden)
				}
				return errors.Is(err, z0.ErrForbidden)
			}
			before := count(t, pool, `SELECT count(*) FROM oauth_clients`)
			err := z0.Do(ctx, z0.As(p), func(tx z0.Tx) error { _, e := tx.Create("oauth_client", registrantBody(extra)); return e })
			if !refusedRight(err) || count(t, pool, `SELECT count(*) FROM oauth_clients`) != before {
				t.Errorf("%s created a client with %s: %v", pname, vname, err)
			}
			if vname == "actor" || vname == "auth method" {
				continue // immutable, or flipped: core and the Hook refuse them whatever the rows say
			}
			err = z0.Do(ctx, z0.As(p), func(tx z0.Tx) error { _, e := tx.Patch("oauth_client", id, extra); return e })
			if !refusedRight(err) {
				t.Errorf("%s patched their client with %s: %v", pname, vname, err)
			}
		}
		if err := z0.Do(ctx, z0.As(p), func(tx z0.Tx) error {
			_, e := tx.Patch("oauth_client", id, map[string]any{"name": "renamed"})
			return e
		}); err != nil {
			t.Errorf("%s: the control (a rename of their own client): %v", pname, err)
		}
	}
	if n := count(t, pool, `SELECT count(*) FROM oauth_clients WHERE trusted OR NOT pkce_required OR kind_ceiling = 'person' OR secret IS NOT NULL OR secret_previous IS NOT NULL OR resource IS NOT NULL OR actor IS NOT NULL OR token_endpoint_auth_method <> 'none'`); n != 0 {
		t.Errorf("%d clients carry a value only the module or an admin gives", n)
	}
}

// The secret of a client is the module's: a request that sets or changes secret, secret_previous or its end is refused whoever the rows let (the
// Hook of the client), while a patch that leaves them alone passes on a client that has a secret, and the module's own create (AddClient) sets one.
func TestOnlyTheModuleSetsTheSecretOfAClientWhateverTheRows(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := newDB(t, nil)
	app := rowsApp(t, pool, nil, []string{allowAllRow})
	cid, _, err := AddClient(ctx, pool, ClientSpec{Name: "conf", RedirectURIs: []string{cb}, Scopes: []string{"a"}, Method: authBasic})
	if err != nil {
		t.Fatal(err)
	}
	var id string
	if err := pool.QueryRow(ctx, `SELECT id::text FROM oauth_clients WHERE client_id = $1 AND secret IS NOT NULL`, cid).Scan(&id); err != nil {
		t.Fatalf("AddClient made no secret: %v", err)
	}
	p := z0.Principal{Actor: "00000000-0000-4000-8000-0000000000a1", Kind: z0.KindPerson}
	patch := func(body map[string]any) error {
		return z0.Do(app.Context(ctx), z0.As(p), func(tx z0.Tx) error { _, e := tx.Patch("oauth_client", id, body); return e })
	}
	if err := patch(map[string]any{"name": "renamed"}); err != nil {
		t.Errorf("a rename of a client that has a secret: %v", err)
	}
	for name, body := range map[string]map[string]any{
		"secret":                {"secret": secretDigestP + "00"},
		"secret_previous":       {"secret_previous": "x"},
		"secret_previous_until": {"secret_previous_until": "2030-01-01T00:00:00Z"},
	} {
		if err := patch(body); err == nil {
			t.Errorf("a patch with %s was admitted", name)
		}
	}
	if n := count(t, pool, `SELECT count(*) FROM oauth_clients WHERE secret = $1 OR secret_previous IS NOT NULL OR secret_previous_until IS NOT NULL`, secretDigestP+"00"); n != 0 {
		t.Errorf("%d clients took a secret from a request", n)
	}
}

// An app with no rows on oauth_client is closed: with no table, and with a table of no row, nobody makes a client, an admin of another app's
// rows and the module's handler included.
func TestAnAppWithNoRowsOnOAuthClientIsClosed(t *testing.T) {
	t.Parallel()
	for name, seed := range map[string]string{"no table": `[` + userEntry(moduleWritesUser) + `]`, "a table of no row": `[` + userEntry(moduleWritesUser) + `,` + clientEntry() + `]`} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			pool := newDB(t, nil)
			app, err := z0.New([]z0.Interface{User{}, OAuthClient{}, OAuthGrant{}}, z0.WithPool(pool), withHandler(z0.Handler{Name: moduleName}), z0.WithDecisionTables([]string{ownerID}), z0.WithSeed([]byte(seed)))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(app.Close)
			for _, p := range []z0.Principal{{Actor: adminActor, Kind: z0.KindPerson}, {Actor: "00000000-0000-4000-8000-0000000000a1", Kind: z0.KindAgent, Via: "k"}} {
				err := z0.Do(app.Context(context.Background()), z0.As(p), func(tx z0.Tx) error { _, e := tx.Create("oauth_client", registrantBody(nil)); return e })
				if !errors.Is(err, z0.ErrForbidden) {
					t.Errorf("%s made a client: %v", p.Actor, err)
				}
			}
			if _, _, err := AddClient(context.Background(), pool, ClientSpec{Name: "conf", RedirectURIs: []string{cb}, Scopes: []string{"a"}}); !errors.Is(err, z0.ErrForbidden) {
				t.Errorf("AddClient: %v", err)
			}
			if n := count(t, pool, `SELECT count(*) FROM oauth_clients`); n != 0 {
				t.Errorf("%d clients", n)
			}
		})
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
	app, err := z0.New([]z0.Interface{User{}, OAuthClient{}, OAuthGrant{}}, z0.WithPool(pool), withHandler(z0.Handler{Name: moduleName}), z0.WithDecisionTables([]string{ownerID}),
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
