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

// noTokens is the verifier of an app whose requests carry no token of its own: the one double of it.
func noTokens(context.Context, string) (z0.Principal, error) {
	return z0.Principal{}, z0.ErrInvalidToken
}

// poolModules is the module a helper made over a pool, so that operatorReady can find the app whose first start puts the rows in force.
var poolModules sync.Map // *pgxpool.Pool to *Module

// operatorReady starts the app of the module made over pool, when a helper made one: the writes of the operator (AddUser, AddClient, SetClient,
// RotateClientSecret, ResetSecondFactor) are judged by the rows in force in the database, and a seed is taken at the first start of a database only.
func operatorReady(pool *pgxpool.Pool) {
	if m, ok := poolModules.Load(pool); ok {
		served(m.(*Module))
	}
}

// operatorOnly puts the shipped tables of the user and the clients (the operator's rows, the module's) in force over a bare pool that no app of a
// test serves.
func operatorOnly(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	_, self := z0.WithPlugin(z0.Plugin{Name: moduleName}) // the seed's rows name the handler, and a row naming none registered is refused
	app, err := z0.New([]z0.Interface{User{}, OAuthClient{}, OAuthClientSecret{}, OAuthGrant{}}, z0.WithPool(pool), self,
		z0.WithSeed([]byte(`[`+ShippedEntry("user")+`,`+ShippedEntry("oauth_client")+`]`)))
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
	if len(opts) == 0 { // the shipped tables of the module's resources
		opts = []z0.Option{shippedFor(m, nil)}
	}
	verify := noTokens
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

// The rows of the internal tests are the shipped ones (testdata/tables.json, shipped_test.go), named as the tests call them: none is written by
// hand, so none drifts from what the module ships. A row a test adds (a deny, a visitor's registration) is the test's own.
var (
	// moduleRow is the module's own delete of a grant: the start of a provider's app refuses to run without it.
	moduleRow = ShippedRow("oauth_grant", "module-ends-grants")
	// moduleClientRow is the module's own delete of a registered client (a registration that makes room, Prune) and its read of the client a
	// consent names (the edge of the grant).
	moduleClientRow = ShippedRow("oauth_client", "module-deletes-clients") + "," + ShippedRow("oauth_client", "identity-reads-clients")
	// moduleKeyRow is the module's own delete of a key (a revoke of a key, a password reset, Prune of the keys that expired).
	moduleKeyRow = ShippedRow("api_key", "module-ends-keys")
	// moduleWritesUser is the module's create of a user (a sign-up, CreateUser, AddUser) and its get of one (check A of the module's write of a
	// session, a link, a consent or a machine client reads the user it names as the module).
	moduleWritesUser = ShippedRow("user", "identity-writes-user") + "," + ShippedRow("user", "identity-reads-users")
	// personWritesGrant is the consent: the handler's create and widen of a person's own grant, for a person alone.
	personWritesGrant = ShippedRow("oauth_grant", "identity-writes-grant")
)

// moduleKeysActions are the actions the module makes on signing_key: the add of the next key, the rotate, the retire the rotate queues and the
// rewrap (the shipped row module-signs).
const moduleKeysActions = `"create","rotate","retire","rewrap"`

// openRegistrationRow is the row an operator writes to open dynamic registration: a visitor (nobody signed in) creates a client.
const openRegistrationRow = `{"key":"visitors-register","anonymous":true,"when":{"all":[{"field":"$request.anonymous","eq":true},{"field":"$request.action","eq":"create"}]},"then":{"effect":"allow"}}`

// shippedFor is the seed of an app of m on the shipped tables of its resources, the tables in edit changed (the key is the resource).
func shippedFor(m *Module, edit map[string][]func([]Row) []Row, extra ...string) z0.Option {
	return z0.WithSeed([]byte(ShippedSeedEdited(m, edit, extra...)))
}

// consentsAtAnyKind is the consent of an app whose people consent at any kind (the session's kind lowered to the client's ceiling, agent or
// service): the shipped identity-writes-grant is a person's alone, and a test of an agent's or a service's consent puts this row in its place.
const consentsAtAnyKind = `{"key":"identity-writes-grant","when":{"all":[{"field":"$request.handler","eq":"identity"},{"field":"$request.action","in":["create","widen"]},{"field":"actor_id","eq":{"ref":"$actor.id"}}]},"then":{"effect":"allow"}}`

// anyKind is the edit of the shipped table of oauth_grant that puts consentsAtAnyKind in place of the person's consent.
var anyKind = map[string][]func([]Row) []Row{"oauth_grant": {Replace("identity-writes-grant", consentsAtAnyKind)}}

// anyKindConsents serves m on the shipped tables with consentsAtAnyKind, with opts: the first app over the database.
func anyKindConsents(m *Module, opts ...z0.Option) {
	servedWith(m, append([]z0.Option{shippedFor(m, anyKind)}, opts...)...)
}

// registrationOpen serves m as anyKindConsents does (a registered client's ceiling is agent), with the operator's row that opens dynamic
// registration: a test whose subject is a registered client.
func registrationOpen(m *Module, opts ...z0.Option) {
	servedWith(m, append([]z0.Option{shippedFor(m, map[string][]func([]Row) []Row{"oauth_grant": anyKind["oauth_grant"], "oauth_client": {After(openRegistrationRow)}})}, opts...)...)
}

// linkOpt is the table of login_identity the module seeds (linkSeed), for an app made of the module's options with no Plugin (m.options, which
// carry no seed): the module's own create and delete of a link, and a person's own.
func linkOpt() z0.Option { return z0.WithSeed([]byte("[" + linkSeed + "]")) }

// userEntry is the seed entry of the table of user whose rows are the given ones (the test's subject: the rows the module needs).
func userEntry(rows ...string) string { return ShippedEntry("user", Rows(rows...)) }

// moduleSigns is the edit of the shipped table of signing_key whose one row admits the module to actions (a list of quoted names; none: no row).
func moduleSigns(actions string) map[string][]func([]Row) []Row {
	var rows []string
	if actions != "" {
		rows = append(rows, `{"key":"module-signs","when":{"all":[{"field":"$request.handler","eq":"identity"},{"field":"$request.action","in":[`+actions+`]}]},"then":{"effect":"allow"}}`)
	}
	return map[string][]func([]Row) []Row{"signing_key": {Rows(rows...)}}
}

// clientEntry is the seed entry of the table of oauth_client whose rows are the given ones (the secret of a static client is the deploy's, written by SQL: no row).
func clientEntry(rows ...string) string { return ShippedEntry("oauth_client", Rows(rows...)) }

// grantSeed is the seed of a provider's app on the shipped tables.
var grantSeed = ShippedAll(nil)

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
