// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

// The tests of WithPages: the cookie, the Sec-Fetch rules, the admission, the api of a page and the declaration.

const sidCookie = "__Host-sid"

var (
	fetchSame  = []string{"Sec-Fetch-Site", "same-origin", "Sec-Fetch-Mode", "cors"}
	fetchNone  = []string{"Sec-Fetch-Site", "none", "Sec-Fetch-Mode", "cors"}
	fetchCross = []string{"Sec-Fetch-Site", "cross-site", "Sec-Fetch-Mode", "cors"}
	fetchSite  = []string{"Sec-Fetch-Site", "same-site", "Sec-Fetch-Mode", "cors"}
	navCross   = []string{"Sec-Fetch-Site", "cross-site", "Sec-Fetch-Mode", "navigate", "Sec-Fetch-Dest", "document"}
	navSame    = []string{"Sec-Fetch-Site", "same-origin", "Sec-Fetch-Mode", "navigate", "Sec-Fetch-Dest", "document"}
	cookieOf   = func(v string) []string { return []string{"Cookie", sidCookie + "=" + v} }
)

func hdrs(parts ...[]string) []string {
	var out []string
	for _, p := range parts {
		out = append(out, p...)
	}
	return out
}

// sessionVerifier is the Verifier of the Session of the tests: the value of the cookie names what it answers. calls counts its calls, tokens
// the values it was asked about.
func sessionVerifier(calls *atomic.Int32, tokens *[]string) Verifier {
	var mu sync.Mutex
	return func(ctx context.Context, tok string) (Principal, error) {
		calls.Add(1)
		mu.Lock()
		*tokens = append(*tokens, tok)
		mu.Unlock()
		switch tok {
		case "sess", "same":
			return Principal{Actor: "lan", Kind: KindPerson, Scopes: []string{"a"}, Audience: restAud, Claims: map[string]any{"token_kind": "browser"}}, nil
		case "robot":
			return Principal{Actor: "lan", Kind: Kind("robot"), Audience: restAud}, nil
		case "agent":
			return Principal{Actor: "lan", Kind: KindAgent, Audience: restAud}, nil
		case "mcpaud":
			return Principal{Actor: "lan", Kind: KindPerson, Audience: mcpAud}, nil
		case "down":
			return Principal{}, errors.New("the store did not answer")
		case "panic":
			panic("boom")
		case "noactor":
			return Principal{Audience: restAud}, nil
		}
		return Principal{}, fmt.Errorf("expired: %w", ErrInvalidToken)
	}
}

// pageSeen is what the handler of the pages, the middleware and the public handlers saw.
type pageSeen struct {
	mu         sync.Mutex
	pages      []pageRow
	outside    []string // the Cookie header of each request that reached the middleware outside the prefix
	logout     []string // the Cookie header the public /logout got
	mwPaths    []string
	internals  []bool
	handlers   []string
	actors     []string
	kinds      []Kind
	principals []Principal // PrincipalFrom of each request the rule was asked
}

type pageRow struct {
	method, path, auth, cookie, keep string
	p                                Principal
	has                              bool
	actor                            string
	kind                             Kind
}

func (s *pageSeen) lastPage() pageRow {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.pages) == 0 {
		return pageRow{}
	}
	return s.pages[len(s.pages)-1]
}

func (s *pageSeen) pageCount() int { s.mu.Lock(); defer s.mu.Unlock(); return len(s.pages) }
func (s *pageSeen) mwCount() int   { s.mu.Lock(); defer s.mu.Unlock(); return len(s.mwPaths) }

type pageFix struct {
	app      *App
	bearer   *atomic.Int32 // calls of the verifier of WithAuth
	sess     *atomic.Int32 // calls of the verifier of the Session
	tokens   []string
	seen     *pageSeen
	override bool
	rewrite  map[string]string // the path a middleware sets for a path
}

// newPages is an app with Order, WithAuth, a login and a logout at public paths and WithPages("/app"). The page at /app/call?m=&to=&body= calls
// the api as the page; /app/cache sets a Cache-Control and a Vary of its own. Z0_TRUSTED_ORIGINS holds https://evil.example.
func newPages(t *testing.T, opts ...Option) *pageFix { return newPagesOn(t, true, opts...) }

// pagesOnBothStores runs f on PostgreSQL.
func pagesOnBothStores(t *testing.T, f func(t *testing.T, pg bool)) {
	t.Run("postgres", func(t *testing.T) { f(t, true) })
}

func newPagesOn(t *testing.T, pg bool, opts ...Option) *pageFix {
	t.Helper()
	f := &pageFix{bearer: &atomic.Int32{}, sess: &atomic.Int32{}, seen: &pageSeen{}}
	s := f.seen
	login := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		if r.URL.Path == "/logout" {
			s.logout = append(s.logout, r.Header.Get("Cookie"))
		}
		s.mu.Unlock()
		_, _ = io.WriteString(w, "login")
	})
	res, _, _ := resourceOf(Order{})
	spy := withSpy(res.Name, func(ctx context.Context, req Request) {
		a := model.ActorFrom(ctx)
		p, _ := PrincipalFrom(ctx)
		s.mu.Lock()
		s.internals, s.handlers, s.actors, s.kinds = append(s.internals, req.Internal), append(s.handlers, req.Handler), append(s.actors, a.ID), append(s.kinds, a.Kind)
		s.principals = append(s.principals, p)
		s.mu.Unlock()
	})
	pages := func(api http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			p, has := PrincipalFrom(r.Context())
			a := model.ActorFrom(r.Context())
			s.mu.Lock()
			s.pages = append(s.pages, pageRow{method: r.Method, path: r.URL.Path, auth: r.Header.Get("Authorization"), cookie: r.Header.Get("Cookie"), keep: r.Header.Get("X-Keep"), p: p, has: has, actor: a.ID, kind: a.Kind})
			s.mu.Unlock()
			switch r.URL.Path {
			case "/app/cache":
				w.Header().Set("Cache-Control", "public, max-age=60")
				w.Header().Set("Vary", "Accept")
				w.Header().Set("Content-Security-Policy", "script-src 'self'; frame-ancestors *")
				w.Header().Set("X-Frame-Options", "SAMEORIGIN")
			case "/app/call":
				q := r.URL.Query()
				req := httptest.NewRequest(q.Get("m"), q.Get("to"), strings.NewReader(q.Get("body")))
				if q.Get("ctx") != "none" { // "none": a page that calls api with a context that is not its request's (a goroutine, a fresh request)
					req = req.WithContext(r.Context())
				}
				req.Header.Set("Content-Type", "application/json")
				rec := httptest.NewRecorder()
				api.ServeHTTP(rec, req)
				w.WriteHeader(rec.Code)
				_, _ = w.Write(rec.Body.Bytes())
				return
			}
			if r.Method != http.MethodGet && r.Method != http.MethodHead && r.URL.Path == "/app/override" {
				rec := httptest.NewRecorder()
				api.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/orders", strings.NewReader(`{"number":"W"}`)).WithContext(r.Context()))
				w.WriteHeader(rec.Code)
				return
			}
			_, _ = io.WriteString(w, "page")
		})
	}
	mw := WithMiddleware(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if f.override && r.Header.Get("X-Method-Override") != "" {
				r.Method = r.Header.Get("X-Method-Override")
			}
			if to, ok := f.rewrite[r.URL.Path]; ok { // a middleware that routes by its own rules
				r.URL.Path = to
			}
			s.mu.Lock()
			s.mwPaths = append(s.mwPaths, r.URL.Path)
			if !strings.HasPrefix(r.URL.Path, "/app") && r.URL.Path != "/login" && r.URL.Path != "/logout" {
				s.outside = append(s.outside, r.Header.Get("Cookie"))
			}
			s.mu.Unlock()
			w.Header().Set("X-Mw", "ran")
			next.ServeHTTP(w, r)
		})
	})
	all := append([]Option{WithAuth(authRes, verifier(f.bearer), "https://idp.example.com"), mw, spy, WithPublic(login, "/login", "/logout"),
		WithPages("/app", pages, Session{Cookie: sidCookie, Verify: sessionVerifier(f.sess, &f.tokens), Login: "/login"})}, allowAllSeed([]Interface{Order{}})...)
	all = append(all, opts...)
	env := envOf("Z0_TRUSTED_ORIGINS", "https://evil.example")
	if pg { // the database of the test gets the tables of this very app, as `ddl` prints them
		url := scratch(t)
		env = envOf("Z0_TRUSTED_ORIGINS", "https://evil.example", "DATABASE_URL", url)
		var out, errs syncBuffer
		if code := run(t.Context(), []string{"ddl"}, env, nil, &out, &errs, []Interface{Order{}}, all...); code != 0 {
			t.Fatalf("ddl: %d %s", code, errs.String())
		}
		exec(t, url, out.String())
	}
	a, err := newApp(context.Background(), resourcesOf(t, Order{}), env, io.Discard, newConfig(all))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	f.app = a
	return f
}

func (f *pageFix) do(method, target string, hdr ...string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, nil)
	req.Host = "localhost"
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Add(hdr[i], hdr[i+1])
	}
	w := httptest.NewRecorder()
	f.app.ServeHTTP(w, req)
	return w
}

// R6: the cookie is read only under the prefix; outside it, the API and /mcp are bearer only.
func TestPagesTheCookieIsReadOnlyUnderThePrefix(t *testing.T) {
	t.Parallel()
	pagesOnBothStores(t, cookieOnlyUnderThePrefix)
}

func cookieOnlyUnderThePrefix(t *testing.T, pg bool) {
	f := newPagesOn(t, pg, WithCrossOrigin("/hook"))
	for _, c := range []struct{ method, path string }{{"GET", "/orders"}, {"POST", "/batch"}, {"POST", "/mcp"}, {"GET", "/apple"}, {"GET", "/openapi.json"}, {"GET", "/"}} {
		w := f.do(c.method, c.path, hdrs(cookieOf("sess"), fetchSame)...)
		if w.Code != 401 || strings.Contains(w.Header().Get("WWW-Authenticate"), "error=") {
			t.Errorf("%s %s with only the cookie: %d %v", c.method, c.path, w.Code, w.Header())
		}
	}
	if n := f.sess.Load(); n != 0 {
		t.Errorf("the session verifier was called %d times outside the prefix", n)
	}
	// a Bearer and a cookie: the Bearer's principal, and the handler sees no session cookie
	if w := f.do("GET", "/orders", hdrs(bearerOf("rest"), []string{"Cookie", sidCookie + "=sess; theme=dark"}, fetchSame)...); w.Code != 200 {
		t.Fatalf("a bearer outside the prefix: %d %s", w.Code, w.Body)
	}
	if n := f.sess.Load(); n != 0 || len(f.seen.outside) != 1 || f.seen.outside[0] != "theme=dark" {
		t.Errorf("outside the prefix the handler saw the cookies %q (verifier calls %d), want only theme=dark", f.seen.outside, n)
	}
	// identity's public logout still gets its own cookie
	f.do("POST", "/logout", hdrs(cookieOf("sess"), fetchSame)...)
	if len(f.seen.logout) != 1 || f.seen.logout[0] != sidCookie+"=sess" {
		t.Errorf("the public /logout saw %q", f.seen.logout)
	}
	// the paths z0 itself serves, and the preflight of a WithCrossOrigin path, reach the middleware without the session cookie
	before := len(f.seen.outside)
	cookies := []string{"Cookie", sidCookie + "=sess; theme=dark"}
	f.do("GET", "/healthz", hdrs(cookies, fetchSame)...)
	f.do("GET", "/_explorer", hdrs(cookies, fetchSame)...)
	f.do("OPTIONS", "/hook", hdrs(cookies, []string{"Origin", "https://evil.example", "Access-Control-Request-Method", "POST"})...)
	seen := f.seen.outside[before:]
	if len(seen) != 3 {
		t.Fatalf("/healthz, /_explorer and the preflight of /hook reached the middleware %d times, want 3", len(seen))
	}
	for i, c := range seen {
		if c != "theme=dark" {
			t.Errorf("request %d of /healthz, /_explorer, /hook: the middleware saw the cookies %q, want only theme=dark", i, c)
		}
	}
	// a visitor (WithAnonymous) outside the prefix carries no session cookie either
	v := newPagesOn(t, pg, WithAnonymous(), WithCrossOrigin("/hook"))
	v.do("GET", "/orders", hdrs(cookies, fetchSame)...)
	if len(v.seen.outside) != 1 || v.seen.outside[0] != "theme=dark" || v.sess.Load() != 0 {
		t.Errorf("a visitor: the middleware saw the cookies %q (verifier calls %d), want only theme=dark", v.seen.outside, v.sess.Load())
	}
}

// R6, the raw path: what path.Clean would change is never served by the API's handler, and never passed on.
func TestPagesAPathThatIsNotCleanIsRefused(t *testing.T) {
	t.Parallel()
	f := newPages(t)
	for _, p := range []string{"/app/../orders", "/app/%2e%2e/orders", "/app//orders", "/app/./x", "/app/x/..", "/app//"} {
		for _, h := range [][]string{hdrs(cookieOf("sess"), fetchSame), hdrs(bearerOf("rest"))} {
			if w := f.do("GET", p, h...); w.Code != 404 {
				t.Errorf("GET %s: %d, want 404", p, w.Code)
			}
		}
	}
	if f.seen.pageCount() != 0 || f.seen.mwCount() != 0 || f.sess.Load() != 0 || f.bearer.Load() != 0 {
		t.Errorf("an unclean path reached something: pages %d, middleware %d, verifiers %d %d", f.seen.pageCount(), f.seen.mwCount(), f.sess.Load(), f.bearer.Load())
	}
	// a clean path, its own root and a trailing slash are the pages'; /apple is not under /app
	for _, p := range []string{"/app", "/app/", "/app/orders"} {
		if w := f.do("GET", p, hdrs(cookieOf("sess"), fetchSame)...); w.Code != 200 {
			t.Errorf("GET %s: %d, want the page", p, w.Code)
		}
	}
	if w := f.do("GET", "/apple", hdrs(cookieOf("sess"), fetchSame)...); w.Code != 401 || f.seen.lastPage().path == "/apple" {
		t.Errorf("/apple: %d", w.Code)
	}
}

// Ruling 4: under the prefix an Authorization header of any scheme is the API's, never a fall back to the cookie.
func TestPagesAnAuthorizationHeaderIsNeverAFallBackToTheCookie(t *testing.T) {
	t.Parallel()
	f := newPages(t)
	for _, c := range []struct {
		name   string
		values []string
		want   int
	}{{"basic", []string{"Basic eDp5"}, 401}, {"empty", []string{""}, 401}, {"bad bearer", []string{"Bearer nope"}, 401}, {"malformed", []string{"Bearer a b"}, 400}, {"two", []string{"Bearer rest", "Bearer rest"}, 400}} {
		for _, extra := range [][]string{fetchSame, navCross, navSame} {
			req := httptest.NewRequest("GET", "/app/orders", nil)
			req.Host = "localhost"
			req.Header["Authorization"] = c.values
			for i := 0; i+1 < len(extra); i += 2 {
				req.Header.Add(extra[i], extra[i+1])
			}
			req.Header.Add("Cookie", sidCookie+"=sess")
			w := httptest.NewRecorder()
			f.app.ServeHTTP(w, req)
			if w.Code != c.want {
				t.Errorf("%s with %v: %d, want %d", c.name, extra, w.Code, c.want)
			}
		}
	}
	if f.sess.Load() != 0 || f.seen.pageCount() != 0 {
		t.Errorf("the session verifier was called %d times, the page reached %d times", f.sess.Load(), f.seen.pageCount())
	}
	// a good Bearer under the prefix reaches the page as the bearer's principal, and the cookie is not read
	if w := f.do("GET", "/app/orders", hdrs(bearerOf("rest"), cookieOf("nope"), fetchSame)...); w.Code != 200 || f.seen.lastPage().actor != "ann" || f.sess.Load() != 0 {
		t.Errorf("a bearer under the prefix: %d, actor %q, session calls %d", w.Code, f.seen.lastPage().actor, f.sess.Load())
	}
}

// Ruling 1: no visitor under the prefix, with WithAnonymous too.
func TestPagesThereIsNoVisitorUnderThePrefix(t *testing.T) {
	t.Parallel()
	f := newPages(t, WithAnonymous())
	for _, c := range []struct {
		name, method string
		hdr          []string
		want         int
	}{
		{"navigating GET, no credential", "GET", navSame, 303},
		{"fetch, no credential", "GET", fetchSame, 401},
		{"curl, no credential", "GET", nil, 401},
		{"cross-site POST with the cookie", "POST", hdrs(cookieOf("sess"), fetchCross, []string{"Origin", "https://evil.example"}), 401},
		{"same-site POST with the cookie", "POST", hdrs(cookieOf("sess"), fetchSite, []string{"Origin", "https://evil.example"}), 401},
	} {
		if w := f.do(c.method, "/app/orders", c.hdr...); w.Code != c.want {
			t.Errorf("%s: %d, want %d", c.name, w.Code, c.want)
		}
	}
	if f.seen.pageCount() != 0 || f.seen.mwCount() != 0 || f.sess.Load() != 0 {
		t.Errorf("a request with no credential reached the page (%d) or the middleware (%d), or the verifier (%d)", f.seen.pageCount(), f.seen.mwCount(), f.sess.Load())
	}
}

// R3: the cookie is read only for the same origin, or a navigating GET or HEAD.
func TestPagesTheCookieIsReadOnlyForTheSameOrigin(t *testing.T) {
	t.Parallel()
	pagesOnBothStores(t, cookieOnlyForTheSameOrigin)
}

func cookieOnlyForTheSameOrigin(t *testing.T, pg bool) {
	f := newPagesOn(t, pg)
	f.override = true
	evil := []string{"Origin", "https://evil.example"}
	for _, c := range []struct {
		name, method string
		hdr          []string
		want         int
		called       bool
	}{
		{"same-origin POST", "POST", fetchSame, 200, true},
		{"none POST", "POST", fetchNone, 200, true},
		{"cross-site POST, trusted origin", "POST", hdrs(fetchCross, evil), 401, false},
		{"same-site POST, trusted origin", "POST", hdrs(fetchSite, evil), 401, false},
		{"cross-site fetch GET", "GET", hdrs(fetchCross, evil), 401, false},
		{"cross-site navigating GET", "GET", navCross, 200, true},
		{"cross-site navigating HEAD", "HEAD", navCross, 200, true},
		{"cross-site navigating POST", "POST", hdrs(navCross, evil), 401, false},
		{"no fetch metadata (curl)", "GET", nil, 401, false},
		{"Origin alone", "GET", evil, 401, false},
		{"two Sec-Fetch-Site lines", "GET", []string{"Sec-Fetch-Site", "same-origin", "Sec-Fetch-Site", "same-origin"}, 401, false},
		{"two Sec-Fetch-Site lines on a navigation", "GET", []string{"Sec-Fetch-Site", "cross-site", "Sec-Fetch-Site", "cross-site", "Sec-Fetch-Mode", "navigate", "Sec-Fetch-Dest", "document"}, 303, false},
		{"two Sec-Fetch-Mode lines", "GET", []string{"Sec-Fetch-Site", "cross-site", "Sec-Fetch-Mode", "navigate", "Sec-Fetch-Mode", "navigate"}, 401, false},
		{"a value in another case", "GET", []string{"Sec-Fetch-Site", "Same-Origin"}, 401, false},
	} {
		before := f.sess.Load()
		hdr := hdrs(cookieOf("sess"), c.hdr)
		w := f.do(c.method, "/app/orders", hdr...)
		if w.Code != c.want || (f.sess.Load() > before) != c.called {
			t.Errorf("%s: %d (called %v), want %d (called %v)", c.name, w.Code, f.sess.Load() > before, c.want, c.called)
		}
		if w.Code == 401 && w.Code == c.want && c.method == "GET" && c.hdr != nil && w.Header().Get("Location") != "" {
			t.Errorf("%s: a 401 with a Location", c.name)
		}
	}
	// a navigating GET that a method-override middleware turns into a POST: the page is still read only, so its write through the api is refused
	if w := f.do("GET", "/app/override", hdrs(cookieOf("sess"), navCross, []string{"X-Method-Override", "POST"})...); w.Code != 403 {
		t.Errorf("a navigating GET turned into a POST by a middleware wrote through the api: %d", w.Code)
	}
}

// R3, Dest: a cross-site or same-site request carries the cookie only as a top-level document navigation, one Sec-Fetch-Dest: document. A frame
// (iframe, frame, embed, object), two Dest lines and none are no credential, and with no credential not even a 303 to the login.
func TestPagesAFramedPageGetsNoSession(t *testing.T) {
	t.Parallel()
	pagesOnBothStores(t, func(t *testing.T, pg bool) {
		f := newPagesOn(t, pg)
		for _, site := range []string{"cross-site", "same-site"} {
			nav := []string{"Sec-Fetch-Site", site, "Sec-Fetch-Mode", "navigate"}
			for _, c := range []struct {
				name string
				dest []string
				want int
			}{
				{"iframe", []string{"Sec-Fetch-Dest", "iframe"}, 401},
				{"frame", []string{"Sec-Fetch-Dest", "frame"}, 401},
				{"embed", []string{"Sec-Fetch-Dest", "embed"}, 401},
				{"object", []string{"Sec-Fetch-Dest", "object"}, 401},
				{"two Dest lines, document first", []string{"Sec-Fetch-Dest", "document", "Sec-Fetch-Dest", "iframe"}, 401},
				{"two Dest lines, document twice", []string{"Sec-Fetch-Dest", "document", "Sec-Fetch-Dest", "document"}, 401},
				{"none", nil, 401},
				{"another case", []string{"Sec-Fetch-Dest", "Document"}, 401},
				{"document", []string{"Sec-Fetch-Dest", "document"}, 200},
			} {
				for _, m := range []string{"GET", "HEAD"} {
					before := f.sess.Load()
					w := f.do(m, "/app/orders", hdrs(cookieOf("sess"), nav, c.dest)...)
					if called := f.sess.Load() > before; w.Code != c.want || called != (c.want == 200) || (c.want == 401 && w.Header().Get("Location") != "") {
						t.Errorf("%s %s %s: %d (verifier called %v) Location %q, want %d", site, m, c.name, w.Code, called, w.Header().Get("Location"), c.want)
					}
				}
				// without a cookie a framed navigation is no redirect to the login (no login page inside a foreign frame)
				if w := f.do("GET", "/app/orders", hdrs(nav, c.dest)...); (w.Code == 303) != (c.want == 200) || w.Code == 200 {
					t.Errorf("%s %s with no cookie: %d", site, c.name, w.Code)
				}
			}
		}
		// the same origin is as before: a framed page of its own origin is a fetch that carries the cookie (the answer says frame-ancestors)
		for _, dest := range [][]string{{"Sec-Fetch-Dest", "iframe"}, {"Sec-Fetch-Dest", "empty"}, nil, {"Sec-Fetch-Dest", "document", "Sec-Fetch-Dest", "iframe"}} {
			for _, m := range []string{"GET", "POST"} {
				if w := f.do(m, "/app/orders", hdrs(cookieOf("sess"), navSame[:4], dest)...); w.Code != 200 {
					t.Errorf("same-origin %s with Dest %v: %d, want 200", m, dest, w.Code)
				}
			}
		}
		if w := f.do("GET", "/app/orders", hdrs(cookieOf("sess"), fetchNone, []string{"Sec-Fetch-Dest", "iframe"})...); w.Code != 200 {
			t.Errorf("none with Dest iframe: %d", w.Code)
		}
	})
}

// R2: the cookie goes through the admission of a bearer.
func TestPagesTheCookieIsAdmittedAsABearerIs(t *testing.T) {
	t.Parallel()
	f := newPages(t)
	for _, c := range []struct {
		tok  string
		want int // of a fetch; a navigating GET is 303 where this is 401
	}{{"nope", 401}, {"mcpaud", 401}, {"down", 503}, {"panic", 500}, {"noactor", 500}} {
		w := f.do("GET", "/app/orders", hdrs(cookieOf(c.tok), fetchSame)...)
		n := f.do("GET", "/app/orders", hdrs(cookieOf(c.tok), navSame)...)
		wantNav := map[int]int{401: 303}[c.want]
		if wantNav == 0 {
			wantNav = c.want
		}
		if w.Code != c.want || n.Code != wantNav {
			t.Errorf("%s: fetch %d, navigation %d, want %d and %d", c.tok, w.Code, n.Code, c.want, wantNav)
		}
		if c.want == 503 && w.Header().Get("Retry-After") != "1" {
			t.Errorf("503 without Retry-After")
		}
		if strings.Contains(w.Body.String(), "boom") {
			t.Errorf("the panic's value is in the answer")
		}
	}
	if f.seen.pageCount() != 0 {
		t.Errorf("a refused session reached the page")
	}
	// a kind that is no kind is unknown, as for a bearer; and the principal is the one a bearer with the same verifier answer gets
	f.do("GET", "/app/orders", hdrs(cookieOf("robot"), fetchSame)...)
	if r := f.seen.lastPage(); r.actor != "lan" || r.kind != KindUnknown || r.p.Kind != KindUnknown {
		t.Errorf("a principal of an unknown kind: actor %q kind %v principal kind %v", r.actor, r.kind, r.p.Kind)
	}
	f.do("GET", "/app/orders", hdrs(cookieOf("agent"), fetchSame)...)
	if r := f.seen.lastPage(); r.kind != KindAgent {
		t.Errorf("an agent's session is kind %v", r.kind)
	}
	g2 := newPagesWith(t, func(ctx context.Context, tok string) (Principal, error) {
		return Principal{Actor: "lan", Kind: KindPerson, Scopes: []string{"a"}, Audience: restAud, Claims: map[string]any{"token_kind": "browser"}}, nil
	})
	g2.do("GET", "/app/orders", hdrs(cookieOf("x"), fetchSame)...)
	g2.do("GET", "/app/orders", hdrs(bearerOf("x"))...)
	g2.seen.mu.Lock()
	rows := g2.seen.pages
	g2.seen.mu.Unlock()
	if len(rows) != 2 || !rows[0].has || !reflect.DeepEqual(rows[0].p, rows[1].p) || rows[0].kind != rows[1].kind || rows[0].actor != rows[1].actor {
		t.Errorf("the principal of the cookie and of the bearer differ: %+v", rows)
	}
}

// newPagesWith is newPages where the verifier of WithAuth and of the Session is v.
func newPagesWith(t *testing.T, v Verifier) *pageFix {
	t.Helper()
	f := &pageFix{bearer: &atomic.Int32{}, sess: &atomic.Int32{}, seen: &pageSeen{}}
	pages := func(api http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			p, has := PrincipalFrom(r.Context())
			a := model.ActorFrom(r.Context())
			f.seen.mu.Lock()
			f.seen.pages = append(f.seen.pages, pageRow{method: r.Method, path: r.URL.Path, p: p, has: has, actor: a.ID, kind: a.Kind})
			f.seen.mu.Unlock()
		})
	}
	opts := append([]Option{WithAuth(authRes, v, "https://idp.example.com"), WithPublic(http.NotFoundHandler(), "/login"),
		WithPages("/app", pages, Session{Cookie: sidCookie, Verify: v, Login: "/login"})},
		allowAllSeed([]Interface{Order{}})...)
	a, err := newApp(context.Background(), resourcesOf(t, Order{}), envOf(), io.Discard, newConfig(append(opts, pgStore(t, []Interface{Order{}}, opts...))))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	f.app = a
	return f
}

// R4: no credential, a navigation goes to the login and anything else is a 401.
func TestPagesNoCredentialGoesToTheLoginOrIs401(t *testing.T) {
	t.Parallel()
	f := newPages(t)
	for _, m := range []string{"GET", "HEAD"} {
		w := f.do(m, "/app/invoices/7?a=1&b=x%20y", navSame...)
		want := "/login?return=" + url.QueryEscape("/app/invoices/7?a=1&b=x%20y")
		if w.Code != 303 || w.Header().Get("Location") != want {
			t.Errorf("%s: %d Location %q, want 303 %q", m, w.Code, w.Header().Get("Location"), want)
		}
	}
	if w := f.do("GET", "/app", navCross...); w.Code != 303 || w.Header().Get("Location") != "/login?return=%2Fapp" {
		t.Errorf("the prefix itself: %d %q", w.Code, w.Header().Get("Location"))
	}
	w := f.do("GET", "/app/x", fetchSame...)
	if w.Code != 401 || w.Header().Get("Content-Type") != "application/problem+json" || w.Header().Get("Location") != "" {
		t.Errorf("a fetch with no credential: %d %v", w.Code, w.Header())
	}
	if w := f.do("POST", "/app/x", navSame...); w.Code != 401 {
		t.Errorf("a navigating POST with no credential: %d", w.Code)
	}
	if w := f.do("GET", "/login"); w.Code != 200 || w.Body.String() != "login" {
		t.Errorf("the login without a credential: %d", w.Code)
	}
	if f.bearer.Load() != 0 || f.sess.Load() != 0 || f.seen.pageCount() != 0 {
		t.Errorf("a request with no credential called a verifier or reached the page")
	}
}

// Two cookies, or a value that is no token, are no credential; quotes are read as net/http reads them.
func TestPagesTheShapeOfTheCookie(t *testing.T) {
	t.Parallel()
	f := newPages(t)
	for _, c := range []struct {
		name string
		hdr  []string
		want int
	}{
		{"one", cookieOf("sess"), 200},
		{"quoted", cookieOf(`"sess"`), 200},
		{"among others", []string{"Cookie", "a=b; " + sidCookie + "=sess; c=d"}, 200},
		{"two in one line", []string{"Cookie", sidCookie + "=sess; " + sidCookie + "=sess"}, 303},
		{"two lines", []string{"Cookie", sidCookie + "=sess", "Cookie", sidCookie + "=sess"}, 303},
		{"a space", []string{"Cookie", sidCookie + "=se ss"}, 303},
		{"empty", cookieOf(""), 303},
		{"a comma", cookieOf("a,b"), 303},
		{"another name", []string{"Cookie", "sid=sess"}, 303},
		{"without the prefix of the name", []string{"Cookie", "z0_sid=sess"}, 303},
	} {
		if w := f.do("GET", "/app/x", hdrs(c.hdr, navSame)...); w.Code != c.want {
			t.Errorf("%s: %d, want %d", c.name, w.Code, c.want)
		}
	}
	for _, tok := range f.tokens {
		if tok != "sess" {
			t.Errorf("the verifier was asked about %q", tok)
		}
	}
	if len(f.tokens) != 3 {
		t.Errorf("the verifier was called %d times, want 3 (the three good cookies)", len(f.tokens))
	}
}

// The page sees no Authorization header and no session cookie; its other cookies and headers are kept.
func TestPagesThePageSeesNoCredential(t *testing.T) {
	t.Parallel()
	f := newPages(t)
	f.do("GET", "/app/x", hdrs([]string{"Cookie", "a=b; " + sidCookie + "=sess; c=d", "X-Keep", "yes"}, navSame)...)
	if r := f.seen.lastPage(); r.cookie != "a=b; c=d" || r.keep != "yes" || r.auth != "" || r.actor != "lan" {
		t.Errorf("the page saw %+v", r)
	}
	f.do("GET", "/app/x", hdrs(bearerOf("rest"), cookieOf("zzz"), []string{"X-Keep", "yes"}, fetchSame)...)
	if r := f.seen.lastPage(); r.cookie != "" || r.keep != "yes" || r.auth != "" || r.actor != "ann" {
		t.Errorf("a page reached by a bearer saw %+v", r)
	}
}

// R5: every answer under the prefix is no-store and varies on the cookie.
func TestPagesEveryAnswerUnderThePrefixIsNoStore(t *testing.T) {
	t.Parallel()
	f := newPages(t)
	for _, c := range []struct {
		name, path string
		hdr        []string
		want       int
	}{
		{"200", "/app/x", hdrs(cookieOf("sess"), fetchSame), 200},
		{"a handler that set public", "/app/cache", hdrs(cookieOf("sess"), fetchSame), 200},
		{"303", "/app/x", navSame, 303},
		{"401", "/app/x", fetchSame, 401},
		{"503", "/app/x", hdrs(cookieOf("down"), fetchSame), 503},
		{"500", "/app/x", hdrs(cookieOf("panic"), fetchSame), 500},
		{"404 of an unclean path", "/app/../x", hdrs(cookieOf("sess"), fetchSame), 404},
		{"a bearer", "/app/x", bearerOf("rest"), 200},
		{"a bad bearer", "/app/x", bearerOf("nope"), 401},
	} {
		w := f.do("GET", c.path, c.hdr...)
		vary := strings.Join(w.Header().Values("Vary"), ",")
		if w.Code != c.want || w.Header().Get("Cache-Control") != "no-store" || !strings.Contains(vary, "Cookie") || !strings.Contains(vary, "Authorization") {
			t.Errorf("%s: %d Cache-Control %q Vary %q", c.name, w.Code, w.Header().Get("Cache-Control"), vary)
		}
		if c.path == "/app/cache" && !strings.Contains(vary, "Accept") {
			t.Errorf("the Vary of the page was lost: %q", vary)
		}
	}
	// outside the prefix the rule of a bearer is unchanged: private, no-cache, Vary: Authorization only
	if w := f.do("GET", "/orders", bearerOf("rest")...); w.Header().Get("Cache-Control") != "private, no-cache" || strings.Contains(strings.Join(w.Header().Values("Vary"), ","), "Cookie") {
		t.Errorf("outside the prefix: %v", w.Header())
	}
}

// Framing: every answer under the prefix refuses to be framed, and a policy of the handler is kept beside z0's directive (a browser applies every
// Content-Security-Policy header, so Add keeps the handler's script-src and Set would erase it).
func TestPagesEveryAnswerUnderThePrefixRefusesFraming(t *testing.T) {
	t.Parallel()
	f := newPages(t)
	for _, c := range []struct {
		name, path string
		hdr        []string
		want       int
	}{
		{"200", "/app/x", hdrs(cookieOf("sess"), fetchSame), 200},
		{"a handler with its own policy", "/app/cache", hdrs(cookieOf("sess"), fetchSame), 200},
		{"303", "/app/x", navSame, 303},
		{"401", "/app/x", fetchSame, 401},
		{"503", "/app/x", hdrs(cookieOf("down"), fetchSame), 503},
		{"500", "/app/x", hdrs(cookieOf("panic"), fetchSame), 500},
		{"404 of an unclean path", "/app/../x", hdrs(cookieOf("sess"), fetchSame), 404},
		{"a bearer", "/app/x", bearerOf("rest"), 200},
		{"a bad bearer", "/app/x", bearerOf("nope"), 401},
		{"a framed navigation", "/app/x", hdrs(cookieOf("sess"), navCross[:4], []string{"Sec-Fetch-Dest", "iframe"}), 401},
	} {
		w := f.do("GET", c.path, c.hdr...)
		if w.Code != c.want || !slices.Contains(w.Header().Values("Content-Security-Policy"), "frame-ancestors 'none'") || !slices.Equal(w.Header().Values("X-Frame-Options"), []string{"DENY"}) {
			t.Errorf("%s: %d Content-Security-Policy %q X-Frame-Options %q", c.name, w.Code, w.Header().Values("Content-Security-Policy"), w.Header().Values("X-Frame-Options"))
		}
	}
	w := f.do("GET", "/app/cache", hdrs(cookieOf("sess"), fetchSame)...)
	if !slices.Contains(w.Header().Values("Content-Security-Policy"), "script-src 'self'; frame-ancestors *") {
		t.Errorf("the policy of the handler was erased: %q", w.Header().Values("Content-Security-Policy"))
	}
	// outside the prefix z0 sets neither
	if w := f.do("GET", "/orders", bearerOf("rest")...); w.Header().Get("Content-Security-Policy") != "" || w.Header().Get("X-Frame-Options") != "" {
		t.Errorf("outside the prefix: %v", w.Header())
	}
}

// R7: a declaration that opens a hole is a setup error.
func TestPagesTheDeclarationIsChecked(t *testing.T) {
	t.Parallel()
	v := verifier(&atomic.Int32{})
	ok := func(http.Handler) http.Handler { return http.NotFoundHandler() }
	sess := func(cookie, login string) Session { return Session{Cookie: cookie, Verify: v, Login: login} }
	pub := WithPublic(http.NotFoundHandler(), "/login", "/other/page")
	auth := WithAuth(authRes, v, "https://idp.example.com")
	for _, c := range []struct {
		name string
		opts []Option
		ok   bool
	}{
		{"right", []Option{auth, pub, WithPages("/app", ok, sess(sidCookie, "/login"))}, true},
		{"deeper prefix", []Option{auth, pub, WithPages("/ui/app", ok, sess(sidCookie, "/login"))}, true},
		{"no WithAuth", []Option{pub, WithPages("/app", ok, sess(sidCookie, "/login"))}, false},
		{"twice", []Option{auth, pub, WithPages("/app", ok, sess(sidCookie, "/login")), WithPages("/app", ok, sess(sidCookie, "/login"))}, false},
		{"prefix /", []Option{auth, pub, WithPages("/", ok, sess(sidCookie, "/login"))}, false},
		{"prefix /app/", []Option{auth, pub, WithPages("/app/", ok, sess(sidCookie, "/login"))}, false},
		{"prefix app", []Option{auth, pub, WithPages("app", ok, sess(sidCookie, "/login"))}, false},
		{"prefix empty", []Option{auth, pub, WithPages("", ok, sess(sidCookie, "/login"))}, false},
		{"prefix not clean", []Option{auth, pub, WithPages("/a/../app", ok, sess(sidCookie, "/login"))}, false},
		{"a resource", []Option{auth, pub, WithPages("/orders", ok, sess(sidCookie, "/login"))}, false},
		{"under a resource", []Option{auth, pub, WithPages("/orders/x", ok, sess(sidCookie, "/login"))}, false},
		{"/mcp", []Option{auth, pub, WithPages("/mcp", ok, sess(sidCookie, "/login"))}, false},
		{"/batch", []Option{auth, pub, WithPages("/batch", ok, sess(sidCookie, "/login"))}, false},
		{"/openapi.json", []Option{auth, pub, WithPages("/openapi.json", ok, sess(sidCookie, "/login"))}, false},
		{"/catalogue.json", []Option{auth, pub, WithPages("/catalogue.json", ok, sess(sidCookie, "/login"))}, false},
		{"/_explorer", []Option{auth, pub, WithPages("/_explorer", ok, sess(sidCookie, "/login"))}, false},
		{"/healthz", []Option{auth, pub, WithPages("/healthz", ok, sess(sidCookie, "/login"))}, false},
		{"/.well-known", []Option{auth, pub, WithPages("/.well-known", ok, sess(sidCookie, "/login"))}, false},
		{"under /.well-known", []Option{auth, pub, WithPages("/.well-known/x", ok, sess(sidCookie, "/login"))}, false},
		{"a public path", []Option{auth, pub, WithPages("/login", ok, sess(sidCookie, "/login"))}, false},
		{"over a public path", []Option{auth, pub, WithPages("/other", ok, sess(sidCookie, "/login"))}, false},
		{"WithCrossOrigin under it", []Option{auth, pub, WithCrossOrigin("/app/x"), WithPages("/app", ok, sess(sidCookie, "/login"))}, false},
		{"a cookie without __Host-", []Option{auth, pub, WithPages("/app", ok, sess("sid", "/login"))}, false},
		{"only __Host-", []Option{auth, pub, WithPages("/app", ok, sess("__Host-", "/login"))}, false},
		{"a cookie name with a space", []Option{auth, pub, WithPages("/app", ok, sess("__Host-a b", "/login"))}, false},
		{"a Login that is not public", []Option{auth, pub, WithPages("/app", ok, sess(sidCookie, "/signin"))}, false},
		{"no Login", []Option{auth, pub, WithPages("/app", ok, sess(sidCookie, ""))}, false},
		{"nil pages", []Option{auth, pub, WithPages("/app", nil, sess(sidCookie, "/login"))}, false},
		{"nil Verify", []Option{auth, pub, WithPages("/app", ok, Session{Cookie: sidCookie, Login: "/login"})}, false},
	} {
		a, err := newApp(context.Background(), resourcesOf(t, Order{}), envOf(), io.Discard, newConfig(append(append([]Option(nil), c.opts...), pgStore(t, []Interface{Order{}}, c.opts...))))
		if a != nil {
			a.Close()
		}
		if (err == nil) != c.ok || (err != nil && exitCode(err) != 2) {
			t.Errorf("%s: err %v (exit %d), want ok=%v", c.name, err, exitCode(err), c.ok)
		}
	}
	// a function that makes no handler
	if _, err := newApp(context.Background(), resourcesOf(t, Order{}), envOf(), io.Discard, newConfig([]Option{auth, pub, WithPages("/app", func(http.Handler) http.Handler { return nil }, sess(sidCookie, "/login")), pgStore(t, []Interface{Order{}}, auth, pub,
		WithPages("/app", func(http.Handler) http.Handler { return nil }, sess(sidCookie, "/login")))})); err == nil || exitCode(err) != 2 {
		t.Errorf("a function that made no handler: %v", err)
	}
}

// A request reaches the pages by the mark authenticate gave it, never by its path: a middleware that rewrites the path changes neither.
func TestPagesAreReachedByTheMarkAndNotByThePath(t *testing.T) {
	t.Parallel()
	f := newPages(t, WithAnonymous())
	// a marked request to the pages whose path a middleware sets to the API's is still the page's, and never the API's
	f.rewrite = map[string]string{"/app/x": "/orders"}
	if w := f.do("GET", "/app/x", hdrs(cookieOf("sess"), fetchSame)...); w.Code != 200 || w.Body.String() != "page" || f.seen.lastPage().path != "/orders" {
		t.Errorf("a marked request rewritten to /orders: %d %q, the page saw %q", w.Code, w.Body, f.seen.lastPage().path)
	}
	// a request of the API, a visitor's or a bearer's, whose path a middleware sets under the prefix is never a page's
	f.rewrite = map[string]string{"/orders": "/app/x"}
	n := f.seen.pageCount()
	for _, h := range [][]string{nil, bearerOf("rest")} {
		if w := f.do("GET", "/orders", h...); w.Body.String() == "page" || f.seen.pageCount() != n {
			t.Errorf("a request of the API (%v) rewritten to /app/x reached the page: %d %q", h, w.Code, w.Body)
		}
	}
	// /apple is not under /app, whatever string it starts with
	if w := f.do("GET", "/apple", bearerOf("rest")...); w.Body.String() == "page" || f.seen.pageCount() != n {
		t.Errorf("a bearer on /apple reached the page: %d %q", w.Code, w.Body)
	}
}

// R8: the pages run inside the WithMiddleware chain.
func TestPagesRunInsideTheMiddlewareChain(t *testing.T) {
	t.Parallel()
	f := newPages(t)
	w := f.do("GET", "/app/x", hdrs(cookieOf("sess"), fetchSame)...)
	if w.Header().Get("X-Mw") != "ran" || f.seen.mwCount() != 1 || f.seen.pageCount() != 1 {
		t.Errorf("the middleware: %v, %d, pages %d", w.Header(), f.seen.mwCount(), f.seen.pageCount())
	}
}

// D6: the api of a page carries the page's principal, never Internal or a handler; no /mcp; reads only for a page reached by a read.
func TestPagesTheAPIOfAPage(t *testing.T) {
	t.Parallel()
	pagesOnBothStores(t, theAPIOfAPage)
}

func theAPIOfAPage(t *testing.T, pg bool) {
	f := newPagesOn(t, pg)
	// the page is asked by GET (a read) unless the test says otherwise; it makes the call its query names through the api
	via := func(page, m, to, body string, hdr ...string) *httptest.ResponseRecorder {
		return f.do(page, "/app/call?"+url.Values{"m": {m}, "to": {to}, "body": {body}}.Encode(), hdr...)
	}
	call := func(m, to, body string, hdr ...string) *httptest.ResponseRecorder {
		return via("GET", m, to, body, hdr...)
	}
	// a read: the principal's actor and kind, not Internal, no handler
	if w := call("GET", "/orders", "", hdrs(cookieOf("sess"), navCross)...); w.Code != 200 {
		t.Fatalf("a read through the api: %d %s", w.Code, w.Body)
	}
	s := f.seen
	s.mu.Lock()
	n := len(s.internals)
	var in bool
	var h, a string
	var k Kind
	var pr Principal
	if n > 0 {
		in, h, a, k, pr = s.internals[n-1], s.handlers[n-1], s.actors[n-1], s.kinds[n-1], s.principals[n-1]
	}
	s.mu.Unlock()
	if n == 0 || in || h != "" || a != "lan" || k != KindPerson {
		t.Errorf("the rule saw internal=%v handler=%q actor=%q kind=%v (%d asks)", in, h, a, k, n)
	}
	if page := f.seen.lastPage(); !page.has || !reflect.DeepEqual(pr, page.p) {
		t.Errorf("the api of a page carried the principal %+v, the page had %+v", pr, page.p)
	}
	// /mcp is refused, in every form, for a page that may write (a same-origin POST) and for one that may not
	for _, to := range []string{"/mcp", "//mcp", "/./mcp", "/mcp/../mcp"} {
		if w := via("POST", "POST", to, `{}`, hdrs(cookieOf("sess"), fetchSame)...); w.Code != 403 || !strings.Contains(w.Body.String(), "MCP") {
			t.Errorf("the api of a page reached %s by a POST: %d %s", to, w.Code, w.Body)
		}
		if w := call("GET", to, ``, hdrs(cookieOf("sess"), navSame)...); w.Code != 403 || !strings.Contains(w.Body.String(), "MCP") {
			t.Errorf("the api of a page reached %s by a GET: %d %s", to, w.Code, w.Body)
		}
	}
	// a page reached by GET or HEAD writes nothing: POST, PATCH, DELETE and a move are refused; reads are allowed
	for _, m := range []string{"POST", "PATCH", "DELETE", "PUT"} {
		for _, hdr := range [][]string{hdrs(cookieOf("sess"), navCross), hdrs(cookieOf("sess"), navSame), hdrs(bearerOf("rest"))} {
			if w := call(m, "/orders", `{"number":"X"}`, hdr...); w.Code != 403 {
				t.Errorf("%s through the api of a page reached by a read: %d %s", m, w.Code, w.Body)
			}
		}
	}
	if w := call("POST", "/orders/00000000-0000-4000-8000-000000000000/move", `{}`, hdrs(cookieOf("sess"), navCross)...); w.Code != 403 {
		t.Errorf("a move through the api of a page reached by a read: %d", w.Code)
	}
	if w := call("HEAD", "/orders", "", hdrs(cookieOf("sess"), navCross)...); w.Code != 200 {
		t.Errorf("a HEAD through the api of a page reached by a read: %d", w.Code)
	}
	// a page reached by HEAD is a read too: its writes are refused
	for _, m := range []string{"POST", "PATCH", "DELETE", "PUT"} {
		if w := via("HEAD", m, "/orders", `{"number":"X"}`, hdrs(cookieOf("sess"), navCross)...); w.Code != 403 {
			t.Errorf("%s through the api of a page reached by HEAD: %d", m, w.Code)
		}
	}
	// a page that calls api with a context that is not its request's (no mark) writes and reads nothing, even when the page was reached by a write
	s.mu.Lock()
	asked := len(s.internals)
	s.mu.Unlock()
	for _, m := range []string{"GET", "POST"} {
		q := url.Values{"m": {m}, "to": {"/orders"}, "body": {`{"number":"X"}`}, "ctx": {"none"}}.Encode()
		if w := f.do("POST", "/app/call?"+q, hdrs(cookieOf("sess"), fetchSame)...); w.Code != 403 {
			t.Errorf("%s through the api of a page with no mark: %d %s", m, w.Code, w.Body)
		}
	}
	s.mu.Lock()
	reached := len(s.internals) - asked
	s.mu.Unlock()
	if reached != 0 {
		t.Errorf("a call of a page with no mark reached the rule %d times", reached)
	}
	// a same-origin POST page writes
	if w := via("POST", "POST", "/orders", `{"number":"W"}`, hdrs(cookieOf("sess"), fetchSame)...); w.Code != 201 {
		t.Errorf("a write through the api of a same-origin page: %d %s", w.Code, w.Body)
	}
}
