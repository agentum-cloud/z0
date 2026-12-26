// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package ui_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/ui"
)

// site is an application with the two resources of the module, the pages at /app and a login that is only a public path. A browser is not
// needed: what it would do is a request with the headers it sends.
type site struct {
	t   *testing.T
	srv *httptest.Server
	ui  *ui.UI
}

func newSite(t *testing.T, opts ...ui.Option) *site {
	t.Helper()
	schemas := []z0.Interface{ui.UITheme{}, ui.UIAppearance{}}
	u, err := ui.New(schemas, append([]ui.Option{ui.WithSession(z0.Session{Cookie: "__Host-z0_session", Verify: verify, Login: "/login"})}, opts...)...)
	if err != nil {
		t.Fatal(err)
	}
	login := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "login") })
	newPG(t)
	app, err := z0.New(schemas, append([]z0.Option{u.Plugin()}, z0.WithSeed(ui.Seed()), z0.WithAuth(aud, verify, "https://idp.test"), withPublic(login, "/login"))...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	srv := httptest.NewServer(app)
	t.Cleanup(srv.Close)
	return &site{t: t, srv: srv, ui: u}
}

// navigation and fetch are the headers a browser sends for a click on a link and for a call of the page's own script.
var (
	navigation = map[string]string{"Sec-Fetch-Site": "none", "Sec-Fetch-Mode": "navigate", "Sec-Fetch-Dest": "document"}
	fetch      = map[string]string{"Sec-Fetch-Site": "same-origin", "Sec-Fetch-Mode": "cors", "Sec-Fetch-Dest": "empty"}
)

// signedIn is a cookie of a person the verifier knows.
const signedIn = "__Host-z0_session=person"

type answer struct {
	status int
	body   string
	header http.Header
}

func (s *site) do(method, target, cookie string, headers ...map[string]string) answer {
	s.t.Helper()
	req, err := http.NewRequest(method, s.srv.URL+target, nil)
	if err != nil {
		s.t.Fatal(err)
	}
	req.Host = "localhost"
	if cookie != "" {
		req.Header.Set("Cookie", cookie)
	}
	for _, h := range headers {
		for k, v := range h {
			req.Header.Set(k, v)
		}
	}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		s.t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	b, _ := io.ReadAll(res.Body)
	return answer{res.StatusCode, string(b), res.Header}
}

//testhygiene:serial t.Setenv: the environment is the process's
func TestAPageWithNoSessionIsSentToTheLogin(t *testing.T) {
	s := newSite(t)
	for target, want := range map[string]string{"/app": "/login?return=%2Fapp", "/app/ui_themes/x/edit": "/login?return=%2Fapp%2Fui_themes%2Fx%2Fedit"} {
		if a := s.do("GET", target, "", navigation); a.status != 303 || a.header.Get("Location") != want {
			t.Errorf("GET %s with no session = %d, Location %q; want 303 to %q", target, a.status, a.header.Get("Location"), want)
		}
	}
	if a := s.do("GET", "/app", "", fetch); a.status != 401 {
		t.Errorf("a script's call with no session = %d; want 401", a.status)
	}
}

var (
	nonceOf  = regexp.MustCompile(`'nonce-([A-Za-z0-9+/=_-]+)'`)
	configIn = regexp.MustCompile(`(?s)<script type="application/json" id="z0-ui"[^>]*>(.*?)</script>`)
	filesIn  = regexp.MustCompile(`(?:src|href)="(/app-assets/[^"]+)"`)
)

// policy is the Content-Security-Policy header of a page that names a nonce, with the nonce.
func policy(t *testing.T, h http.Header) (string, string) {
	t.Helper()
	for _, p := range h.Values("Content-Security-Policy") {
		if m := nonceOf.FindStringSubmatch(p); m != nil {
			return p, m[1]
		}
	}
	t.Fatalf("no Content-Security-Policy with a nonce: %q", h.Values("Content-Security-Policy"))
	return "", ""
}

//testhygiene:serial t.Setenv: the environment is the process's
func TestAPersonWithASessionGetsThePageWithAFreshNonceUnderAStrictPolicy(t *testing.T) {
	s := newSite(t)
	a := s.do("GET", "/app/ui_themes", signedIn, navigation)
	if a.status != 200 || !strings.HasPrefix(a.header.Get("Content-Type"), "text/html") {
		t.Fatalf("GET /app/ui_themes = %d %s", a.status, a.header.Get("Content-Type"))
	}
	csp, nonce := policy(t, a.header)
	if len(nonce) < 16 || strings.Contains(csp, "unsafe-") {
		t.Errorf("the policy %q has a nonce of %q or an unsafe source", csp, nonce)
	}
	// the whole header, exactly: a script runs only with this request's nonce (never because it is of the same origin: the origin serves what
	// people stored), and a script it loads loads others; no plugin; nothing is inline
	const want = "default-src 'self'; script-src 'nonce-%[1]s' 'strict-dynamic'; object-src 'none'; style-src 'self' 'nonce-%[1]s'; img-src 'self' data:; font-src 'self'; connect-src 'self'; base-uri 'none'; form-action 'self'"
	if csp != fmt.Sprintf(want, nonce) {
		t.Errorf("the policy is\n%s\nwant\n%s", csp, fmt.Sprintf(want, nonce))
	}
	if !slices.ContainsFunc(a.header.Values("Content-Security-Policy"), func(p string) bool { return strings.Contains(p, "frame-ancestors 'none'") }) {
		t.Errorf("no frame-ancestors 'none' beside the policy: %q", a.header.Values("Content-Security-Policy"))
	}
	if cc := a.header.Get("Cache-Control"); !strings.Contains(cc, "no-store") {
		t.Errorf("the page is cached: Cache-Control %q", cc)
	}
	if a.header.Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("the page has no nosniff: %q", a.header.Get("X-Content-Type-Options"))
	}
	// the nonce is on every script and link the build wrote, and no mark is left
	if strings.Contains(a.body, "__Z0_") || !strings.Contains(a.body, `<html lang="en" class="">`) {
		t.Errorf("a mark is left, or the language is not written:\n%s", a.body)
	}
	if n := strings.Count(a.body, `nonce="`+nonce+`"`); n < 3 || strings.Count(a.body, `nonce="`) != n {
		t.Errorf("%d tags carry this request's nonce, %d carry one", n, strings.Count(a.body, `nonce="`))
	}
	if _, again := policy(t, s.do("GET", "/app", signedIn, navigation).header); again == nonce {
		t.Error("two requests got the same nonce")
	}
	if h := s.do("HEAD", "/app", signedIn, navigation); h.status != 200 || h.body != "" {
		t.Errorf("HEAD /app = %d with %d bytes", h.status, len(h.body))
	}
	if p := s.do("POST", "/app", signedIn, fetch); p.status != 405 {
		t.Errorf("POST /app = %d; want 405", p.status)
	}
}

// The page names the files of the bundle, the config names the same files, and each is served by its hashed name with no session.
//
//testhygiene:serial t.Setenv: the environment is the process's
func TestThePageConfigNamesTheFilesAndEachIsServedImmutable(t *testing.T) {
	s := newSite(t)
	a := s.do("GET", "/app", signedIn, navigation)
	m := configIn.FindStringSubmatch(a.body)
	if m == nil {
		t.Fatalf("no config element in the page:\n%s", a.body)
	}
	var c struct {
		Version   int                        `json:"version"`
		Prefix    string                     `json:"prefix"`
		API       string                     `json:"api"`
		Assets    []string                   `json:"assets"`
		Empty     bool                       `json:"empty"`
		Resources map[string]json.RawMessage `json:"resources"`
	}
	if err := json.Unmarshal([]byte(m[1]), &c); err != nil {
		t.Fatalf("the config is not JSON: %v\n%s", err, m[1])
	}
	if c.Version != 1 || c.Prefix != "/app" || c.API != "/app/api" || !c.Empty || c.Resources == nil { // (the theme is the module's own, not a resource of the application)
		t.Errorf("the config is %s", m[1])
	}
	var named []string
	for _, f := range filesIn.FindAllStringSubmatch(a.body, -1) {
		if path.Ext(f[1]) != ".woff2" { // (the font of the head: TestTheHeadOfThePage)
			named = append(named, f[1])
		}
	}
	slices.Sort(named)
	if !slices.Equal(named, c.Assets) || len(named) < 2 {
		t.Fatalf("the page names %v, the config %v", named, c.Assets)
	}
	for _, p := range c.Assets {
		got := s.do("GET", p, "") // no cookie, no headers of a browser: a file is public
		want, err := os.ReadFile(path.Join("dist", path.Base(p)))
		if err != nil {
			t.Fatal(err)
		}
		if got.status != 200 || got.body != string(want) {
			t.Errorf("GET %s = %d with %d bytes; want the %d bytes of dist", p, got.status, len(got.body), len(want))
		}
		if cc := got.header.Get("Cache-Control"); cc != "public, max-age=31536000, immutable" {
			t.Errorf("GET %s: Cache-Control %q", p, cc)
		}
		if got.header.Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("GET %s: no nosniff", p)
		}
		ext := path.Ext(p)
		if ct := got.header.Get("Content-Type"); (ext == ".js" && !strings.Contains(ct, "javascript")) || (ext == ".css" && !strings.HasPrefix(ct, "text/css")) {
			t.Errorf("GET %s: Content-Type %q", p, ct)
		}
		if h := s.do("HEAD", p, ""); h.status != 200 || h.body != "" {
			t.Errorf("HEAD %s = %d with %d bytes", p, h.status, len(h.body))
		}
	}
	// the font the stylesheet names is public too (the page does not name it): the type, the cache and nosniff of a font
	fonts, err := filepath.Glob("dist/inter-latin-wght-normal-*.woff2")
	if err != nil || len(fonts) != 1 {
		t.Fatalf("the bundle holds %v (%v), want one Inter file", fonts, err)
	}
	if f := s.do("GET", "/app-assets/"+path.Base(fonts[0]), ""); f.status != 200 || f.header.Get("Content-Type") != "font/woff2" ||
		f.header.Get("Cache-Control") != "public, max-age=31536000, immutable" || f.header.Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("GET the font = %d %q %q", f.status, f.header.Get("Content-Type"), f.header.Get("Cache-Control"))
	}
	for _, p := range []string{"/app-assets/nope.js", "/app-assets/index.html", "/app-assets/manifest.json", "/app-assets/", "/app-assets"} {
		// not a public path: z0 answers it as any path outside the API, which has no bearer token (401), never with a file
		if got := s.do("GET", p, ""); got.status != 401 && got.status != 404 {
			t.Errorf("GET %s = %d; want 401 or 404 (only the files of the manifest are served)", p, got.status)
		}
	}
	if got := s.do("POST", c.Assets[0], ""); got.status != 405 {
		t.Errorf("POST %s = %d; want 405", c.Assets[0], got.status)
	}
}

// The licences of the code the bundle ships are public at a name that does not change, and are not cached as a file that never changes; the
// page does not load them, so the config does not list them.
//
//testhygiene:serial t.Setenv: the environment is the process's
func TestTheNoticesAreServedAtAStablePathAndNotImmutable(t *testing.T) {
	s := newSite(t)
	const p = "/app-assets/THIRD-PARTY-NOTICES.txt"
	want, err := os.ReadFile("dist/THIRD-PARTY-NOTICES.txt")
	if err != nil {
		t.Fatal(err)
	}
	a := s.do("GET", p, "") // no cookie: public
	if a.status != 200 || a.body != string(want) || !strings.HasPrefix(a.header.Get("Content-Type"), "text/plain") || a.header.Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("GET %s = %d %s, %d bytes (want 200 text/plain, the %d bytes of dist, nosniff)", p, a.status, a.header.Get("Content-Type"), len(a.body), len(want))
	}
	if cc := a.header.Get("Cache-Control"); strings.Contains(cc, "immutable") || !strings.Contains(cc, "max-age") {
		t.Errorf("Cache-Control %q: the file has a stable name and must not be immutable", cc)
	}
	if h := s.do("HEAD", p, ""); h.status != 200 || h.body != "" {
		t.Errorf("HEAD %s = %d with %d bytes", p, h.status, len(h.body))
	}
	if got := s.do("POST", p, ""); got.status != 405 {
		t.Errorf("POST %s = %d; want 405", p, got.status)
	}
	if page := s.do("GET", "/app", signedIn, navigation); strings.Contains(page.body, "THIRD-PARTY") {
		t.Error("the page names the notices file")
	}
}

//testhygiene:serial t.Setenv: the environment is the process's
func TestTheAPIOfThePageAnswersThroughTheSessionAndRefusesWithout(t *testing.T) {
	s := newSite(t)
	a := s.do("GET", "/app/api/ui_themes", signedIn, fetch)
	var page struct {
		Items []json.RawMessage `json:"items"`
	}
	if a.status != 200 || json.Unmarshal([]byte(a.body), &page) != nil || page.Items == nil {
		t.Fatalf("GET /app/api/ui_themes through the session = %d %s", a.status, a.body)
	}
	if a := s.do("GET", "/app/api/ui_themes", "", fetch); a.status != 401 {
		t.Errorf("with no session = %d; want 401", a.status)
	}
	if a := s.do("GET", "/app/api/ui_themes", "__Host-z0_session=unknown", fetch); a.status != 401 {
		t.Errorf("with a session nobody knows = %d; want 401", a.status)
	}
	// the cookie is a credential of a call from the page's own origin only
	if a := s.do("GET", "/app/api/ui_themes", signedIn, map[string]string{"Sec-Fetch-Site": "cross-site", "Sec-Fetch-Mode": "cors"}); a.status != 401 {
		t.Errorf("from another site = %d; want 401", a.status)
	}
	if a := s.do("GET", "/app/api", signedIn, fetch); a.status != 404 {
		t.Errorf("GET /app/api = %d; want 404", a.status)
	}
	// the API is the person's own: what the session may not do is refused as the API refuses it
	if a := s.do("DELETE", "/app/api/ui_themes/none", signedIn, fetch); a.status == 200 || a.status == 204 {
		t.Errorf("DELETE of a theme that is not there = %d", a.status)
	}
}

// The page holds a mark of the person it was given to and sends it with every call. When somebody else has signed in since, the call is refused before
// the API sees it, a read and a write: the API would do it in the name of the new person. A call with no mark is another page's, and goes on.
//
//testhygiene:serial t.Setenv: the environment is the process's
func TestACallOfAPageThatWasGivenToSomebodyElseNeverReachesTheAPI(t *testing.T) {
	named := func(ctx context.Context, tok string) (z0.Principal, error) {
		p, err := verify(ctx, "person")
		p.Actor = tok
		return p, err
	}
	s := newSite(t, ui.WithSession(z0.Session{Cookie: "__Host-z0_session", Verify: named, Login: "/login"}))
	mark := func(who string) string {
		t.Helper()
		a := s.do("GET", "/app", "__Host-z0_session="+who, navigation)
		if c := a.header.Values("Set-Cookie"); len(c) != 0 {
			t.Errorf("the page sets a cookie: %q", c)
		}
		var c struct {
			User struct{ Mark string } `json:"user"`
		}
		if m := configIn.FindStringSubmatch(a.body); m == nil || json.Unmarshal([]byte(m[1]), &c) != nil {
			t.Fatalf("no config in the page of %s", who)
		}
		return c.User.Mark
	}
	mine, theirs := mark("person"), mark("another")
	if mine == "" || mine != mark("person") || mine == theirs {
		t.Fatalf("the mark %q changes with a load, or not with the person (%q)", mine, theirs)
	}
	for _, c := range []struct {
		name, method, target, mark, session string
		status                              int
		code                                string
	}{
		{"the person of the page reads", "GET", "/app/api/ui_themes", mine, "person", 200, ""},
		{"another reads", "GET", "/app/api/ui_themes", mine, "another", 401, "another_person"},
		{"another changes", "DELETE", "/app/api/ui_themes/none", mine, "another", 401, "another_person"},
		{"the person of the page changes", "DELETE", "/app/api/ui_themes/none", mine, "person", 404, "not_found"}, // what the API says of it
		{"a page of the application's own, which sends none", "GET", "/app/api/ui_themes", "", "another", 200, ""},
		{"a session nobody knows", "GET", "/app/api/ui_themes", mine, "", 401, "unauthorized"},
	} {
		h := map[string]string{"If-Match": `"1"`}
		if c.mark != "" {
			h["Z0-Person"] = c.mark
		}
		cookie := ""
		if c.session != "" {
			cookie = "__Host-z0_session=" + c.session
		}
		a := s.do(c.method, c.target, cookie, fetch, h)
		var p struct{ Code string }
		_ = json.Unmarshal([]byte(a.body), &p)
		if a.status != c.status || p.Code != c.code {
			t.Errorf("%s: %s %s = %d %q; want %d %q\n%s", c.name, c.method, c.target, a.status, p.Code, c.status, c.code, a.body)
		}
		if c.code == "another_person" && (a.header.Get("Content-Type") != "application/problem+json" || a.header.Get("WWW-Authenticate") == "" || a.header.Get("Cache-Control") != "no-store") {
			t.Errorf("%s: the refusal has the headers %v", c.name, a.header)
		}
	}
}

// Who may hold the cookie is the whole business of the session's Verify (z0.WithPages trusts it): this module adds no check of its own. A
// verifier that admits every token the API admits lets a service's or an agent's token open the page as a cookie; one that admits browser-session
// tokens only (the identity module's) refuses them.
//
//testhygiene:serial t.Setenv: the environment is the process's
func TestTheCookieAdmitsWhatTheVerifierOfTheSessionAdmitsAndNothingMore(t *testing.T) {
	browserOnly := func(ctx context.Context, tok string) (z0.Principal, error) {
		p, err := verify(ctx, tok)
		if err == nil && p.Kind != z0.KindPerson {
			return z0.Principal{}, z0.ErrInvalidToken
		}
		return p, err
	}
	open := newSite(t) // its session verifier is the bearer verifier of the test: it admits a service and an agent
	closed := newSite(t, ui.WithSession(z0.Session{Cookie: "__Host-z0_session", Verify: browserOnly, Login: "/login"}))
	for _, kind := range []string{"service", "agent"} {
		cookie := "__Host-z0_session=" + kind
		if a := open.do("GET", "/app", cookie, navigation); a.status != 200 {
			t.Errorf("a verifier that admits a %s: GET /app = %d; want 200 (the verifier is the only gate)", kind, a.status)
		}
		if a := closed.do("GET", "/app", cookie, navigation); a.status != 303 {
			t.Errorf("a browser-only verifier: GET /app with a %s cookie = %d; want 303 to the login", kind, a.status)
		}
		if a := closed.do("GET", "/app/api/ui_themes", cookie, fetch); a.status != 401 {
			t.Errorf("a browser-only verifier: the API with a %s cookie = %d; want 401", kind, a.status)
		}
	}
	if a := closed.do("GET", "/app", signedIn, navigation); a.status != 200 {
		t.Errorf("a browser-only verifier: a person's cookie = %d; want 200", a.status)
	}
}

// Only prefix/api and what is under prefix/api/ is the API: a path that starts the same way is a page the bundle's router draws.
//
//testhygiene:serial t.Setenv: the environment is the process's
func TestAPathThatOnlyStartsLikeTheAPIIsAPageNotTheAPI(t *testing.T) {
	s := newSite(t)
	for _, target := range []string{"/app/apix", "/app/api2/ui_themes", "/app/apis"} {
		if a := s.do("GET", target, signedIn, navigation); a.status != 200 || !strings.Contains(a.body, `id="z0-ui"`) {
			t.Errorf("GET %s = %d; want the page\n%s", target, a.status, a.body)
		}
	}
}

//testhygiene:serial t.Setenv: the environment is the process's
func TestAnotherPrefixMovesThePageAndItsAPI(t *testing.T) {
	s := newSite(t, ui.WithPrefix("/console"))
	if a := s.do("GET", "/console/x", signedIn, navigation); a.status != 200 || !strings.Contains(a.body, `"prefix":"/console"`) || !strings.Contains(a.body, `"api":"/console/api"`) {
		t.Errorf("GET /console/x = %d\n%s", a.status, a.body)
	}
	if a := s.do("GET", "/console/api/ui_themes", signedIn, fetch); a.status != 200 {
		t.Errorf("GET /console/api/ui_themes = %d", a.status)
	}
	if a := s.do("GET", "/app", signedIn, navigation); a.status == 200 && strings.Contains(a.body, "z0-ui") {
		t.Error("the page is still served at /app")
	}
}
