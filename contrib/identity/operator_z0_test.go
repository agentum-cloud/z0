// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0"
)

// The operator's writes (AddUser, AddClient, SetClient, RotateClientSecret, ResetSecondFactor, `init --owner`): who they are as, what refuses
// them, and what no other principal can do whatever rows the application wrote.

const (
	operatorCreatesClients = `{"key":"operator-creates-clients","when":{"all":[{"field":"$request.action","eq":"create"},{"field":"$request.kind","eq":"person"},{"field":"$actor.id","eq":"cli"}]},"then":{"effect":"allow"}}`
	operatorPatchesClients = `{"key":"operator-patches-clients","when":{"all":[{"field":"$request.action","eq":"patch"},{"field":"$request.kind","eq":"person"},{"field":"$actor.id","eq":"cli"}]},"then":{"effect":"allow"}}`
)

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

// Every write of the operator is the write of the person named cli: the record says who created it and who changed it last, and what kind.
func TestEveryWriteOfTheOperatorIsThePersonCli(t *testing.T) {
	t.Parallel()
	pool := newDB(t, nil)
	operatorOnly(t, pool)
	ctx := context.Background()
	who := func(table, id string) (by, kind, upd string) {
		t.Helper()
		if err := pool.QueryRow(ctx, `SELECT created_by, created_kind, updated_by FROM `+table+` WHERE id::text = $1`, id).Scan(&by, &kind, &upd); err != nil {
			t.Fatal(err)
		}
		return
	}
	acct, err := AddUser(ctx, pool, "ann@example.com", "correct horse battery")
	if err != nil {
		t.Fatal(err)
	}
	if by, kind, _ := who("users", acct.ID); by != "cli" || kind != "person" {
		t.Errorf("AddUser: created by %q kind %q, want cli person", by, kind)
	}
	var cid string
	cid, _, err = AddClient(ctx, pool, ClientSpec{Name: "conf", RedirectURIs: []string{cb}, Scopes: []string{"a"}, Method: authBasic})
	if err != nil {
		t.Fatal(err)
	}
	var row string
	if err := pool.QueryRow(ctx, `SELECT id::text FROM oauth_clients WHERE client_id = $1`, cid).Scan(&row); err != nil {
		t.Fatal(err)
	}
	if by, kind, _ := who("oauth_clients", row); by != "cli" || kind != "person" {
		t.Errorf("AddClient: created by %q kind %q, want cli person", by, kind)
	}
	yes := true
	for name, call := range map[string]func() error{
		"SetClient":          func() error { return SetClient(ctx, pool, cid, ClientChange{Trusted: &yes}) },
		"RotateClientSecret": func() error { _, e := RotateClientSecret(ctx, pool, cid, time.Hour); return e },
	} {
		exec(t, pool, `UPDATE oauth_clients SET updated_by = 'x' WHERE id::text = $1`, row)
		if err := call(); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if _, _, upd := who("oauth_clients", row); upd != "cli" {
			t.Errorf("%s: updated by %q, want cli", name, upd)
		}
	}
	exec(t, pool, `INSERT INTO identity.mfa (user_id, sealed, confirmed_at) VALUES ($1, 'x', now())`, acct.ID)
	exec(t, pool, `UPDATE users SET mfa_confirmed_at = now(), updated_by = 'x' WHERE id::text = $1`, acct.ID)
	if id, err := ResetSecondFactor(ctx, pool, "ann@example.com"); err != nil || id != acct.ID {
		t.Fatalf("ResetSecondFactor: %q %v", id, err)
	}
	if _, _, upd := who("users", acct.ID); upd != "cli" {
		t.Errorf("ResetSecondFactor: updated by %q, want cli", upd)
	}
	if n := count(t, pool, `SELECT count(*) FROM users WHERE id::text = $1 AND mfa_confirmed_at IS NULL AND version = 2`, acct.ID); n != 1 {
		t.Errorf("ResetSecondFactor: the field is not cleared by a write of the user that moved its version")
	}
	if n := count(t, pool, `SELECT count(*) FROM identity.mfa WHERE user_id::text = $1`, acct.ID); n != 0 {
		t.Errorf("ResetSecondFactor left the factor: %d", n)
	}
}

// A row that denies the operator fails the command with the engine's error, and nothing is written: the rows are the application's word, the
// command has no way round them. A user and a client are made under rows that let the operator (the module's handler, for a user) create only;
// the patches and the reset of a factor then fail.
func TestADenyRowFailsTheOperatorLoudlyAndWritesNothing(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	t.Run("patches refused", func(t *testing.T) {
		pool := newDB(t, nil)
		rowsApp(t, pool, []string{moduleCreatesUser}, []string{operatorCreatesClients})
		acct, err := AddUser(ctx, pool, "ann@example.com", "correct horse battery")
		if err != nil {
			t.Fatal(err)
		}
		cid, _, err := AddClient(ctx, pool, ClientSpec{Name: "conf", RedirectURIs: []string{cb}, Scopes: []string{"a"}, Method: authBasic})
		if err != nil {
			t.Fatal(err)
		}
		exec(t, pool, `INSERT INTO identity.mfa (user_id, sealed, confirmed_at) VALUES ($1, 'x', now())`, acct.ID)
		exec(t, pool, `UPDATE users SET mfa_confirmed_at = now() WHERE id::text = $1`, acct.ID)
		yes := true
		for name, err := range map[string]error{
			"SetClient":          SetClient(ctx, pool, cid, ClientChange{Trusted: &yes}),
			"RotateClientSecret": func() error { _, e := RotateClientSecret(ctx, pool, cid, time.Hour); return e }(),
			"ResetSecondFactor":  func() error { _, e := ResetSecondFactor(ctx, pool, "ann@example.com"); return e }(),
		} {
			// the engine hides a record the rows do not let the principal change: the patch is "no such record" (the same answer as an absent one)
			if !errors.Is(err, z0.ErrForbidden) && !errors.Is(err, z0.ErrNotFound) {
				t.Errorf("%s under a row that denies it: %v, want the engine's refusal", name, err)
			}
		}
		if n := count(t, pool, `SELECT count(*) FROM oauth_clients WHERE client_id = $1 AND trusted AND version = 1 AND secret_previous IS NULL`, cid); n != 0 {
			t.Errorf("a refused write changed the client: %d", n)
		}
		if n := count(t, pool, `SELECT count(*) FROM identity.mfa WHERE user_id::text = $1`, acct.ID); n != 1 {
			t.Errorf("a refused reset took the factor: %d", n)
		}
		if n := count(t, pool, `SELECT count(*) FROM users WHERE id::text = $1 AND mfa_confirmed_at IS NOT NULL AND version = 1`, acct.ID); n != 1 {
			t.Errorf("a refused reset changed the user: %d", n)
		}
	})
	t.Run("creates refused", func(t *testing.T) {
		pool := newDB(t, nil)
		rowsApp(t, pool, nil, []string{operatorPatchesClients})
		if _, err := AddUser(ctx, pool, "ann@example.com", "correct horse battery"); !errors.Is(err, z0.ErrForbidden) {
			t.Errorf("AddUser under no row that lets it: %v, want z0.ErrForbidden", err)
		}
		if _, _, err := AddClient(ctx, pool, ClientSpec{Name: "conf", RedirectURIs: []string{cb}, Scopes: []string{"a"}}); !errors.Is(err, z0.ErrForbidden) {
			t.Errorf("AddClient under no row that lets it: %v, want z0.ErrForbidden", err)
		}
		if n := count(t, pool, `SELECT (SELECT count(*) FROM users) + (SELECT count(*) FROM identity.password) + (SELECT count(*) FROM oauth_clients)`); n != 0 {
			t.Errorf("a refused create wrote %d rows", n)
		}
	})
}

// The Hook of OAuthClient admits each value only the operator gives under the operator's key alone: a person, an agent and a service with
// rows that allow everything are refused, and so is a principal that is named cli (an application's own verifier could mint one): the row
// that names cli only lets a request reach the engine, the Hook is the guard. The control writes a client with none of the values.
func TestOnlyTheOperatorsKeyAdmitsTheOperatorOnlyValues(t *testing.T) {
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
		"an agent named cli": {Actor: "cli", Kind: z0.KindAgent},
		"a person via cli":   {Actor: "00000000-0000-4000-8000-0000000000a1", Kind: z0.KindPerson, Via: "cli"},
		"a person holding the key of another actor": {Actor: "00000000-0000-4000-8000-0000000000a1", Kind: z0.KindPerson},
	}
	for pname, p := range principals {
		c := ctx
		if strings.Contains(pname, "another actor") {
			c = context.WithValue(ctx, operatorKey{}, operatorActor) // the key is in ctx, the request is not the operator's: not admitted
		}
		err := z0.Do(c, z0.As(p), func(tx z0.Tx) error { _, e := tx.Create("oauth_client", base(nil)); return e })
		if named := p.Actor == operatorActor; named != (err != nil) { // the name is the operator's: every write of it with no key is refused, the control too
			t.Fatalf("%s: the control (a public client with none of the values): %v", pname, err)
		}
		for vname, extra := range values {
			before := count(t, pool, `SELECT count(*) FROM oauth_clients`)
			err := z0.Do(c, z0.As(p), func(tx z0.Tx) error { _, e := tx.Create("oauth_client", base(extra)); return e })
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
			t.Errorf("a person named cli patched a client with %s", vname)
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
		t.Errorf("%d clients carry a value only the operator gives", n)
	}
}

// The members of a user change only by the module's actions (Immutable) or the application's own SQL (HookSet): a principal named cli, or the
// person, with a row that lets it patch any user cannot change the second factor, the address or the credentials of anyone.
func TestAPrincipalNamedCliWithRowsPatchesNoProtectedFieldOfAUser(t *testing.T) {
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

// A refusal of the engine for a principal that is not the operator: Via, kind and actor each count in the row, so a person who acts via cli, an
// agent named cli and a service named cli are not the operator.
func TestOnlyAPersonNamedCliPassesTheOperatorsRows(t *testing.T) {
	t.Parallel()
	pool := newDB(t, nil)
	app := rowsApp(t, pool, nil, []string{operatorWritesClients})
	ctx := app.Context(context.Background())
	create := func(p z0.Principal) error {
		return z0.Do(ctx, z0.As(p), func(tx z0.Tx) error {
			_, e := tx.Create("oauth_client", map[string]any{"name": "c", "redirect_uris": []any{cb}, "allowed_scopes": "a", "kind_ceiling": "agent", "token_endpoint_auth_method": authNone, "pkce_required": true, "trusted": false})
			return e
		})
	}
	for name, p := range map[string]z0.Principal{
		"a person via cli":    {Actor: "00000000-0000-4000-8000-0000000000a1", Kind: z0.KindPerson, Via: "cli"},
		"an agent named cli":  {Actor: "cli", Kind: z0.KindAgent},
		"a service named cli": {Actor: "cli", Kind: z0.KindService},
		"a person named Cli":  {Actor: "Cli", Kind: z0.KindPerson},
	} {
		err := create(p)
		if p.Actor == operatorActor { // the name is the operator's: refused by the Hook before the rows are asked
			if err == nil || !strings.Contains(err.Error(), "the operator's") {
				t.Errorf("%s: %v, want the refusal of the name", name, err)
			}
		} else if !errors.Is(err, z0.ErrForbidden) {
			t.Errorf("%s: %v, want z0.ErrForbidden", name, err)
		}
	}
	if err := create(operator()); err == nil || !strings.Contains(err.Error(), "the operator's") { // the principal alone is not the operator: its command is
		t.Errorf("the principal of the operator with no key: %v, want the refusal of the name", err)
	}
	if _, _, err := AddClient(context.Background(), pool, ClientSpec{Name: "c", RedirectURIs: []string{cb}, Scopes: []string{"a"}, Method: authBasic}); err != nil {
		t.Errorf("the operator's command: %v", err)
	}
}

// A client that is named cli, or has the address cli among its names, is no actor: its client_id is made by z0, and a machine's actor is the
// id of a live user, which is a UUID.
func TestAClientOrAMachineNamedCliIsNoActor(t *testing.T) {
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

// `init --owner` makes a user only while the users table has no row at all; with one present it refuses with a clear error and writes nothing.
func TestInitOwnerMakesAUserOnlyInAnEmptyTable(t *testing.T) {
	t.Parallel()
	pool := newDB(t, nil)
	m := newModule(t, pool, nil)
	ctx := context.Background()
	signed(t, m, "ann@example.com", "correct horse battery", true)
	_, created, err := m.ownerLookup(ctx, "bob@example.com")
	if err == nil || created || !errors.Is(err, errOwnerNotFirst) || !strings.Contains(err.Error(), "no users at all") || !strings.Contains(err.Error(), "another owner was created first") {
		t.Errorf("init --owner with a new address and a user present: %v %v, want errOwnerNotFirst", created, err)
	}
	if n := count(t, pool, `SELECT count(*) FROM users`); n != 1 {
		t.Errorf("users after the refusal: %d, want 1", n)
	}
	if id, created, err := m.ownerLookup(ctx, "ann@example.com"); err != nil || created || id == "" {
		t.Errorf("the owner is a user that is there: %q %v %v", id, created, err)
	}
}

// AddUser of an address a live user has is ErrEmailTaken (the same user whatever the case): no password row is replaced, no second user made,
// and nothing but that error is returned (a command prints it; no engine error, no 5xx).
func TestAddUserOfATakenAddressIsEmailTaken(t *testing.T) {
	t.Parallel()
	pool := newDB(t, nil)
	operatorOnly(t, pool)
	ctx := context.Background()
	first, err := AddUser(ctx, pool, "ann@example.com", "correct horse battery")
	if err != nil {
		t.Fatal(err)
	}
	var hash string
	if err := pool.QueryRow(ctx, `SELECT hash FROM identity.password WHERE user_id::text = $1`, first.ID).Scan(&hash); err != nil {
		t.Fatal(err)
	}
	for _, email := range []string{"ann@example.com", "ANN@Example.com"} {
		if got, err := AddUser(ctx, pool, email, "another horse battery staple"); !errors.Is(err, ErrEmailTaken) || got.ID != "" {
			t.Errorf("AddUser of %s again: %+v %v, want ErrEmailTaken and no account", email, got, err)
		}
	}
	var again string
	if err := pool.QueryRow(ctx, `SELECT hash FROM identity.password WHERE user_id::text = $1`, first.ID).Scan(&again); err != nil || again != hash {
		t.Errorf("the password of the first user changed: %v", err)
	}
	if n := count(t, pool, `SELECT count(*) FROM users`); n != 1 {
		t.Errorf("users: %d, want 1", n)
	}
}
