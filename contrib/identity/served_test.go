// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/oauth2"

	"github.com/agentum-cloud/z0"
)

var servedApps sync.Map // *Module to its servedApp

// poolModules is the module a helper made over a pool, so that operatorReady can find the app whose first start puts the rows in force.
var poolModules sync.Map // *pgxpool.Pool to *Module

// operatorReady starts the app of the module made over pool, when a helper made one: the writes of the operator (AddUser, AddClient, SetClient,
// RotateClientSecret, ResetSecondFactor) are judged by the rows in force in the database, and a seed is taken at the first start of a database only.
func operatorReady(pool *pgxpool.Pool) {
	if m, ok := poolModules.Load(pool); ok {
		served(m.(*Module))
	}
}

// operatorOnly puts the operator's rows of the clients and the module's row of the user in force over a bare pool that no app of a test serves.
func operatorOnly(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	_, self := z0.WithPlugin(z0.Plugin{Name: moduleName}) // the seed's rows name the handler, and a row naming none registered is refused
	app, err := z0.New([]z0.Interface{User{}, OAuthClient{}, OAuthClientSecret{}, OAuthGrant{}}, z0.WithPool(pool), self,
		z0.WithSeed([]byte(`[`+userEntry(moduleWritesUser)+`,`+clientEntry(operatorWritesClients)+`]`)))
	if err != nil {
		t.Fatal(err)
	}
	app.Close()
}

type servedApp struct {
	h   http.Handler
	app *z0.App
}

// closeServed ends the app served made for m, if it made one: its outbox runner (every app with decision tables has the flow engine's) must
// not poll the pool of the test after the test has closed it. The helpers that make a module register it, after the pool's own cleanup.
func closeServed(m *Module) {
	if s, ok := servedApps.LoadAndDelete(m); ok {
		s.(servedApp).app.Close()
	}
}

// served is m in an assembled app, as a deployment has it: the routes that authenticate a client are tested through it, since what the
// app does to a request before the module (the Authorization header of a public path) is part of the answer. The app lives until closeServed.
func served(m *Module) http.Handler { return servedWith(m) }

// servedWith is served with the options opts given to the app, when it is the first to make it (a seed is taken at the first start of a
// database only: the app that carries a table is the first one made over it).
func servedWith(m *Module, opts ...z0.Option) http.Handler {
	if s, ok := servedApps.Load(m); ok {
		return s.(servedApp).h
	}
	if len(opts) == 0 && m.provider() { // the row of the app that lets a person end their own grants: the module ends them through the engine (z0.Do)
		opts = []z0.Option{z0.WithSeed([]byte(grantSeed))}
	}
	if len(opts) == 0 { // a module with no provider needs the one row of the keys
		opts = []z0.Option{z0.WithSeed([]byte(`[` + keyEntry(moduleKeyRow) + `]`))}
	}
	verify := func(context.Context, string) (z0.Principal, error) { return z0.Principal{}, z0.ErrInvalidToken }
	var app *z0.App
	var err error
	for range 5 { // goroutines that race to make the app of one database lose the first start's writes (the seed, the key) with 40001 until the winner commits
		all := append([]z0.Option{m.Plugin()}, append(slices.Clone(opts), z0.WithPool(m.pool), z0.WithAuth(m.cfg.Resource, verify, "https://idp.example"))...)
		if app, err = z0.New(m.Resources(), all...); !errors.Is(err, z0.ErrContention) {
			break
		}
	}
	if err != nil {
		panic(err)
	}
	s, loaded := servedApps.LoadOrStore(m, servedApp{app: app, h: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host == "example.com" { // the default of httptest.NewRequest; the app takes localhost
			r.Host = "localhost"
		}
		app.ServeHTTP(w, r)
	})})
	if loaded { // another goroutine made one first
		app.Close()
	}
	return s.(servedApp).h
}

// moduleRow is the row the app writes for the module's own delete of a grant (docs/identity.md "The rows the module needs"): the start of a
// provider's app refuses to run without one.
const moduleRow = `{"key":"module-ends-grants","when":{"all":[{"field":"$request.handler","eq":"identity"},{"field":"$request.action","eq":"delete"},{"field":"$request.kind","eq":"unknown"},{"field":"$actor.present","eq":false},{"field":"$request.anonymous","eq":false}]},"then":{"effect":"allow"}}`

// moduleKeysActions are the actions the module makes on signing_key: the add of the next key, the rotate, the retire the rotate queues and the rewrap.
const moduleKeysActions = `"create","rotate","retire","rewrap"`

// moduleClientRow is the rows the app writes for the module's own delete of a registered client (a registration that makes room, Prune) and
// for its read of the client a consent names (the edge of the grant, `identity-reads-clients`).
const moduleClientRow = `{"key":"module-deletes-clients","when":{"all":[{"field":"$request.handler","eq":"identity"},{"field":"$request.action","eq":"delete"}]},"then":{"effect":"allow"}},` +
	`{"key":"identity-reads-clients","when":{"all":[{"field":"$request.handler","eq":"identity"},{"field":"$request.action","eq":"get"}]},"then":{"effect":"allow"}}`

// openRegistrationRow is the row an operator writes to open dynamic registration: a visitor (nobody signed in) creates a client.
const openRegistrationRow = `{"key":"visitors-register","anonymous":true,"when":{"all":[{"field":"$request.anonymous","eq":true},{"field":"$request.action","eq":"create"}]},"then":{"effect":"allow"}}`

// keysEntry is the seed entries of the module's own tables beside the grants: the table of signing_key whose one row admits the module to actions (a
// list of quoted names, none: no row), and the table of oauth_client whose rows admit the module's delete and a visitor's registration.
func keysEntry(actions string) string {
	return signingEntry(actions) + `,` + clientEntry(moduleClientRow, openRegistrationRow, operatorWritesClients) + `,` + keyEntry(moduleKeyRow)
}

// moduleKeyRow is the row the app writes for the module's own delete of a key (a revoke of a key, a password reset, Prune of the keys that expired).
const moduleKeyRow = `{"key":"module-ends-keys","when":{"all":[{"field":"$request.handler","eq":"identity"},{"field":"$request.action","eq":"delete"}]},"then":{"effect":"allow"}}`

// moduleWritesUser is the row the app writes for the module's create of a user (a sign-up, CreateUser, AddUser): the actions proof, change and
// factor are the module's own confirmed facts (z0.Handler.Confirms) and need no row. It is the shipped row (key identity-writes-user);
// moduleCreatesUser is the same create under another key. operatorWritesClients is the row for the admin's (a person, adminActor)
// create and patch of a client.
const (
	// moduleWritesUser is two rows (a table lists them joined by commas): the create of a user, and the module's get of one (identity-reads-users, the
	// Need {user, get}: check A of the module's write of a session, a link, a consent or a machine client reads the user it names as the module).
	moduleWritesUser      = `{"key":"identity-writes-user","when":{"all":[{"field":"$request.handler","eq":"identity"},{"field":"$request.action","eq":"create"}]},"then":{"effect":"allow"}},{"key":"identity-reads-users","when":{"all":[{"field":"$request.handler","eq":"identity"},{"field":"$request.action","eq":"get"}]},"then":{"effect":"allow"}}`
	moduleCreatesUser     = `{"key":"module-creates-user","when":{"all":[{"field":"$request.handler","eq":"identity"},{"field":"$request.action","eq":"create"}]},"then":{"effect":"allow"}}`
	operatorWritesClients = `{"key":"admin-writes-clients","when":{"all":[{"field":"$request.action","in":["create","patch"]},{"field":"$request.kind","eq":"person"},{"field":"$actor.id","eq":"00000000-0000-4000-8000-0000000000ad"}]},"then":{"effect":"allow"}}`
)

// keyEntry is the seed entries of the table of api_key with the rows given, and of the table of user with the row of the module.
func keyEntry(rows ...string) string {
	return `{"name":"api_key","resource":"api_key","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],"default":{"effect":"deny"},"rows":[` + strings.Join(rows, ",") + `]}},` + userEntry(moduleWritesUser)
}

// linkOpt is the table of login_identity the module seeds (linkSeed), for an app made of the module's options with no Plugin (m.options, which
// carry no seed): the module's own create and delete of a link, and a person's own.
func linkOpt() z0.Option { return z0.WithSeed([]byte("[" + linkSeed + "]")) }

// userEntry is the seed entry of the table of user with the rows given.
func userEntry(rows ...string) string {
	return `{"name":"user","resource":"user","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]},{"name":"fields","type":"list"}],"default":{"effect":"deny"},"rows":[` + strings.Join(rows, ",") + `]}}`
}

// signingEntry is the seed entry of the table of signing_key whose one row admits the module to actions.
func signingEntry(actions string) string {
	rows := ""
	if actions != "" {
		rows = `{"key":"module-signs","when":{"all":[{"field":"$request.handler","eq":"identity"},{"field":"$request.action","in":[` + actions + `]}]},"then":{"effect":"allow"}}`
	}
	return `{"name":"signing_key","resource":"signing_key","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],"default":{"effect":"deny"},"rows":[` + rows + `]}}`
}

// clientEntry is the seed entry of the table of oauth_client with the rows given (the secret of a static client is the deploy's, written by SQL: no row).
func clientEntry(rows ...string) string {
	return `{"name":"oauth_client","resource":"oauth_client","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],"default":{"effect":"deny"},"rows":[` + strings.Join(rows, ",") + `]}}`
}

// identityWritesGrant is the row of the consent: the handler's create and widen of a grant of the person's own, at any kind (the session's
// kind lowered to the client's ceiling). personWritesGrant is the same row for a person alone (testdata/tables.json), for the tests of a
// kind it refuses.
const (
	identityWritesGrant = `{"key":"identity-writes-grant","when":{"all":[{"field":"$request.handler","eq":"identity"},{"field":"$request.action","in":["create","widen"]},{"field":"actor_id","eq":{"ref":"$actor.id"}}]},"then":{"effect":"allow"}}`
	personWritesGrant   = `{"key":"identity-writes-grant","when":{"all":[{"field":"$request.handler","eq":"identity"},{"field":"$request.action","in":["create","widen"]},{"field":"$request.kind","eq":"person"},{"field":"actor_id","eq":{"ref":"$actor.id"}}]},"then":{"effect":"allow"}}`
)

// grantEntry is the seed entry of the table of oauth_grant of the app served(m) makes when the test gives no seed: a person gives a consent of their
// own at any kind (identityWritesGrant) and ends the grants that are their own, and the module ends any.
const grantEntry = `{"name":"oauth_grant","resource":"oauth_grant","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],"default":{"effect":"deny"},` +
	`"rows":[` + identityWritesGrant + `,{"key":"own-delete","when":{"all":[{"field":"$request.action","eq":"delete"},{"field":"actor_id","eq":{"ref":"$actor.id"}}]},"then":{"effect":"allow"}},` + moduleRow + `]}}`

// grantSeed is the seed of the app served(m) makes when the test gives none: grantEntry, and the module's own rows of the signing keys.
var grantSeed = `[` + grantEntry + `,` + keysEntry(moduleKeysActions) + `]`

// appCtx is the context of the app served(m) makes: what a module's code outside a request gives to z0.Do (App.Context).
func appCtx(m *Module) context.Context {
	served(m)
	s, _ := servedApps.Load(m)
	return s.(servedApp).app.Context(context.Background())
}

// publicRoutes are the routes of the module that need no token.
func publicRoutes(m *Module) (out []z0.Route) {
	for _, d := range m.routes() {
		if d.Public {
			out = append(out, d)
		}
	}
	return out
}

// publicApp is the public routes of the module as the app calls them: each request carries the app, as App.ServeHTTP gives it, so the module's
// writes by z0.Do (a login, a second step, a revoke) have the context they need. The routes themselves are the module's alone, with nothing of
// the app before them. A test that posts concurrently warms the app first, with served(m): goroutines that race to make it time out at the start.
func publicApp(m *Module) http.Handler {
	h := http.NewServeMux()
	for _, d := range publicRoutes(m) {
		h.Handle(d.Method+" "+d.Path, d.Handler)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		served(m)
		s, _ := servedApps.Load(m)
		h.ServeHTTP(w, r.WithContext(s.(servedApp).app.Context(r.Context())))
	})
}

// formThrough posts a form to path of the assembled app with each of authorization as an Authorization header.
func formThrough(m *Module, path string, form url.Values, authorization ...string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("POST", path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header["Authorization"] = authorization
	w := httptest.NewRecorder()
	served(m).ServeHTTP(w, req)
	return w
}

// documentRoute says p is a public cross-origin GET route of the module: the discovery documents and the JWKS are Routes, answered by core's
// preflight, not PublicPaths.
func documentRoute(m *Module, p string) bool {
	return slices.ContainsFunc(m.routes(), func(r z0.Route) bool {
		return r.Path == p && r.Method == http.MethodGet && r.Public && r.CrossOrigin
	})
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// RFC 6749 2.3.1: an empty secret is no secret. golang.org/x/oauth2 as it comes sends a public client's id by Basic with an empty
// password first; it is accepted at once, with no retry and so no counted failure.
func TestAPublicClientByBasicWithNoSecret_Spec_RFC6749_2_3_1(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	c := newClient(t, pool, nil)
	signed(t, m, "ann@example.com", goodPassword, true)
	_, refresh := issuedTo(t, m, c, "ann@example.com")
	for name, style := range map[string]oauth2.AuthStyle{"the default": oauth2.AuthStyleAutoDetect, "in the header": oauth2.AuthStyleInHeader} {
		sent := 0
		hc := &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
			sent++
			if _, secret, ok := r.BasicAuth(); !ok || secret != "" {
				t.Errorf("%s: not Basic with an empty password: %v", name, r.Header)
			}
			w := httptest.NewRecorder()
			served(m).ServeHTTP(w, r)
			return w.Result(), nil
		})}
		cfg := oauth2.Config{ClientID: c.id, Endpoint: oauth2.Endpoint{TokenURL: "http://example.com/token", AuthStyle: style}}
		tok, err := cfg.TokenSource(context.WithValue(context.Background(), oauth2.HTTPClient, hc), &oauth2.Token{RefreshToken: refresh}).Token()
		if err != nil || sent != 1 {
			t.Fatalf("%s: %d requests, %v", name, sent, err)
		}
		refresh = tok.RefreshToken
	}
	if w := formThrough(m, "/revoke", url.Values{"token": {refresh}}, basic(c.id, "")[1]); w.Code != 200 || canRefresh(t, m, c, refresh) {
		t.Errorf("revoke: %d %s", w.Code, w.Body)
	}
}

// RFC 6749 2.3.1 and 5.2, RFC 7009 2.1, through the assembled app: a client_secret_basic client authenticates at both pairs of token and
// revocation paths, a refusal of its header is a 401 with a Basic challenge, and a revoked token is dead.
func TestClientSecretBasicThroughTheApp_Spec_RFC6749_2_3_1(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	c := newClient(t, pool, func(o *cOpts) { o.method, o.secret = authBasic, "s3cret" })
	signed(t, m, "ann@example.com", goodPassword, true)
	_, refresh := issuedTo(t, m, c, "ann@example.com")
	good := basic(c.id, c.secret)
	raw := func(pair string) string { return "Basic " + base64.StdEncoding.EncodeToString([]byte(pair)) }
	a := newAgent(t, m)

	st, out, w := a.token(url.Values{"grant_type": {"refresh_token"}, "refresh_token": {refresh}}, good...)
	if st != 200 || str(out, "access_token") == "" {
		t.Fatalf("refresh with Basic: %d %v %v", st, out, w.Header())
	}
	access, refresh := str(out, "access_token"), str(out, "refresh_token")

	for _, path := range []string{"/token", "/revoke"} { // a provider mounts the pair at the root only: /auth/token is no route (routes_declared_test.go)
		for name, h := range map[string]string{
			"a wrong secret": basic(c.id, "x")[1], "not base64": "Basic !!", "no colon": "Basic eHl6", "nothing": "Basic", "no client": basic("", "")[1],
			"an id not form-encoded": raw("%zz:x"), "a secret not form-encoded": raw(c.id + ":%zz"),
			"a tab": strings.Replace(good[1], " ", "\t", 1), "another scheme": "Bearer x", "an empty header": "",
		} {
			w := formThrough(m, path, url.Values{"grant_type": {"bogus"}, "token": {refresh}}, h)
			if w.Code != 401 || !strings.HasPrefix(w.Header().Get("WWW-Authenticate"), "Basic ") || !strings.Contains(w.Body.String(), "invalid_client") {
				t.Errorf("%s %s: %d %s %v", path, name, w.Code, w.Body, w.Header())
			}
		}
		for name, v := range map[string]struct {
			form url.Values
			hdr  []string
		}{
			"two methods": {url.Values{"token": {refresh}, "client_secret": {c.secret}}, []string{good[1]}},
			"two headers": {url.Values{"token": {refresh}}, []string{good[1], "Bearer x"}},
		} {
			if w := formThrough(m, path, v.form, v.hdr...); w.Code != 400 || !strings.Contains(w.Body.String(), "invalid_request") {
				t.Errorf("%s %s: %d %s", path, name, w.Code, w.Body)
			}
		}
		// the secret is right: authenticated, and then judged as a request
		want := "unsupported_grant_type"
		if strings.HasSuffix(path, "/revoke") {
			want = ""
		}
		if w := formThrough(m, path, url.Values{"grant_type": {"bogus"}, "token": {"none"}}, good[1]); !strings.Contains(w.Body.String(), want) || w.Code == 401 {
			t.Errorf("%s: %d %s", path, w.Code, w.Body)
		}
	}
	if !live(t, m, access) {
		t.Fatal("a refused request revoked the token")
	}
	if w := formThrough(m, "/revoke", url.Values{"token": {refresh}}, good[1]); w.Code != 200 {
		t.Fatalf("revoke with Basic: %d %s", w.Code, w.Body)
	}
	if live(t, m, access) || canRefresh(t, m, c, refresh) {
		t.Error("the token lives after /revoke")
	}
}
