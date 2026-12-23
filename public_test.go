// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
)

// TestWithPublicServesExactPathsWithNoToken: a public path runs outside the token check and inside the Host and Origin check, and its
// handler sees no Authorization header and no actor.
func TestWithPublicServesExactPathsWithNoToken(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	var sawAuth, sawActor, sawPrincipal string
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		sawAuth, sawActor, sawPrincipal = r.Header.Get("Authorization"), model.ActorFrom(r.Context()).ID, "-"
		if p, ok := PrincipalFrom(r.Context()); ok {
			sawPrincipal = p.Actor
		}
		w.WriteHeader(http.StatusNoContent)
	})
	verify := func(_ context.Context, tok string) (Principal, error) {
		if tok == "good" {
			return Principal{Actor: "u1", Audience: []string{"http://127.0.0.1"}}, nil
		}
		return Principal{}, ErrInvalidToken
	}
	_, ts := postgresApp(t, []Interface{Order{}}, WithAuth("http://127.0.0.1", verify, "https://idp.example.com"), plugPublic(h, "/auth/token", "/auth/otp"))
	for path, want := range map[string]int{
		"/auth/token": 204, "/auth/otp": 204,
		"/auth/token/": 401, "//auth/token": 401, "/auth": 401, "/auth/token/x": 401, "/auth/tok": 401, "/Auth/token": 401, "/auth/other": 401,
	} {
		if code, body := send(t, "POST", ts.URL+path, `{}`, ""); code != want {
			t.Errorf("%s: %d, want %d: %s", path, code, want, body)
		}
	}
	if code, _ := send(t, "POST", ts.URL+"/auth/token", `{}`, "", "Authorization", "Bearer good"); code != 204 {
		t.Fatalf("with a token: %d", code)
	}
	mu.Lock()
	if sawAuth != "" || sawActor != "" || sawPrincipal != "-" {
		t.Errorf("the handler saw Authorization %q, actor %q, principal %q, want none", sawAuth, sawActor, sawPrincipal)
	}
	mu.Unlock()
	if code, _ := send(t, "POST", ts.URL+"/auth/token", `{}`, "evil.example"); code != 403 {
		t.Errorf("a foreign Host reached a public path: %d", code)
	}
	if code, _ := send(t, "POST", ts.URL+"/auth/token", `{}`, "", "Origin", "https://evil.example", "Sec-Fetch-Site", "cross-site"); code != 403 {
		t.Errorf("a cross-site browser POST reached a public path: %d", code)
	}
	if code, _ := send(t, "GET", ts.URL+"/orders", "", ""); code != 401 {
		t.Errorf("an API path without a token: %d, want 401", code)
	}
}

// Without WithAuth a public path is a mounted route, and the API is untouched.
func TestWithPublicWithoutAuthMountsARoute(t *testing.T) {
	t.Parallel()
	_, ts := postgresApp(t, []Interface{Order{}}, plugPublic(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "hi") }), "/hello"))
	if code, body := send(t, "GET", ts.URL+"/hello", "", ""); code != 200 || body != "hi" {
		t.Errorf("/hello: %d %q", code, body)
	}
	if code, _ := send(t, "GET", ts.URL+"/hello/", "", ""); code != 404 {
		t.Errorf("/hello/: %d, want 404", code)
	}
	if code, _ := send(t, "GET", ts.URL+"/orders", "", ""); code != 200 {
		t.Errorf("/orders: %d", code)
	}
}

// A module may take an exact path under /.well-known that z0 does not serve itself, and only that exact path.
func TestWithPublicTakesOtherPathsUnderWellKnown(t *testing.T) {
	t.Parallel()
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, "mine "+r.URL.Path) })
	_, ts := postgresApp(t, []Interface{Order{}}, plugPublic(h, "/.well-known/jwks.json", "/.well-known/oauth-authorization-server/tenant"))
	for path, code := range map[string]int{
		"/.well-known/jwks.json": 200, "/.well-known/oauth-authorization-server/tenant": 200,
		"/.well-known/jwks.json/x": 404, "/.well-known/jwks.json/": 404, "/.well-known/oauth-authorization-server": 404, "/.well-known/JWKS.json": 404,
		"/.well-known/other": 404, "/.well-known": 404, "/orders": 200,
	} {
		got, body := send(t, "GET", ts.URL+path, "", "")
		if got != code || (code == 200 && path != "/orders" && body != "mine "+path) {
			t.Errorf("%s: %d %q, want %d", path, got, body, code)
		}
	}
}

func TestWithPublicRefusesWhatIsNotRight(t *testing.T) {
	t.Parallel()
	ok := http.NotFoundHandler()
	for name, opts := range map[string][]Option{
		"no slash":          {plugPublic(ok, "auth")},
		"root":              {plugPublic(ok, "/")},
		"resource":          {plugPublic(ok, "/orders")},
		"resource below":    {plugPublic(ok, "/orders/x")},
		"openapi":           {plugPublic(ok, "/openapi.json")},
		"catalogue":         {plugPublic(ok, "/catalogue.json")},
		"mcp":               {plugPublic(ok, "/mcp")},
		"batch":             {plugPublic(ok, "/batch")},
		"healthz":           {plugPublic(ok, "/healthz")},
		"explorer":          {plugPublic(ok, "/_explorer")},
		"well-known dir":    {plugPublic(ok, "/.well-known")},
		"9728":              {plugPublic(ok, "/.well-known/oauth-protected-resource")},
		"9728 mcp":          {plugPublic(ok, "/.well-known/oauth-protected-resource/mcp")},
		"9728 below":        {plugPublic(ok, "/.well-known/oauth-protected-resource/x")},
		"well-known slash":  {plugPublic(ok, "/.well-known/")},
		"well-known query":  {plugPublic(ok, "/.well-known/jwks.json?x")},
		"well-known dots":   {plugPublic(ok, "/.well-known/../x")},
		"well-known escape": {plugPublic(ok, "/.well-known/%4awks.json")},
		"twice":             {plugPublic(ok, "/a"), plugPublic(ok, "/a")},
		"twice at once":     {plugPublic(ok, "/a", "/a")},
		"nil":               {plugPublic(nil, "/a")},
		"query":             {plugPublic(ok, "/auth?x")},
		"fragment":          {plugPublic(ok, "/auth#x")},
		"escape":            {plugPublic(ok, "/auth/%74oken")},
		"double slash":      {plugPublic(ok, "//healthz")},
		"dot dot":           {plugPublic(ok, "/auth/../healthz")},
	} {
		_, err := pgNew(t, []Interface{Order{}}, append(allowAllSeed([]Interface{Order{}}), opts...)...)
		if err == nil || !strings.Contains(err.Error(), "route") || exitCode(err) != 2 {
			t.Errorf("%s: New: %v", name, err)
		}
		for _, cmd := range []string{"serve", "mcp"} {
			var e syncBuffer
			if code := run(context.Background(), []string{cmd}, pgEnv(t, []Interface{Order{}}), strings.NewReader(""), io.Discard, &e, []Interface{Order{}}, append(allowAllSeed([]Interface{Order{}}), opts...)...); code != 2 {
				t.Errorf("%s: %s exits %d: %s", name, cmd, code, e.String())
			}
		}
	}
}

// The text of the refusal is the same on every run: the paths are read in order, not in the order of a map.
func TestWithPublicRefusalTextIsStable(t *testing.T) {
	t.Parallel()
	ok := http.NotFoundHandler()
	var first string
	for i := 0; i < 20; i++ {
		_, err := pgNew(t, []Interface{Order{}}, append(allowAllSeed([]Interface{Order{}}), plugPublic(ok, "/orders", "/mcp", "x", "/"))...)
		if err == nil {
			t.Fatal("accepted")
		}
		if i == 0 {
			first = err.Error()
		} else if err.Error() != first {
			t.Fatalf("the text changed:\n%s\n%s", first, err)
		}
	}
}

// A public path has the 30 second deadline of every request and runs inside every WithMiddleware function, which sees no token.
func TestWithPublicHasTheDeadlineAndTheMiddleware(t *testing.T) {
	t.Parallel()
	var left time.Duration
	var hasDeadline bool
	var auth string
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var d time.Time
		d, hasDeadline = r.Context().Deadline()
		left = time.Until(d)
		auth = r.Header.Get("Authorization")
	})
	var ran atomic.Int32
	var mwSawAuth, mwSawPrincipal atomic.Bool
	mw := WithMiddleware(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ran.Add(1)
			if r.Header.Get("Authorization") != "" {
				mwSawAuth.Store(true)
			}
			if _, ok := PrincipalFrom(r.Context()); ok {
				mwSawPrincipal.Store(true)
			}
			r.Header.Set("Authorization", "Bearer added-by-middleware")
			next.ServeHTTP(w, r)
		})
	})
	verify := func(context.Context, string) (Principal, error) { return Principal{}, ErrInvalidToken }
	_, ts := postgresApp(t, []Interface{Order{}}, WithAuth("http://127.0.0.1", verify, "https://idp.example.com"), mw, plugPublic(h, "/pub"))
	if code, _ := send(t, "GET", ts.URL+"/pub", "", "", "Authorization", "Bearer sent"); code != 200 || !hasDeadline || left < 25*time.Second || left > 30*time.Second {
		t.Errorf("status %d, deadline %v, %v left, want one of about 30 s", code, hasDeadline, left)
	}
	if ran.Load() != 1 {
		t.Errorf("the WithMiddleware function ran %d times on a public path, want 1", ran.Load())
	}
	if mwSawAuth.Load() || mwSawPrincipal.Load() {
		t.Errorf("the middleware saw a token (%v) or a principal (%v) on a public path", mwSawAuth.Load(), mwSawPrincipal.Load())
	}
	if auth != "" {
		t.Errorf("the handler got the Authorization header a middleware added: %q", auth)
	}
	if send(t, "GET", ts.URL+"/orders", "", ""); ran.Load() != 1 {
		t.Errorf("a refused API request ran the middleware: %d", ran.Load()) // authenticate refuses before it, as before
	}
}

// Both chains are one list: the first given is the outermost on a public path too, and a path outside the public map does not run the
// public chain.
func TestWithPublicMiddlewareOrderAndPaths(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	var trace []string
	mark := func(name string) Option {
		return WithMiddleware(func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				trace = append(trace, name+" "+r.URL.Path)
				mu.Unlock()
				next.ServeHTTP(w, r)
			})
		})
	}
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) })
	_, ts := postgresApp(t, []Interface{Order{}}, mark("a"), mark("b"), plugPublic(h, "/pub"))
	for _, c := range []struct {
		path string
		want int
	}{{"/pub", 204}, {"/orders", 200}, {"/pub/", 404}, {"/other", 404}} {
		if code, body := send(t, "GET", ts.URL+c.path, "", ""); code != c.want {
			t.Errorf("%s: %d, want %d: %s", c.path, code, c.want, body)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if got, want := strings.Join(trace, ","), "a /pub,b /pub,a /orders,b /orders,a /pub/,b /pub/,a /other,b /other"; got != want {
		t.Errorf("trace %q, want %q", got, want)
	}
}

// A middleware that answers early on a public path is honoured: the handler is not reached.
func TestWithPublicMiddlewareThatAnswersEarlyIsHonoured(t *testing.T) {
	t.Parallel()
	var reached atomic.Bool
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { reached.Store(true) })
	limit := WithMiddleware(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/pub" {
				http.Error(w, "slow down", http.StatusServiceUnavailable)
				return
			}
			next.ServeHTTP(w, r)
		})
	})
	_, ts := postgresApp(t, []Interface{Order{}}, limit, plugPublic(h, "/pub"))
	if code, _ := send(t, "GET", ts.URL+"/pub", "", ""); code != 503 || reached.Load() {
		t.Errorf("status %d, handler reached %v, want 503 and no", code, reached.Load())
	}
}

// A middleware that rewrites the path of a public request to a path that is not public gets the API of no one: 404.
func TestWithPublicMiddlewareCannotRewriteToTheAPI(t *testing.T) {
	t.Parallel()
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) })
	rewrite := WithMiddleware(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/pub" {
				r.URL.Path = "/orders"
			}
			next.ServeHTTP(w, r)
		})
	})
	verify := func(context.Context, string) (Principal, error) { return Principal{}, ErrInvalidToken }
	_, ts := postgresApp(t, []Interface{Order{}}, WithAuth("http://127.0.0.1", verify, "https://idp.example.com"), rewrite, plugPublic(h, "/pub"))
	if code, _ := send(t, "GET", ts.URL+"/pub", "", ""); code != 404 {
		t.Errorf("status %d, want 404", code)
	}
}

// The constructor of a middleware runs once, whatever the number of public routes, and an actor it sets does not reach the handler.
func TestWithPublicMiddlewareConstructorRunsOnceAndSetsNoActor(t *testing.T) {
	t.Parallel()
	var built atomic.Int32
	var actor atomic.Value
	actor.Store("unset")
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { actor.Store(model.ActorFrom(r.Context()).ID) })
	setActor := WithMiddleware(func(next http.Handler) http.Handler {
		built.Add(1)
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, r.WithContext(WithActor(r.Context(), "mw-actor")))
		})
	})
	_, ts := postgresApp(t, []Interface{Order{}}, setActor, plugPublic(h, "/pub", "/pub2"))
	if built.Load() != 1 {
		t.Errorf("the constructor ran %d times, want 1", built.Load())
	}
	send(t, "GET", ts.URL+"/pub2", "", "")
	if got := actor.Load(); got != "" {
		t.Errorf("the handler saw the actor %q of a middleware, want none", got)
	}
}

// The one-line example of docs/auth.md: a middleware that requires a Principal and lets the paths that carry none through.
func TestWithPublicPrincipalMiddlewareExampleOfTheDocs(t *testing.T) {
	t.Parallel()
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) })
	requirePrincipal := WithMiddleware(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if _, ok := PrincipalFrom(r.Context()); !ok && !slices.Contains([]string{"/healthz", "/_explorer", "/auth/login", "/auth/token"}, r.URL.Path) {
				http.Error(w, "no principal", http.StatusForbidden)
				return
			}
			next.ServeHTTP(w, r)
		})
	})
	verify := func(_ context.Context, tok string) (Principal, error) {
		if tok == "good" {
			return Principal{Actor: "u1", Audience: []string{"http://127.0.0.1"}}, nil
		}
		return Principal{}, ErrInvalidToken
	}
	_, ts := postgresApp(t, []Interface{Order{}}, WithAuth("http://127.0.0.1", verify, "https://idp.example.com"), requirePrincipal, plugPublic(h, "/auth/login", "/auth/token", "/auth/other"))
	for path, want := range map[string]int{"/auth/login": 204, "/auth/token": 204, "/healthz": 200, "/_explorer": 200, "/auth/other": 403} {
		if code, body := send(t, "GET", ts.URL+path, "", ""); code != want {
			t.Errorf("%s: %d, want %d: %s", path, code, want, body)
		}
	}
	if code, body := send(t, "GET", ts.URL+"/orders", "", "", "Authorization", "Bearer good"); code != 200 {
		t.Errorf("/orders with a token: %d: %s", code, body)
	}
}

// A panic in a WithPublic handler or a middleware, which run outside the recover of the API, reaches net/http as http.ErrAbortHandler
// (the connection is dropped, nothing is logged by net/http): no log line holds the value, which may be a credential; the type is logged.
//
//testhygiene:serial slog.SetDefault: it reads the process log
func TestAPublicPanicIsLoggedByTypeNotByValue(t *testing.T) {
	const secret = "tok-SECRET-4711"
	pub := plugPublic(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic(secret) }), "/pub")
	mw := WithMiddleware(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/mw" {
				panic(secret)
			}
			next.ServeHTTP(w, r)
		})
	})
	var out strings.Builder
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&out, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	a, err := pgNew(t, []Interface{Order{}}, append(allowAllSeed([]Interface{Order{}}), mw, pub)...)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	for _, path := range []string{"/pub", "/mw"} {
		var got any
		func() {
			defer func() { got = recover() }()
			a.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "http://127.0.0.1"+path, nil))
		}()
		if got != http.ErrAbortHandler {
			t.Errorf("%s: recovered %v, want http.ErrAbortHandler", path, got)
		}
	}
	if got := out.String(); strings.Contains(got, secret) || !strings.Contains(got, "string") {
		t.Errorf("the log of the panics: %s", got)
	}
}

// A middleware that panics on a public path: the panic goes to net/http (which drops the connection, as on the API), the handler is not reached.
func TestWithPublicMiddlewareThatPanicsNeverReachesTheHandler(t *testing.T) {
	t.Parallel()
	var reached atomic.Bool
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { reached.Store(true) })
	boom := WithMiddleware(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { panic("boom") })
	})
	a, err := pgNew(t, []Interface{Order{}}, append(allowAllSeed([]Interface{Order{}}), boom, plugPublic(h, "/pub"))...)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	var got any
	func() {
		defer func() { got = recover() }()
		a.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "http://127.0.0.1/pub", nil))
	}()
	if got != http.ErrAbortHandler || reached.Load() {
		t.Errorf("recovered %v, handler reached %v, want http.ErrAbortHandler for net/http and no handler", got, reached.Load())
	}
}

// TestWithPublicAuthorizationGivesTheHeaderToThatHandlerOnly: the handler of a listed path sees the header the client sent; the
// middleware does not, no principal is made from it, every other public path stays stripped (such a handler asked for no credential, and
// a bearer token of the API in it would let a module, or what it logs and forwards, replay it), and the API takes no Basic.
func TestWithPublicAuthorizationGivesTheHeaderToThatHandlerOnly(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	saw := map[string]string{}
	var principal, mwSaw bool
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		saw[r.URL.Path] = strings.Join(r.Header.Values("Authorization"), "|")
		_, ok := PrincipalFrom(r.Context())
		principal = principal || ok || model.ActorFrom(r.Context()).ID != ""
		w.WriteHeader(http.StatusNoContent)
	})
	mw := WithMiddleware(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			mwSaw = mwSaw || r.Header.Get("Authorization") != ""
			mu.Unlock()
			r.Header.Set("Authorization", "Basic added-by-middleware")
			if to := r.Header.Get("X-To"); to != "" {
				r = r.Clone(r.Context())
				r.URL.Path = to
			}
			next.ServeHTTP(w, r)
		})
	})
	verify := func(context.Context, string) (Principal, error) {
		return Principal{Actor: "u1", Audience: []string{"http://127.0.0.1"}}, nil
	}
	_, ts := postgresApp(t, []Interface{Order{}}, WithAuth("http://127.0.0.1", verify, "https://idp.example.com"), mw,
		plugRoutes("t", []Route{{Method: "POST", Path: "/token", ID: "token", Public: true, Authorization: true, Handler: h}, {Method: "POST", Path: "/other", ID: "other", Public: true, Handler: h}}))
	for path, want := range map[string]string{"/token": "Basic Y2xpZW50OnNlY3JldA==", "/other": ""} {
		if code, body := send(t, "POST", ts.URL+path, "", "", "Authorization", "Basic Y2xpZW50OnNlY3JldA=="); code != 204 {
			t.Fatalf("%s: %d %s", path, code, body)
		}
		mu.Lock()
		if saw[path] != want {
			t.Errorf("%s: the handler saw %q, want %q", path, saw[path], want)
		}
		mu.Unlock()
	}
	if code, body := send(t, "POST", ts.URL+"/token", "", ""); code != 204 {
		t.Fatalf("with no header: %d %s", code, body)
	}
	mu.Lock()
	if saw["/token"] != "" || principal || mwSaw {
		t.Errorf("the handler saw %q with none sent, a principal %v, the middleware a header %v", saw["/token"], principal, mwSaw)
	}
	mu.Unlock()
	if code, body := send(t, "GET", ts.URL+"/orders", "", "", "Authorization", "Basic Y2xpZW50OnNlY3JldA=="); code != 401 {
		t.Errorf("Basic at the API: %d %s", code, body)
	}
	// a middleware that rewrites the path gives the header to no handler: not to the listed one from another path, nor from it to another
	for from, to := range map[string]string{"/other": "/token", "/token": "/other", "/orders": "/token"} {
		mu.Lock()
		delete(saw, to)
		mu.Unlock()
		code, body := send(t, "POST", ts.URL+from, "", "", "Authorization", "Basic Y2xpZW50OnNlY3JldA==", "X-To", to)
		want := 204
		if from == "/orders" { // the API, before any rewrite
			want = 401
		}
		mu.Lock()
		got, reached := saw[to]
		mu.Unlock()
		if code != want || got != "" || reached != (want == 204) {
			t.Errorf("%s rewritten to %s: %d %s, reached %v, saw %q", from, to, code, body, reached, got)
		}
	}
	if _, err := pgNew(t, []Interface{Order{}}, append(allowAllSeed([]Interface{Order{}}), plugRoutes("t", []Route{{Method: "POST", Path: "/token", ID: "token", Authorization: true, Handler: h}}))...); err == nil || !strings.Contains(err.Error(), "Authorization needs Public") {
		t.Errorf("a path that is not public: %v", err)
	}
}
