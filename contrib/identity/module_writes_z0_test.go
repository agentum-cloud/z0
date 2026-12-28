// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/internal/platform/platformtest"
)

// The module's own writes (the fixtures AddUser and AddClient, one Do of its handler): what the rows judge, and what no other principal can do
// whatever rows the application wrote.

const patchesClients = `{"key":"patches-clients","when":{"all":[{"field":"$request.action","eq":"patch"},{"field":"$request.kind","eq":"person"},{"field":"$actor.id","eq":"00000000-0000-4000-8000-0000000000ad"}]},"then":{"effect":"allow"}}`

// rowsApp puts the given rows of the user and of the client in force over pool (a seed is taken at the first start of a database) and returns
// the app, open until the test ends: what the rows say is all that judges a write of it.
func rowsApp(t *testing.T, pool *pgxpool.Pool, userRows, clientRows []string) *z0.App {
	t.Helper()
	app, err := NewApp([]z0.Interface{User{}, OAuthClient{}, OAuthGrant{}}, z0.WithPool(pool), withHandler(z0.Handler{Name: handlerName}),
		platformtest.Fixture([]byte(`[`+userEntry(userRows...)+`,`+clientEntry(clientRows...)+`]`)))
	if err != nil {
		t.Fatal(err)
	}
	AtEnd(t, app.Close)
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
	if n := count(t, pool, `SELECT (SELECT count(*) FROM users) + (SELECT count(*) FROM password) + (SELECT count(*) FROM oauth_clients)`); n != 0 {
		t.Errorf("a refused create wrote %d rows", n)
	}
}

// exampleClientTable is the seed entry of oauth_client of the example (examples/identity/testdata/provider.json), read from its copy
// testdata/example_oauth_client.json (held to it by TestTheTestdataCopiesAreTheExamples): the rows a registrant meets.
func exampleClientTable(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("testdata/example_oauth_client.json")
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
	r := map[string]any{"name": "c", "redirect_uris": []any{cb}, "allowed_scopes": "a", "kind_ceiling": "agent", "token_endpoint_auth_method": authNone, "pkce_required": true, "trusted": false, "signup_mode": signupModeClosed}
	for k, v := range extra {
		r[k] = v
	}
	return r
}

// The floor of a registrant is the rows': under the rig's rows (the example's seed) a person and an agent are refused, one field at a time,
// each value that widens a client (trusted, PKCE off, a person ceiling, a resource, an actor, a way of authenticating but none), on a
// create (the row's conditions on the record) and on a patch of their own client (the row's `fields`). The control makes a client with none.
// The secret is not a member of the client (it is the row of oauth_client_secret: client_secret_z0_test.go).
func TestARegistrantIsRefusedEachWideningFieldUnderTheExamplesRows(t *testing.T) {
	t.Parallel()
	pool := newDB(t, nil)
	app, err := NewApp([]z0.Interface{User{}, OAuthClient{}, OAuthGrant{}}, z0.WithPool(pool), withHandler(z0.Handler{Name: handlerName}),
		platformtest.Fixture([]byte(`[`+userEntry(moduleWritesUser)+`,`+exampleClientTable(t)+`]`)))
	if err != nil {
		t.Fatal(err)
	}
	AtEnd(t, app.Close)
	ctx := app.Context(context.Background())
	values := map[string]map[string]any{
		"trusted":        {"trusted": true},
		"no PKCE":        {"pkce_required": false},
		"person ceiling": {"kind_ceiling": "person"},
		"auth method":    {"token_endpoint_auth_method": authBasic},
		"resource":       {"resource": "https://rs.example.com"},
		"actor":          {"actor_id": "00000000-0000-4000-8000-0000000000aa", "redirect_uris": []any{}, "token_endpoint_auth_method": authBasic}, // the Hook wants a machine confidential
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
			refusedRight := func(err error) bool { // a resource on a public client is the Hook's refusal (invalid_resource), which comes before the rows
				return errors.Is(err, z0.ErrForbidden) || vname == "resource" && err != nil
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
	if n := count(t, pool, `SELECT count(*) FROM oauth_clients WHERE trusted OR NOT pkce_required OR kind_ceiling = 'person' OR resource IS NOT NULL OR actor_id IS NOT NULL OR token_endpoint_auth_method <> 'none'`); n != 0 {
		t.Errorf("%d clients carry a value only the module or an admin gives", n)
	}
}

// OAuthSpec.trusted_is_operator and person_ceiling_by_rows, the positive half of the test above: a PATCH that a row admits
// (patchesClients: the administrator, a person) sets trusted, then kind_ceiling person, on a client that registered itself (source dynamic), and
// each takes effect. Trusted, the client gets a trusted client's early answer: a visitor's request error is kept for after the login, where it was a page. With
// a person ceiling, a person's consent is given at the person kind, where it was agent.
func TestAPatchTheRowsAdmitWidensADynamicClient(t *testing.T) {
	t.Parallel()
	pool := newDB(t, nil)
	app := rowsApp(t, pool, nil, []string{patchesClients})
	ctx := app.Context(context.Background())
	m := provider(t, pool, "https://id.example.com")
	c := newClient(t, pool, func(o *cOpts) { o.source, o.ceiling = sourceDynamic, "agent" })
	var rowID string
	if err := pool.QueryRow(ctx, `SELECT id::text FROM oauth_clients WHERE client_id = $1`, c.id).Scan(&rowID); err != nil {
		t.Fatal(err)
	}
	read := func() client {
		t.Helper()
		cl, found, err := readClient(ctx, pool, c.id)
		if err != nil || !found {
			t.Fatalf("the client: %v %v", found, err)
		}
		return cl
	}
	visitorError := func() *httptest.ResponseRecorder { // a request error of nobody signed in, judged against the client read now
		w := httptest.NewRecorder()
		m.requestError(w, httptest.NewRequest("GET", "/authorize", nil), read(), false, url.Values{"redirect_uri": {cb}, "state": {"st-1"}}, "request_not_supported", "")
		return w
	}
	patch := func(set map[string]any) {
		t.Helper()
		admin := z0.Principal{Actor: "00000000-0000-4000-8000-0000000000ad", Kind: z0.KindPerson}
		if err := z0.Do(ctx, z0.As(admin), func(tx z0.Tx) error { _, e := tx.Patch("oauth_client", rowID, set); return e }); err != nil {
			t.Fatalf("the administrator's patch %v: %v", set, err)
		}
	}
	if w := visitorError(); w.Code != http.StatusBadRequest || w.Header().Get("Location") != "" {
		t.Fatalf("the control, the dynamic client before the patch: %d %v, want the page", w.Code, w.Header())
	}
	if k := consentKind(read(), z0.KindPerson); k != z0.KindAgent {
		t.Fatalf("the control, a person's consent at the dynamic client: %v, want agent", k)
	}
	patch(map[string]any{"trusted": true})
	if w := visitorError(); w.Code != http.StatusSeeOther || !strings.HasPrefix(w.Header().Get("Location"), loginPath+"?request=") {
		t.Errorf("a visitor's request error at the client made trusted: %d %v, want the login page first", w.Code, w.Header())
	}
	patch(map[string]any{"kind_ceiling": "person"})
	if k := consentKind(read(), z0.KindPerson); k != z0.KindPerson {
		t.Errorf("a person's consent at the client given a person ceiling: %v, want person", k)
	}
	if n := count(t, pool, `SELECT count(*) FROM oauth_clients WHERE client_id = '`+c.id+`' AND trusted AND kind_ceiling = 'person' AND source = 'dynamic'`); n != 1 {
		t.Errorf("the stored client: %d rows trusted with a person ceiling, want 1", n)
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
			app, err := NewApp([]z0.Interface{User{}, OAuthClient{}, OAuthGrant{}}, z0.WithPool(pool), withHandler(z0.Handler{Name: handlerName}), platformtest.Fixture([]byte(seed)))
			if err != nil {
				t.Fatal(err)
			}
			AtEnd(t, app.Close)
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

// No row grants rights to an actor name: under the rig's rows (testdata/tables.json) a person whose actor is the string cli (an outside
// subject, anyone) creates no client, and the admin the file names does.
func TestAPersonNamedCliCreatesNoClientUnderTheRigsRows(t *testing.T) {
	t.Parallel()
	pool := newDB(t, nil)
	app, err := NewApp([]z0.Interface{User{}, OAuthClient{}, OAuthGrant{}}, z0.WithPool(pool), withHandler(z0.Handler{Name: handlerName}),
		platformtest.Fixture([]byte(`[`+userEntry(moduleWritesUser)+`,`+RigEntry("oauth_client")+`]`)))
	if err != nil {
		t.Fatal(err)
	}
	AtEnd(t, app.Close)
	create := func(actor string) error {
		return z0.Do(app.Context(context.Background()), z0.As(z0.Principal{Actor: actor, Kind: z0.KindPerson}), func(tx z0.Tx) error {
			_, e := tx.Create("oauth_client", map[string]any{"name": "c", "redirect_uris": []any{cb}, "allowed_scopes": "a", "kind_ceiling": "agent", "token_endpoint_auth_method": authNone, "pkce_required": true, "trusted": false, "signup_mode": signupModeClosed})
			return e
		})
	}
	if err := create("cli"); !errors.Is(err, z0.ErrForbidden) {
		t.Errorf("a person named cli creates a client: %v, want z0.ErrForbidden", err)
	}
	if err := create(adminActor); err != nil {
		t.Errorf("the admin of the rig's rows creates a client: %v", err)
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
	for _, f := range []string{"mfa_confirmed_at", "email_verified_at", "credentials_changed_at", "disabled_at", "email"} {
		for _, p := range []z0.Principal{{Actor: "cli", Kind: z0.KindPerson}, {Actor: acct.ID, Kind: z0.KindPerson}} {
			var v any = time.Now().UTC().Format(time.RFC3339Nano)
			if f == "email" {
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
