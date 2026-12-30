// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"context"
	"encoding/base32"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/identity"
	"github.com/agentum-cloud/z0/contrib/identity/internal/webauthn/webauthntest"
	"github.com/agentum-cloud/z0/pgtest"
)

// The session of the application's pages (Identity.Session) through a real app whose plugin serves pages under /app: the cases of the law PageLogin.

const (
	sessionCookie = "__Host-z0_session"
	csrfCookie    = "__Host-z0_csrf"
	pw            = "correct horse battery"
)

// pageNotes is the table of Note of these tests: a person makes notes and reads their own; one called careful needs a login of the last ten minutes, and
// one called strong a login with a second factor.
var pageNotes = tableOf("note", "",
	`{"key":"careful","when":{"all":[{"field":"$request.action","eq":"create"},{"field":"name","eq":"careful"},{"field":"$request.auth_age","gt":600}]},"then":{"effect":"deny"}}`,
	`{"key":"strong","when":{"all":[{"field":"$request.action","eq":"create"},{"field":"name","eq":"strong"},{"field":"$request.amr","lacks":"mfa"}]},"then":{"effect":"deny"}}`,
	`{"key":"persons","when":{"all":[{"field":"$request.kind","eq":"person"},{"field":"$actor.present","eq":true}]},"then":{"effect":"allow"}}`)

// pagesRig is the rig with the provider on and a plugin whose pages are the module's: /app/api is the API, /app/who the Principal of the page, any other
// path under /app its own path. reached counts the requests a page got.
type pagesRig struct {
	*tokRig
	reached atomic.Int32
	issues  func(func() error) // puts a function before each question to the table of session (HookIssues)
}

func newPagesRig(t *testing.T, sp rigSpec) *pagesRig {
	t.Helper()
	p := &pagesRig{}
	var mod atomic.Pointer[identity.Identity]
	edit := sp.edit
	sp.edit = func(c *identity.Config) {
		c.Issuer = resource
		if edit != nil {
			edit(c)
		}
	}
	sp.module = func(m *identity.Identity) { mod.Store(m); p.issues = m.HookIssues() }
	verify := func(ctx context.Context, tok string) (z0.Principal, error) {
		return mod.Load().Session().Verify(ctx, tok)
	}
	pages := func(api http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			p.reached.Add(1)
			switch {
			case r.URL.Path == "/app/api/_web_key":
				for _, schema := range mod.Load().Resources() {
					if key, ok := schema.(identity.APIKey); ok {
						key.WebKey(w, r, api)
						return
					}
				}
				http.NotFound(w, r)
			case strings.HasPrefix(r.URL.Path, "/app/api/"):
				http.StripPrefix("/app/api", api).ServeHTTP(w, r)
			case r.URL.Path == "/app/who":
				who, _ := z0.PrincipalFrom(r.Context())
				_ = json.NewEncoder(w).Encode(who)
			default:
				_, _ = io.WriteString(w, "page "+r.URL.RequestURI())
			}
		})
	}
	_, plug := z0.WithPlugin(z0.Plugin{Name: "pages", Pages: pages, PagesPrefix: "/app", Session: z0.Session{Cookie: sessionCookie, Login: "/login", Verify: verify}})
	sp.app = append(sp.app, plug)
	p.tokRig = buildRig(t, sp)
	if s := p.m.Session(); s.Cookie != sessionCookie || s.Login != "/login" {
		t.Fatalf("the session of the module: %+v", s)
	}
	narrow(t, p.srv.URL, pageNotes)
	return p
}

// tab is a browser: its cookies, and the headers a browser sends with a page, a form and a script's call.
type tab struct {
	r       *pagesRig
	cookies map[string]string
}

func (r *pagesRig) tab() *tab { return &tab{r: r, cookies: map[string]string{}} }

type answer struct {
	code     int
	body, to string
	h        http.Header
}

func (b *tab) send(t *testing.T, method, target, ctype, body string, hdr ...string) answer {
	t.Helper()
	req, err := http.NewRequest(method, b.r.srv.URL+target, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Host = "localhost"
	req.Header.Set("Content-Type", ctype)
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	for k, v := range b.cookies {
		req.AddCookie(&http.Cookie{Name: k, Value: v})
	}
	res, err := (&http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	out, _ := io.ReadAll(res.Body)
	for _, c := range res.Cookies() {
		if c.MaxAge < 0 {
			delete(b.cookies, c.Name)
		} else {
			b.cookies[c.Name] = c.Value
		}
	}
	return answer{res.StatusCode, string(out), res.Header.Get("Location"), res.Header}
}

// open is a page the person opens.
func (b *tab) open(t *testing.T, target string) answer {
	t.Helper()
	return b.send(t, "GET", target, "", "", "Sec-Fetch-Site", "none", "Sec-Fetch-Mode", "navigate", "Sec-Fetch-Dest", "document")
}

// form posts a form of the module's pages, with the CSRF token the browser holds unless f names one; the throttle is emptied first.
func (b *tab) form(t *testing.T, target string, f url.Values, hdr ...string) answer {
	t.Helper()
	b.r.sql(t, `DELETE FROM attempt`)
	if !f.Has("csrf") {
		f.Set("csrf", b.cookies[csrfCookie])
	}
	return b.send(t, "POST", target, "application/x-www-form-urlencoded", f.Encode(), append([]string{"Sec-Fetch-Site", "same-origin", "Origin", "http://localhost"}, hdr...)...)
}

// call is what a script of a page asks of its API.
func (b *tab) call(t *testing.T, method, path, body string, hdr ...string) answer {
	t.Helper()
	b.r.sql(t, `DELETE FROM attempt`)
	return b.send(t, method, "/app/api"+path, "application/json", body, append([]string{"Sec-Fetch-Site", "same-origin", "Sec-Fetch-Mode", "cors", "Origin", "http://localhost"}, hdr...)...)
}

// login opens the login that returns to the address to and sends the password.
func (b *tab) login(t *testing.T, email, to string) answer {
	t.Helper()
	if a := b.open(t, "/login?return="+url.QueryEscape(to)); a.code != 200 || !strings.Contains(a.body, `id="password"`) {
		t.Fatalf("the login page: %d %s", a.code, a.body)
	}
	return b.form(t, "/login", url.Values{"request": {to}, "username": {email}, "password": {pw}})
}

// signedIn is a tab of a person with a page's session made by the password.
func (r *pagesRig) signedIn(t *testing.T, email string) *tab {
	t.Helper()
	b := r.tab()
	if a := b.login(t, email, "/app"); a.code != 303 || a.to != "/app" {
		t.Fatalf("the login of %s: %d %q %s", email, a.code, a.to, a.body)
	}
	return b
}

// live says how the cookie of the tab is answered: a call of a script, and a page.
func (b *tab) live(t *testing.T) (call, page int) {
	t.Helper()
	return b.call(t, "GET", "/notes", "").code, b.open(t, "/app/x").code
}

// in and out are the two answers of live: the session opens both, or neither.
func (b *tab) in(t *testing.T, what string) {
	t.Helper()
	if c, p := b.live(t); c != 200 || p != 200 {
		t.Errorf("%s: a call %d and a page %d, want both open", what, c, p)
	}
}

func (b *tab) out(t *testing.T, what string) {
	t.Helper()
	before := b.r.reached.Load()
	if c, p := b.live(t); c != 401 || p != 303 {
		t.Errorf("%s: a call %d and a page %d, want 401 and 303", what, c, p)
	}
	if n := b.r.reached.Load(); n != before {
		t.Errorf("%s: %d requests reached a page", what, n-before)
	}
}

var (
	hiddenChallenge = regexp.MustCompile(`name="challenge" value="([^"]+)"`)
	hiddenRequest   = regexp.MustCompile(`name="request" value="([^"]*)"`)
	shownSecret     = regexp.MustCompile(`id="totp_secret"[^>]*>([A-Z2-7]+)<`)
)

func one(t *testing.T, re *regexp.Regexp, body string) string {
	t.Helper()
	m := re.FindStringSubmatch(body)
	if m == nil {
		t.Fatalf("the page has no %s: %s", re, body)
	}
	return m[1]
}

func pageSecret(t *testing.T, body string) []byte {
	t.Helper()
	b, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(one(t, shownSecret, body))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// age makes the login of the tab older by d, and its last use too when use.
func (b *tab) age(t *testing.T, d time.Duration, use bool) {
	t.Helper()
	b.r.sql(t, `UPDATE token SET auth_time = auth_time - $2::float8 * interval '1 second' WHERE digest = $1`, z0.DigestOf(b.cookies[sessionCookie]), d.Seconds())
	if use {
		b.idle(t, d)
	}
}

// idle makes the last use of the tab's session d ago.
func (b *tab) idle(t *testing.T, d time.Duration) {
	t.Helper()
	b.r.sql(t, `UPDATE token SET used_at = now() - $2::float8 * interval '1 second' WHERE digest = $1`, z0.DigestOf(b.cookies[sessionCookie]), d.Seconds())
}

// Tests 1 and 2: a login begun by a page comes back to the address asked, whatever its last form: the password, a code, a passkey as the first and as the
// second factor, and the page of the recovery codes after an enrolment the rows ask for. A posted return that is not right lands on the first page of
// the app at each of them, and the header Location is the address as it is.
// Law: PageLogin.used_return_judged
func TestALoginBegunByAPageComesBackToItAtEveryForm(t *testing.T) {
	t.Parallel()
	r := newPagesRig(t, rigSpec{})
	r.user(t, "ann@example.com")
	bobID, bob := r.user(t, "bob@example.com")
	secret, _ := r.confirmed(t, s(bob, "access_token"))
	_, _, key, _ := passkeyUser(t, r.tokRig, "cat@example.com")
	returns := map[string]string{"/app/x?y=1": "/app/x?y=1", "/app#/..": "/app#/..", "/app/t%C3%BAi/7": "/app/t%C3%BAi/7",
		"//evil.example/app": "/app", "//@/app": "/app", `/\evil.example`: "/app", "/orders": "/app", "/app/%2e%2e/orders": "/app", "/": "/app"}
	credential := func(pending string) string { return jsonAny(r.assertion(t, key, pending)) }

	// signed out, a page sends its own address to the login, which gives it back
	b := r.tab()
	a := b.open(t, "/app/x?y=1")
	if a.code != 303 || a.to != "/login?return=%2Fapp%2Fx%3Fy%3D1" {
		t.Fatalf("a page with no session: %d %q", a.code, a.to)
	}
	if a = b.open(t, a.to); one(t, hiddenRequest, a.body) != "/app/x?y=1" || !strings.Contains(a.h.Get("Content-Security-Policy"), "frame-ancestors 'none'") {
		t.Fatalf("the login page: %d %s", a.code, a.body)
	}
	if a = b.form(t, "/login", url.Values{"request": {"/app/x?y=1"}, "username": {"ann@example.com"}, "password": {pw}}); a.code != 303 || a.to != "/app/x?y=1" {
		t.Fatalf("the password: %d %q %s", a.code, a.to, a.body)
	}
	if a = b.open(t, a.to); a.code != 200 || a.body != "page /app/x?y=1" {
		t.Fatalf("the page asked: %d %s", a.code, a.body)
	}
	// a wrong password shows the form again with the address typed, and the return
	if a = b.form(t, "/login", url.Values{"request": {"/app/x?y=1"}, "username": {"ann@example.com"}, "password": {"wrong password"}}); a.code != 401 ||
		one(t, hiddenRequest, a.body) != "/app/x?y=1" || !strings.Contains(a.body, `value="ann@example.com"`) || !strings.Contains(a.body, `aria-describedby="error"`) {
		t.Errorf("a wrong password: %d %s", a.code, a.body)
	}

	for posted, want := range returns {
		lands := func(form string, a answer) {
			t.Helper()
			if a.code != 303 || a.to != want {
				t.Errorf("%s with the return %q: %d %q, want 303 %q", form, posted, a.code, a.to, want)
			}
		}
		b := r.tab()
		b.open(t, "/login?return=")
		lands("the password", b.form(t, "/login", url.Values{"request": {posted}, "username": {"ann@example.com"}, "password": {pw}}))
		lands("a passkey", b.form(t, "/login/passkey", url.Values{"request": {posted}, "credential": {credential("")}}))
		step := b.form(t, "/login", url.Values{"request": {posted}, "username": {"bob@example.com"}, "password": {pw}})
		if got := one(t, hiddenRequest, step.body); got != want {
			t.Errorf("the second step carries %q, want %q", got, want)
		}
		r.sql(t, `UPDATE mfa SET last_step = 0 WHERE user_id = $1`, bobID) // the code of one step serves each round
		lands("a code", b.form(t, "/mfa", url.Values{"request": {posted}, "challenge": {one(t, hiddenChallenge, step.body)}, "code": {r.code(t, secret, 0)}}))
		step = b.form(t, "/login", url.Values{"request": {posted}, "username": {"cat@example.com"}, "password": {pw}})
		pending := one(t, hiddenChallenge, step.body)
		lands("a passkey as the second step", b.form(t, "/mfa/passkey", url.Values{"request": {posted}, "challenge": {pending}, "credential": {credential(pending)}}))
		lands("the way on from the recovery codes", b.open(t, "/consent?request="+url.QueryEscape(posted)))
	}

	// the rows ask a second factor of who has none: the enrolment, the codes, and the page
	r.setSession(t, needsMFARow, issueRow)
	b = r.tab()
	a = b.login(t, "ann@example.com", "/app/deep?a=b")
	if b.cookies[sessionCookie] != "" {
		t.Fatal("a login that must enrol made a session")
	}
	a = b.form(t, "/mfa/enrol", url.Values{"request": {"/app/deep?a=b"}, "challenge": {one(t, hiddenChallenge, a.body)}, "code": {r.code(t, pageSecret(t, a.body), 0)}})
	if a.code != 200 || !strings.Contains(a.body, `id="recovery_codes"`) || one(t, hiddenRequest, a.body) != "/app/deep?a=b" {
		t.Fatalf("the first code of the enrolment: %d %s", a.code, a.body)
	}
	if a = b.open(t, "/consent?request="+url.QueryEscape("/app/deep?a=b")); a.to != "/app/deep?a=b" || b.open(t, a.to).code != 200 {
		t.Errorf("after the recovery codes: %d %q", a.code, a.to)
	}
}

// An app that never asked for the session of its pages has a login for authorization requests only: a return opens no form, in the query or posted.
func TestTheLoginTakesAReturnOnlyWithPages(t *testing.T) {
	t.Parallel()
	r := &pagesRig{tokRig: buildRig(t, rigSpec{edit: func(c *identity.Config) { c.Issuer = resource }})}
	r.user(t, "ann@example.com")
	b := r.tab()
	if a := b.open(t, "/login?return=%2Fapp"); a.code != 400 {
		t.Errorf("GET /login?return=: %d", a.code)
	}
	csrf := strings.Repeat("a", 43)
	b.cookies[csrfCookie] = csrf
	if a := b.form(t, "/login", url.Values{"request": {"/app"}, "username": {"ann@example.com"}, "password": {pw}}); a.code != 400 || b.cookies[sessionCookie] != "" {
		t.Errorf("POST /login with a return: %d %v", a.code, b.cookies)
	}
}

// Test 3: a login form with no token of the browser's, with a wrong one, or from another origin makes no session.
func TestAForgedLoginMakesNoPageSession(t *testing.T) {
	t.Parallel()
	r := newPagesRig(t, rigSpec{})
	r.user(t, "ann@example.com")
	b := r.tab()
	b.open(t, "/login?return=%2Fapp")
	good := func() url.Values {
		return url.Values{"request": {"/app"}, "username": {"ann@example.com"}, "password": {pw}}
	}
	for name, try := range map[string]func() answer{
		"no token":      func() answer { f := good(); f.Set("csrf", ""); return b.form(t, "/login", f) },
		"a wrong token": func() answer { f := good(); f.Set("csrf", strings.Repeat("b", 43)); return b.form(t, "/login", f) },
		"no cookie": func() answer {
			c := r.tab()
			f := good()
			f.Set("csrf", b.cookies[csrfCookie])
			return c.form(t, "/login", f)
		},
		"another origin": func() answer {
			return b.form(t, "/login", good(), "Origin", "https://evil.example", "Sec-Fetch-Site", "cross-site")
		},
	} {
		if a := try(); a.code != 400 && a.code != 403 || a.h.Get("Set-Cookie") != "" && strings.Contains(a.h.Get("Set-Cookie"), sessionCookie) {
			t.Errorf("%s: %d %v", name, a.code, a.h)
		}
	}
	if n := r.count(t, `SELECT count(*) FROM token WHERE kind = 'browser'`); n != 0 {
		t.Errorf("%d sessions made", n)
	}
	if a := b.form(t, "/login", good()); a.code != 303 { // the control
		t.Errorf("the honest form: %d", a.code)
	}
}

// Test 4: a login over a live session replaces it, for the same person and for another: the old cookie opens nothing from then on. A login the rows refuse
// leaves the old session as it was. Two forms posted with one old cookie leave two sessions, and no more.
// Law: PageLogin.page_login_replaces
func TestALoginReplacesTheSessionItCameWith(t *testing.T) {
	t.Parallel()
	r := newPagesRig(t, rigSpec{})
	r.user(t, "ann@example.com")
	bob, _ := r.user(t, "bob@example.com")
	b := r.signedIn(t, "ann@example.com")
	for _, email := range []string{"ann@example.com", "bob@example.com"} {
		old := &tab{r: r, cookies: map[string]string{sessionCookie: b.cookies[sessionCookie]}}
		old.in(t, "before the login of "+email)
		if a := b.login(t, email, "/app"); a.code != 303 || b.cookies[sessionCookie] == old.cookies[sessionCookie] {
			t.Fatalf("the login of %s over a session: %d", email, a.code)
		}
		old.out(t, "the old cookie after the login of "+email)
		b.in(t, "the new cookie of "+email)
	}
	if who := b.open(t, "/app/who").body; !strings.Contains(who, bob) {
		t.Errorf("the page is not bob's: %s", who)
	}
	r.setSession(t, needsMFARow, issueRow)
	kept := b.cookies[sessionCookie]
	if a := b.login(t, "ann@example.com", "/app"); a.code != 200 || b.cookies[sessionCookie] != kept {
		t.Fatalf("a login the rows refuse: %d", a.code)
	}
	r.setSession(t, issueRow)
	b.in(t, "the session of before a refused login")
}

// Test 5: the pages take the cookie of a browser session and no other token of the module, in the cookie or beside it, and the bearer verifier takes no
// browser session. The Principal is the person, with no scope and none checked, for this API, with the claims of the login.
// Law: Pages.cookie_takes_only_sessions
// Law: PageLogin.page_call_needs_live
func TestThePagesTakeOnlyABrowserSession(t *testing.T) {
	t.Parallel()
	r := newPagesRig(t, rigSpec{})
	ann, tk := r.user(t, "ann@example.com")
	key := r.mint(t, s(tk, "access_token"), `{"name":"k","kind":"agent","scopes":["notes:read"],"audience":["`+resource+`"]}`, 201)
	good := r.signedIn(t, "ann@example.com")
	session := good.cookies[sessionCookie]
	for name, tok := range map[string]string{"an access token": s(tk, "access_token"), "a refresh token": s(tk, "refresh_token"), "a key": s(key, "key"),
		"an unknown session": "z0bs_" + strings.Repeat("A", 43), "the digest of the session": z0.DigestOf(session), "a session under another prefix": "z0at_" + strings.TrimPrefix(session, "z0bs_")} {
		(&tab{r: r, cookies: map[string]string{sessionCookie: tok}}).out(t, name+" in the cookie")
	}
	if c, _, _ := r.do(t, "GET", "/users/"+ann, session, ""); c != 401 {
		t.Errorf("a browser session as a bearer: %d, want 401", c)
	}
	if a := good.send(t, "GET", "/users/"+ann, "", "", "Sec-Fetch-Site", "same-origin"); a.code != 401 {
		t.Errorf("the cookie outside the prefix of the pages: %d, want 401", a.code)
	}

	var p z0.Principal
	if a := good.open(t, "/app/who"); json.Unmarshal([]byte(a.body), &p) != nil || a.code != 200 {
		t.Fatalf("who: %d %s", a.code, a.body)
	}
	var id, family string
	var auth int64
	if err := r.pool.QueryRow(t.Context(), `SELECT id::text, family, floor(extract(epoch FROM auth_time))::bigint FROM token WHERE digest = $1`, z0.DigestOf(session)).Scan(&id, &family, &auth); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"token_kind": "session", "token_id": id, "sid": family, "auth_time": float64(auth), "amr": []any{"pwd"}, "email": "ann@example.com"}
	if fmt.Sprint(p.Claims) != fmt.Sprint(want) || p.Actor != ann || p.Kind != z0.KindPerson || p.Via != "" || len(p.Scopes) != 0 || p.CheckScopes || !slices.Equal(p.Audience, []string{resource}) {
		t.Errorf("the Principal of a page: %+v, want the claims %v", p, want)
	}
	r.sql(t, `UPDATE token SET principal_kind = 'agent' WHERE digest = $1`, z0.DigestOf(session))
	good.out(t, "a row that says another kind than a person's")
}

// Test 6: a table of session that begins to ask a second factor cuts a session made before it at the next question, within a minute of the last use, and
// so does one that decides nothing. A visit of the module's own pages, which goes on, keeps no such session alive; the person's row is ended by neither.
// The login offers the second factor.
// Law: PageLogin.table_cuts_page_session
func TestTheTableOfSessionCutsAPageSession(t *testing.T) {
	t.Parallel()
	r := newPagesRig(t, rigSpec{})
	r.user(t, "ann@example.com")
	b := r.signedIn(t, "ann@example.com")
	b.idle(t, 2*time.Minute)
	b.in(t, "a use the rows allow, asked again after a minute")
	if n := r.count(t, `SELECT count(*) FROM token WHERE kind = 'browser' AND used_at > now() - interval '30 seconds'`); n != 1 {
		t.Error("an allowed use was not written")
	}
	for name, rows := range map[string][]string{"a table that asks a second factor": {needsMFARow, issueRow}, "a table that decides nothing": nil} {
		r.setSession(t, rows...)
		b.idle(t, 30*time.Second)
		b.in(t, name+": a session used less than a minute ago")
		b.idle(t, 61*time.Second)
		if a := b.open(t, "/account"); a.code != 200 {
			t.Errorf("%s: the module's own page: %d %s", name, a.code, a.body)
		}
		b.out(t, name)
		if n := r.count(t, `SELECT count(*) FROM token WHERE kind = 'browser' AND deleted_at IS NULL AND used_at < now() - interval '1 minute'`); n != 1 {
			t.Errorf("%s: the session was ended or its use was written", name)
		}
	}
	r.setSession(t, issueRow)
	b.in(t, "the rows allow it again")
	r.setSession(t, needsMFARow, issueRow)
	if a := b.login(t, "ann@example.com", "/app"); a.code != 200 || !strings.Contains(a.body, `id="totp_secret"`) {
		t.Errorf("the login under the rows that ask a second factor: %d %s", a.code, a.body)
	}
}

// Test 7: each end of a session ends its pages at the next call and the next page: the idle limit, a limit lowered below the idle time, the absolute one,
// the sign-out, the delete of its record, an end of the other sessions, the end of every session, a disable, a factor reset and the delete of the user.
// Law: PageLogin.ended_session_next_call
func TestEachEndOfASessionEndsItsPages(t *testing.T) {
	t.Parallel()
	r := &storedRig{}
	p := newPagesRig(t, rigSpec{stored: map[string]string{}})
	r.tokRig = p.tokRig
	mark := func(column string) func(*testing.T, *tab, string) {
		return func(t *testing.T, _ *tab, id string) {
			p.sql(t, `UPDATE users SET `+column+` = now() WHERE id = $1`, id)
		}
	}
	ends := []struct {
		name string
		end  func(t *testing.T, b *tab, id string)
	}{
		{"unused past the limit", func(t *testing.T, b *tab, _ string) { b.idle(t, 121*time.Minute) }},
		{"past its absolute end", func(t *testing.T, b *tab, _ string) {
			p.sql(t, `UPDATE token SET expires_at = now() WHERE digest = $1`, z0.DigestOf(b.cookies[sessionCookie]))
		}},
		{"signed out", func(t *testing.T, b *tab, _ string) {
			c := &tab{r: p, cookies: map[string]string{sessionCookie: b.cookies[sessionCookie]}}
			if a := c.open(t, "/end_session"); a.code != 200 || !strings.Contains(a.body, "Sign out?") {
				t.Fatalf("the question: %d %s", a.code, a.body)
			}
			if a := c.form(t, "/logout", url.Values{"decision": {"yes"}}); a.code != 200 || c.cookies[sessionCookie] != "" || !strings.Contains(a.body, `href="/login?return=%2Fapp"`) {
				t.Fatalf("the sign-out: %d %s", a.code, a.body)
			}
		}},
		{"its record deleted from a page of another browser", func(t *testing.T, b *tab, id string) {
			other := p.signedIn(t, "u"+id[:8]+"@example.com")
			sid := p.family(t, b.cookies[sessionCookie])
			etag := other.call(t, "GET", "/sessions/"+sid, "").h.Get("ETag")
			if a := other.call(t, "DELETE", "/sessions/"+sid, "", "If-Match", etag); a.code != 204 {
				t.Fatalf("DELETE /sessions: %d %s", a.code, a.body)
			}
		}},
		{"ended with the other sessions", func(t *testing.T, b *tab, id string) {
			other := p.signedIn(t, "u"+id[:8]+"@example.com")
			if a := other.call(t, "POST", "/users/"+id+"/end_other_sessions", "{}"); a.code != 200 || !strings.Contains(a.body, `"ended":`) {
				t.Fatalf("end_other_sessions: %d %s", a.code, a.body)
			}
			other.in(t, "the browser that ended the others")
		}},
		{"every session of the user ended", mark("sessions_valid_after")},
		{"the user disabled", mark("disabled_at")},
		{"the factors reset", mark("factors_reset_at")},
		{"the user deleted", mark("deleted_at")},
	}
	for i, e := range ends {
		p.sql(t, `DELETE FROM attempt`)
		id, _ := p.user(t, fmt.Sprintf("m%d@example.com", i))
		email := "u" + id[:8] + "@example.com"
		p.sql(t, `UPDATE users SET email = $2 WHERE id = $1`, id, email)
		b := p.signedIn(t, email)
		b.in(t, "before: "+e.name)
		e.end(t, b, id)
		b.out(t, e.name)
	}
	p.user(t, "last@example.com")
	b := p.signedIn(t, "last@example.com")
	b.idle(t, 10*time.Minute)
	b.in(t, "used ten minutes ago")
	r.set(t, "identity.browser.idle_ttl", "300000") // 5 minutes
	until(t, "the limit is lowered for the pages", func() bool { b.idle(t, 10*time.Minute); return b.call(t, "GET", "/notes", "").code == 401 })
	b.out(t, "a limit lowered below the idle time")
}

// Tests 8 and 10: the age of the login grows under use and is near 0 after a new login; an operation that asks a newer login, or one with a second factor,
// says so with the challenge, runs nothing, and runs when it is asked again after the login.
// Law: PageLogin.login_time_never_moves
func TestAnOldLoginIsChallengedAndTheOperationRunsWhenPressedAgain(t *testing.T) {
	t.Parallel()
	r := newPagesRig(t, rigSpec{})
	r.user(t, "ann@example.com")
	b := r.signedIn(t, "ann@example.com")
	press := func(name string) answer { return b.call(t, "POST", "/notes", `{"name":"`+name+`"}`) }
	b.age(t, 11*time.Minute, true) // the login and the last use; the next use is written and the login's time is not
	b.in(t, "an old login that is used")
	if n := r.count(t, `SELECT count(*) FROM token WHERE kind = 'browser' AND used_at > now() - interval '1 minute' AND auth_time < now() - interval '10 minutes'`); n != 1 {
		t.Fatal("the use moved the time of the login, or was not written")
	}
	a := press("careful")
	if a.code != 401 || !strings.Contains(a.body, "insufficient_user_authentication") || !strings.Contains(a.body, `"max_age"`) || !strings.Contains(a.h.Get("WWW-Authenticate"), "max_age") {
		t.Fatalf("an operation that asks a newer login: %d %s %v", a.code, a.body, a.h)
	}
	if a = b.login(t, "ann@example.com", "/app/notes?new"); a.code != 303 || a.to != "/app/notes?new" {
		t.Fatalf("the login again: %d %q", a.code, a.to)
	}
	b.open(t, a.to)
	if n := r.count(t, `SELECT count(*) FROM notes`); n != 0 {
		t.Fatalf("%d notes after the login: the operation ran by itself", n)
	}
	if a = press("careful"); a.code != 201 {
		t.Errorf("pressed again: %d %s", a.code, a.body)
	}
	if a = press("strong"); a.code != 401 || !strings.Contains(a.body, "multi-factor") {
		t.Fatalf("an operation that asks a second factor: %d %s", a.code, a.body)
	}
}

// The owner's choice: a person an operation asks a second factor of, and who has none, is told so at the login and may set one up there; nothing forces it.
// The enrolment is a credential change: it needs the browser's token, a session, a login of the last ten minutes and the rows' leave, and a person who has
// a factor sets up none. The first code replaces the session by one of two factors, and the operation runs when it is pressed again.
func TestAPersonWithNoSecondFactorIsToldAndMaySetOneUp(t *testing.T) {
	t.Parallel()
	const acr = "&acr_values=http%3A%2F%2Fschemas.openid.net%2Fpape%2Fpolicies%2F2007%2F06%2Fmulti-factor"
	r := newPagesRig(t, rigSpec{})
	ann, _ := r.user(t, "ann@example.com")
	b := r.signedIn(t, "ann@example.com")
	begin := func(b *tab, f url.Values) answer {
		t.Helper()
		f.Set("request", "/app/x")
		return b.form(t, "/mfa/enrol", f)
	}
	enrols := func() int { return r.count(t, `SELECT count(*) FROM token WHERE kind = 'enrol'`) }

	if a := b.open(t, "/login?return=%2Fapp%2Fx"+acr); a.code != 200 || !strings.Contains(a.body, `id="no_factor"`) || !strings.Contains(a.body, `id="setup_button"`) || !strings.Contains(a.body, `id="password"`) {
		t.Fatalf("the login of a person with no factor: %d %s", a.code, a.body)
	}
	for name, target := range map[string]string{"a login that asks nothing": "/login?return=%2Fapp", "a login that asks another level": "/login?return=%2Fapp&acr_values=x"} {
		if a := b.open(t, target); a.code != 200 || strings.Contains(a.body, `id="no_factor"`) {
			t.Errorf("%s: %d %s", name, a.code, a.body)
		}
	}
	if a := r.tab().open(t, "/login?return=%2Fapp"+acr); a.code != 200 || strings.Contains(a.body, `id="no_factor"`) {
		t.Errorf("nobody signed in is told of a factor: %d %s", a.code, a.body)
	}
	b.in(t, "nothing is forced")

	// refused: no CSRF token, no session, an old login, an unverified address, the rows
	if a := begin(b, url.Values{"csrf": {"x"}}); a.code != 400 {
		t.Errorf("with a wrong CSRF token: %d", a.code)
	}
	visitor := r.tab()
	visitor.open(t, "/login?return=%2Fapp")
	if a := begin(visitor, url.Values{}); a.code != 303 || a.to != "/login?return=%2Fapp%2Fx"+acr {
		t.Errorf("with no session: %d %q", a.code, a.to)
	}
	r.sql(t, `UPDATE token SET auth_time = now() - interval '11 minutes' WHERE kind = 'browser'`)
	if a := begin(b, url.Values{}); a.code != 303 || a.to != "/login?return=%2Fapp%2Fx"+acr {
		t.Errorf("with an old login: %d %q", a.code, a.to)
	} else if a = b.open(t, a.to); !strings.Contains(a.body, `id="old_login"`) || strings.Contains(a.body, `id="setup_button"`) || !strings.Contains(a.body, `id="password"`) {
		t.Errorf("the login does not say it is too old: %d %s", a.code, a.body)
	}
	r.sql(t, `UPDATE token SET auth_time = now() WHERE kind = 'browser'`)
	r.sql(t, `UPDATE users SET email_verified_at = NULL WHERE id = $1`, ann)
	if a := begin(b, url.Values{}); a.code != 403 || !strings.Contains(a.body, "verified address") {
		t.Errorf("with an address not verified: %d %s", a.code, a.body)
	}
	r.sql(t, `UPDATE users SET email_verified_at = now() WHERE id = $1`, ann)
	narrow(t, r.srv.URL, identity.RigEntry("user", identity.Drop("identity-own-user")))
	if a := begin(b, url.Values{}); a.code != 403 || !strings.Contains(a.body, "rules of this application") {
		t.Errorf("under rows that refuse the enrolment: %d %s", a.code, a.body)
	}
	narrow(t, r.srv.URL, identity.RigEntry("user"))
	if n := enrols(); n != 0 {
		t.Fatalf("%d challenges of refused enrolments", n)
	}

	old := &tab{r: r, cookies: map[string]string{sessionCookie: b.cookies[sessionCookie]}}
	a := begin(b, url.Values{})
	if a.code != 200 || !strings.Contains(a.body, `id="totp_secret"`) {
		t.Fatalf("the enrolment: %d %s", a.code, a.body)
	}
	secret, challenge := pageSecret(t, a.body), one(t, hiddenChallenge, a.body)
	if a = b.form(t, "/mfa/enrol", url.Values{"request": {"/app/x"}, "challenge": {challenge}, "code": {"000000"}}); a.code != 401 || !strings.Contains(a.body, `id="error"`) {
		t.Errorf("a wrong code: %d %s", a.code, a.body)
	}
	if a = b.form(t, "/mfa/enrol", url.Values{"request": {"/app/x"}, "challenge": {challenge}, "code": {r.code(t, secret, 0)}}); a.code != 200 || !strings.Contains(a.body, `id="recovery_codes"`) {
		t.Fatalf("the first code: %d %s", a.code, a.body)
	}
	old.out(t, "the session of before the factor")
	if a = b.call(t, "POST", "/notes", `{"name":"strong"}`); a.code != 201 {
		t.Errorf("the operation, with the factor: %d %s", a.code, a.body)
	}
	if a = b.open(t, "/login?return=%2Fapp"+acr); strings.Contains(a.body, `id="no_factor"`) || strings.Contains(a.body, `id="old_login"`) {
		t.Error("a person with a factor is told they have none")
	}
	made := enrols()
	if a = begin(b, url.Values{}); a.code != 303 || enrols() != made {
		t.Errorf("a second enrolment with a factor on: %d", a.code)
	}
}

// An enrolment begun from a page ends with the session it was begun from: whoever holds the challenge after a sign-out, the end of the session from
// another browser, a login that replaced it, the idle limit, or ten minutes after its login, is shown no secret again and turns nothing on. While the
// session lives, the challenge is good from any browser (the control).
func TestAnEnrolmentOfAPageEndsWithItsSession(t *testing.T) {
	t.Parallel()
	for name, end := range map[string]func(t *testing.T, r *pagesRig, b *tab){
		"nothing": func(*testing.T, *pagesRig, *tab) {},
		"a sign-out": func(t *testing.T, _ *pagesRig, b *tab) {
			if a := b.form(t, "/logout", url.Values{"decision": {"yes"}}); a.code != 200 {
				t.Fatalf("the sign-out: %d", a.code)
			}
		},
		"its record deleted from another browser": func(t *testing.T, r *pagesRig, b *tab) {
			var id string
			if err := r.pool.QueryRow(t.Context(), `SELECT session_id::text FROM token WHERE digest = $1`, z0.DigestOf(b.cookies[sessionCookie])).Scan(&id); err != nil {
				t.Fatal(err)
			}
			other := r.signedIn(t, "ann@example.com")
			if a := other.form(t, "/account/end", url.Values{"id": {id}}); a.code >= 400 {
				t.Fatalf("the end of the session: %d %s", a.code, a.body)
			}
		},
		"a login that replaced it": func(t *testing.T, _ *pagesRig, b *tab) { b.login(t, "ann@example.com", "/app") },
		"the idle limit":           func(t *testing.T, _ *pagesRig, b *tab) { b.idle(t, 3*time.Hour) },
		"an old login":             func(t *testing.T, _ *pagesRig, b *tab) { b.age(t, 11*time.Minute, false) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newPagesRig(t, rigSpec{})
			r.user(t, "ann@example.com")
			b := r.signedIn(t, "ann@example.com")
			a := b.form(t, "/mfa/enrol", url.Values{"request": {"/app/x"}})
			if a.code != 200 {
				t.Fatalf("the enrolment: %d %s", a.code, a.body)
			}
			secret, challenge := pageSecret(t, a.body), one(t, hiddenChallenge, a.body)
			end(t, r, b)
			live := name == "nothing"
			thief := r.tab()
			thief.open(t, "/login?return=%2Fapp")
			send := func(code string) answer {
				return thief.form(t, "/mfa/enrol", url.Values{"request": {"/app/x"}, "challenge": {challenge}, "code": {code}})
			}
			if a = send("000000"); strings.Contains(a.body, `id="totp_secret"`) != live {
				t.Errorf("the secret is shown again: %d, want %v", a.code, live)
			}
			if a = send(r.code(t, secret, 0)); (a.code == 200) != live || (thief.cookies[sessionCookie] != "") != live {
				t.Errorf("the code: %d, a session %v, want one %v", a.code, thief.cookies[sessionCookie] != "", live)
			}
			if n := r.count(t, `SELECT count(*) FROM mfa WHERE confirmed_at IS NOT NULL`); (n == 1) != live {
				t.Errorf("%d factors on", n)
			}
		})
	}
}

// Test 9: from a page, end_other_sessions and change_password keep the session of that page and end the others; a person's own routes take the page's
// session as a login (a passkey's registration, the enrolment of an authenticator), and a key is still made with an access token only.
// Law: PageLogin.end_others_keeps_caller
// Law: Pages.account_takes_browser_session
func TestAPersonsOwnRoutesTakeThePagesSession(t *testing.T) {
	t.Parallel()
	r := newPagesRig(t, rigSpec{})
	ann, tk := r.user(t, "ann@example.com")
	b := r.signedIn(t, "ann@example.com")
	own := func(b *tab, action, body string) answer { return b.call(t, "POST", "/users/"+ann+"/"+action, body) }
	for _, c := range []struct {
		action, body string
		want         int
	}{{"end_other_sessions", `{}`, 200}, {"change_password", `{"new":"another good password"}`, 204}} {
		cookie, _, err := r.m.BrowserFor(r.app.Context(t.Context()), ann)
		if err != nil {
			t.Fatal(err)
		}
		other := &tab{r: r, cookies: map[string]string{sessionCookie: cookie}}
		other.in(t, "another browser before "+c.action)
		if a := own(b, c.action, c.body); a.code != c.want {
			t.Fatalf("%s: %d %s", c.action, a.code, a.body)
		}
		other.out(t, "another browser after "+c.action)
		b.in(t, "the page after "+c.action)
	}
	if r.alive(t, ann, s(tk, "access_token")) {
		t.Error("the API's login outlived both")
	}
	if a := own(b, "begin_passkey", `{}`); a.code != 200 {
		t.Errorf("begin_passkey: %d %s", a.code, a.body)
	} else {
		var o struct{ Challenge string }
		_ = json.Unmarshal([]byte(a.body), &o)
		key := webauthntest.New(webauthntest.ES256, handleOf(t, ann))
		if a = own(b, "add_passkey", jsonAny(key.RegistrationJSON(o.Challenge, pkOrigin, pkRP))); a.code != 201 {
			t.Errorf("add_passkey: %d %s", a.code, a.body)
		}
		var made struct {
			PasskeyID string `json:"passkey_id"`
		}
		_ = json.Unmarshal([]byte(a.body), &made)
		// a factor is on now: this login did not use one, so it removes none
		etag := b.call(t, "GET", "/passkeys/"+made.PasskeyID, "").h.Get("ETag")
		if a = b.call(t, "DELETE", "/passkeys/"+made.PasskeyID, "", "If-Match", etag); a.code == 204 {
			t.Error("a login of one factor removed a passkey")
		}
	}
	bob, _ := r.user(t, "bob@example.com")
	if a := own(b, "end_other_sessions", `{}`); a.code != 200 {
		t.Errorf("end_other_sessions of one's own: %d", a.code)
	}
	if a := b.call(t, "POST", "/users/"+bob+"/end_other_sessions", `{}`); a.code != 404 {
		t.Errorf("end_other_sessions of another person: %d", a.code)
	}
	c := r.signedIn(t, "bob@example.com")
	if a := c.call(t, "POST", "/users/"+bob+"/enrol_authenticator", `{}`); a.code != 201 {
		t.Errorf("enrol_authenticator: %d %s", a.code, a.body)
	}
	if a := c.call(t, "POST", "/api_keys", `{"name":"k","kind":"agent","scopes":"notes:read","audience":"`+resource+`"}`); a.code != 403 {
		t.Errorf("a key made from a page: %d %s, want 403", a.code, a.body)
	}
	c.age(t, 11*time.Minute, false)
	for _, action := range []string{"end_other_sessions", "enrol_authenticator", "begin_passkey"} {
		if a := c.call(t, "POST", "/users/"+bob+"/"+action, `{}`); a.code != 401 || !strings.Contains(a.body, "insufficient_user_authentication") {
			t.Errorf("%s with an old login: %d %s", action, a.code, a.body)
		}
	}
}

// A person at a page is a direct login: a row that asks for one, by the empty chain of agents and the kind of the token, lets them act as it lets the API's
// login. It opens no key to a page: the module refuses that whatever the row of the keys says.
func TestTheDirectRowMatchesAPersonAtAPage(t *testing.T) {
	t.Parallel()
	r := newPagesRig(t, rigSpec{})
	r.user(t, "ann@example.com")
	b := r.signedIn(t, "ann@example.com")
	const direct = `{"key":"direct","when":{"all":[{"not":{"field":"$actor.via","intersects":{"ref":"$actor.via"}}},{"field":"$request.kind","eq":"person"}%s]},"then":{"effect":"allow"}}`
	narrow(t, r.srv.URL, tableOf("note", "", fmt.Sprintf(direct, `,{"field":"$request.token","in":["session","access","key","oauth"]}`)))
	if a := b.call(t, "POST", "/notes", `{"name":"n"}`); a.code != 201 {
		t.Errorf("the direct row: %d %s, want 201", a.code, a.body)
	}
	narrow(t, r.srv.URL, tableOf("note", "", fmt.Sprintf(direct, `,{"field":"$request.token","in":["access","key","oauth"]}`)))
	if a := b.call(t, "POST", "/notes", `{"name":"n"}`); a.code != 403 {
		t.Errorf("a row that names every other kind: %d %s, want 403", a.code, a.body)
	}
	narrow(t, r.srv.URL, tableOf("api_key", "", fmt.Sprintf(direct, `,{"field":"$request.token","in":["session","access","key","oauth"]}`), moduleEndsKeys))
	if a := b.call(t, "POST", "/api_keys", `{"name":"k","kind":"agent","scopes":"notes:read","audience":"`+resource+`"}`); a.code != 403 || r.count(t, `SELECT count(*) FROM api_keys`) != 0 {
		t.Errorf("a key made from a page under the direct row: %d %s, want 403 and no key", a.code, a.body)
	}
}

// Test 11: a question that cannot be asked and a use that cannot be written are a 503 and reach no page, never an admission and never "not signed in"; the
// session is as it was. A session that ends between the read and the write is not signed in.
// Law: PageLogin.ask_told_apart
// The control, a failure taken for a yes: PageLogin.failed_ask_let_through_opens.
func TestAFailedQuestionIsNoAdmissionAndNoSignOut(t *testing.T) {
	t.Parallel()
	pgtest.Own(t) // it adds a trigger
	r := newPagesRig(t, rigSpec{})
	r.user(t, "ann@example.com")
	b := r.signedIn(t, "ann@example.com")
	fails := func(what string) {
		t.Helper()
		b.idle(t, 2*time.Minute)
		before := r.reached.Load()
		if c, p := b.live(t); c != 503 || p != 503 {
			t.Errorf("%s: a call %d and a page %d, want 503", what, c, p)
		}
		if n := r.reached.Load(); n != before {
			t.Errorf("%s: %d requests reached a page", what, n-before)
		}
		b.idle(t, 30*time.Second)
		b.in(t, what+": a session asked about less than a minute ago")
	}
	r.issues(func() error { return errors.New("the rows cannot be read") })
	fails("the question fails")
	r.issues(nil)
	r.sql(t, `CREATE FUNCTION no_touch() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'no write'; END $$`)
	r.sql(t, `CREATE TRIGGER no_touch BEFORE UPDATE OF used_at ON token FOR EACH ROW WHEN (NEW.used_at > now() - interval '1 second') EXECUTE FUNCTION no_touch()`)
	fails("the write fails")
	r.sql(t, `DROP TRIGGER no_touch ON token`)
	b.idle(t, 2*time.Minute)
	b.in(t, "after both")

	// the end between the read and the write: made in the question, which runs between them
	b.idle(t, 2*time.Minute)
	r.issues(func() error {
		_, err := r.pool.Exec(context.Background(), `UPDATE token SET deleted_at = now() WHERE digest = $1`, z0.DigestOf(b.cookies[sessionCookie]))
		return err
	})
	b.out(t, "a session that ended between the read and the write")
}

// Test 12: a change of address begun from a page is proved by its code while that page's session lives, and not after a sign-out.
func TestAChangeOfAddressFromAPageIsProvedWhileItsSessionLives(t *testing.T) {
	t.Parallel()
	mails := make(inbox, 20)
	r := newPagesRig(t, rigSpec{send: mails.send})
	ann, _ := r.user(t, "ann@example.com")
	mails.next(t) // the code of the sign-up
	b := r.signedIn(t, "ann@example.com")
	change := func(to string) (challenge, code string) {
		t.Helper()
		a := b.call(t, "POST", "/users/"+ann+"/request_email_change", `{"email":"`+to+`"}`)
		var out struct{ Challenge string }
		if a.code != 202 || json.Unmarshal([]byte(a.body), &out) != nil {
			t.Fatalf("request_email_change: %d %s", a.code, a.body)
		}
		return out.Challenge, mails.next(t).Code
	}
	ch, code := change("new@example.com")
	b.idle(t, time.Hour) // within the limit
	if c, out := r.prove(t, ch, "new@example.com", "change", code, ""); c != 204 {
		t.Fatalf("the code, the session live: %d %v", c, out)
	}
	if n := r.count(t, `SELECT count(*) FROM users WHERE email = 'new@example.com'`); n != 1 {
		t.Error("the address did not change")
	}
	mails.next(t) // the notice to the old address
	ch, code = change("third@example.com")
	b.idle(t, 3*time.Hour)
	if c, _ := r.prove(t, ch, "third@example.com", "change", code, ""); c != 401 {
		t.Errorf("the code, the session past its idle limit: %d, want 401", c)
	}
	b.idle(t, 0)
	if a := b.form(t, "/logout", url.Values{"decision": {"yes"}}); a.code != 200 {
		t.Fatalf("the sign-out: %d", a.code)
	}
	if c, _ := r.prove(t, ch, "third@example.com", "change", code, ""); c != 401 {
		t.Errorf("the code after the sign-out: %d, want 401", c)
	}
}

// Test 13: a second page of the login leaves the form of the first good: the browser keeps its CSRF token, sent again each time with a new life. A cookie
// of another shape is replaced.
func TestTwoLoginTabsShareTheirToken(t *testing.T) {
	t.Parallel()
	r := newPagesRig(t, rigSpec{})
	r.user(t, "ann@example.com")
	b := r.tab()
	field := regexp.MustCompile(`name="csrf" value="([^"]+)"`)
	first := one(t, field, b.open(t, "/login?return=%2Fapp%2Fa").body)
	second := b.open(t, "/login?return=%2Fapp%2Fb")
	if sent := second.h.Get("Set-Cookie"); one(t, field, second.body) != first || !strings.Contains(sent, csrfCookie+"="+first) || !strings.Contains(sent, "Max-Age=3600") || !strings.Contains(sent, "SameSite=Lax") {
		t.Errorf("the second page: %q", sent)
	}
	if a := b.form(t, "/login", url.Values{"request": {"/app/a"}, "csrf": {first}, "username": {"ann@example.com"}, "password": {pw}}); a.code != 303 || a.to != "/app/a" {
		t.Errorf("the form of the first tab: %d %q", a.code, a.to)
	}
	if a := b.form(t, "/login", url.Values{"request": {"/app/a?x=1"}, "csrf": {"gone"}}); a.code != 400 || !strings.Contains(a.body, `id="signin_link" href="/login?return=%2Fapp%2Fa%3Fx%3D1"`) {
		t.Errorf("an expired form does not lead back to its address: %d %s", a.code, a.body)
	}
	if a := b.form(t, "/login", url.Values{"request": {"//evil.example/app"}, "csrf": {"gone"}}); a.code != 400 || !strings.Contains(a.body, `id="signin_link" href="/login?return=%2Fapp"`) {
		t.Errorf("an expired form with an address of another site: %d %s", a.code, a.body)
	}
	b.cookies[csrfCookie] = "short"
	if one(t, field, b.open(t, "/login?return=%2Fapp").body) == "short" || b.cookies[csrfCookie] == "short" {
		t.Error("a cookie of another shape is kept")
	}
}

// Beginning an enrolment from a page is counted with the API's enrol_authenticator: over the limit it is a 429 that says when, and makes no challenge.
func TestBeginningAnEnrolmentIsThrottled(t *testing.T) {
	t.Parallel()
	r := newPagesRig(t, rigSpec{})
	r.user(t, "ann@example.com")
	b := r.signedIn(t, "ann@example.com")
	for i := range 40 {
		a := b.send(t, "POST", "/mfa/enrol", "application/x-www-form-urlencoded", url.Values{"request": {"/app"}, "csrf": {b.cookies[csrfCookie]}}.Encode(), "Sec-Fetch-Site", "same-origin", "Origin", "http://localhost")
		if a.code == 429 && a.h.Get("Retry-After") != "" {
			if n := r.count(t, `SELECT count(*) FROM token WHERE kind = 'enrol'`); n != i {
				t.Errorf("%d challenges of %d begins", n, i)
			}
			return
		}
		if a.code != 200 {
			t.Fatalf("begin %d: %d %s", i, a.code, a.body)
		}
	}
	t.Error("40 begins, none refused")
}

// The claim name is the field name of an application's own User, when it has one.
func TestTheClaimNameIsTheUsersOwnField(t *testing.T) {
	t.Parallel()
	r := newPagesRig(t, rigSpec{ddl: `ALTER TABLE users ADD COLUMN name text`})
	id, _ := r.user(t, "ann@example.com")
	r.sql(t, `UPDATE users SET name = 'Ann Lee' WHERE id = $1`, id)
	if a := r.signedIn(t, "ann@example.com").open(t, "/app/who"); !strings.Contains(a.body, `"name":"Ann Lee"`) || !strings.Contains(a.body, `"email":"ann@example.com"`) {
		t.Errorf("who: %s", a.body)
	}
}

func TestWebKeyChecksTheReviewOnlyInASignedInTab(t *testing.T) {
	t.Parallel()
	r := newPagesRig(t, rigSpec{})
	r.user(t, "ann@example.com")
	if a := r.tab().call(t, "POST", "/_web_key", "{}"); a.code != http.StatusUnauthorized {
		t.Fatalf("signed out: %d", a.code)
	}
	b := r.signedIn(t, "ann@example.com")
	if a := b.call(t, "POST", "/_web_key", "{}"); a.code != http.StatusBadRequest || !strings.Contains(a.body, "invalid_record") {
		t.Fatalf("incomplete review: %d %s", a.code, a.body)
	}
}

func TestOAuthClientExposesTheProvidersIssuerAndScopesToPages(t *testing.T) {
	t.Parallel()
	if issuer, scopes := (identity.OAuthClient{}).OAuthProvider(); issuer != "" || scopes != nil {
		t.Fatal("a standalone schema advertised a provider")
	}
	r := newPagesRig(t, rigSpec{})
	for _, schema := range r.m.Resources() {
		if client, ok := schema.(identity.OAuthClient); ok {
			issuer, scopes := client.OAuthProvider()
			if issuer != resource || !slices.Contains(scopes, "notes:read") || !slices.Contains(scopes, "openid") {
				t.Fatalf("provider %q, scopes %v", issuer, scopes)
			}
			return
		}
	}
	t.Fatal("provider has no OAuth client schema")
}
