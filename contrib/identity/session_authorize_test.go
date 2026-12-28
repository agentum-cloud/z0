// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"net/http"
	"net/url"
	"regexp"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/internal/platform/platformtest"
)

// A code made from a browser session that was made before the rows of session is asked again (RFC 6749 4.1.2.1, ASVS 6.3.4). The
// rows here name the second client: the login of the page (no client) is allowed, the reuse of its session for the second client is not.

// reuseApp is a provider in an assembled app whose table of session is rows(second), with two clients and a handler to go through it.
func reuseApp(t *testing.T, rows func(second cfx) string) (m *Identity, pool *pgxpool.Pool, through http.Handler, first, second cfx) {
	t.Helper()
	return reuseAppWith(t, rows, nil)
}

// reuseAppWith is reuseApp with edit called on the module before the app is assembled on it (nil: none).
func reuseAppWith(t *testing.T, rows func(second cfx) string, edit func(*Identity)) (m *Identity, pool *pgxpool.Pool, through http.Handler, first, second cfx) {
	t.Helper()
	m, pool, _ = pm(t)
	if edit != nil {
		edit(m)
	}
	m.allowed = z0.Allowed // the real question, put through an assembled app
	first, second = newClient(t, pool, nil), newClient(t, pool, nil)
	table := sessionSeedOf(rows(second))
	verify := noTokens
	app, err := NewApp(m.Resources(), append(m.optionsWithStart(), platformtest.Fixture([]byte(table)), platformtest.Fixture([]byte(grantSeed)), linkOpt(), z0.WithPool(m.pool), z0.WithAuth(m.cfg.Resource, verify, "https://idp.example"))...)
	if err != nil {
		t.Fatal(err)
	}
	AtEnd(t, app.Close)
	through = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Host = "localhost"
		app.ServeHTTP(w, r)
	})
	return m, pool, through, first, second
}

// needMFAFor denies a code for client c made from a session whose methods lack mfa.
func needMFAFor(c cfx) string {
	return `{"key":"mfa-for-second","when":{"all":[{"field":"$actor.present","eq":true},{"field":"$request.action","eq":"create"},{"field":"client_id","ne":null},{"field":"client_id","eq":"` + c.id + `"},{"field":"$request.amr","lacks":"mfa"}]},"then":{"effect":"deny"}}`
}

// loggedIn signs a user in at the first client (a code is issued) and returns the browser that holds the session.
func loggedIn(t *testing.T, m *Identity, through http.Handler, c cfx, email string) *agent {
	t.Helper()
	a := newAgent(t, m)
	a.through = through
	_, chal := pkce()
	if code, w := a.code(c, email, chal); code == "" {
		t.Fatalf("no code for %s at the first client: %d %v", email, w.Code, w.Header())
	}
	return a
}

func errorOf(w interface{ Header() http.Header }) string {
	u, _ := url.Parse(w.Header().Get("Location"))
	if u == nil {
		return ""
	}
	return u.Query().Get("error")
}

// A pwd session reused for a client the rows now ask mfa for: a user with a factor gets the second-step page and, after it, the code; one
// with no factor gets the enrolment page (TestAuthorizeReuseEnrol follows it), and no code before it; and a client the rows do not name
// still gets its code.
func TestAuthorizeReuseAsked(t *testing.T) {
	t.Parallel()
	m, pool, through, first, second := reuseApp(t, needMFAFor)
	y := signed(t, m, "y@example.com", goodPassword, true)
	z := signed(t, m, "z@example.com", goodPassword, true)
	_, chal := pkce()

	ay := loggedIn(t, m, through, first, "y@example.com")
	if code, w := ay.code(first, "y@example.com", chal); code == "" {
		t.Errorf("the client the rows do not name: no code: %d %v", w.Code, w.Header())
	}
	w := ay.do("GET", authz(second, chal), nil)
	if enrolPageOf(t, w, http.StatusOK); countWhere(t, pool, "token", `kind = 'enrol' AND actor_id = $1`, y) != 1 {
		t.Errorf("no factor: %d %v", w.Code, w.Header())
	}
	if n := countWhere(t, pool, "token", `kind = 'code' AND client_id = $1 AND actor_id = $2`, second.id, y); n != 0 {
		t.Errorf("%d codes for the second client after a refusal", n)
	}

	az := loggedIn(t, m, through, first, "z@example.com")
	secret := factorOf(t, m, pool, z, true) // the factor came after the session: it is a pwd one
	w = az.do("GET", authz(second, chal), nil)
	body := w.Body.String()
	ch := regexp.MustCompile(`name="challenge" value="(z0mf_[^"]+)"`).FindStringSubmatch(body)
	id := regexp.MustCompile(`name="request" value="([^"]+)"`).FindStringSubmatch(body)
	if w.Code != http.StatusOK || ch == nil || id == nil {
		t.Fatalf("a user with a factor: %d %s", w.Code, body)
	}
	w = az.do("POST", "/mfa", url.Values{"request": {id[1]}, "csrf": {az.cookies[cookieCSRF]}, "challenge": {ch[1]}, "code": {totpNow(t, pool, secret)}})
	if w.Code != http.StatusSeeOther {
		t.Fatalf("the second step: %d %s", w.Code, w.Body.String())
	}
	if w = az.do("GET", w.Header().Get("Location"), nil); w.Code != http.StatusOK {
		t.Fatalf("the consent page after the second step: %d %s", w.Code, w.Body.String())
	}
	w = az.do("POST", "/consent", az.consentForm(id[1], "approve"))
	if u, _ := url.Parse(w.Header().Get("Location")); u == nil || u.Query().Get("code") == "" {
		t.Errorf("no code after the second step: %d %v", w.Code, w.Header())
	}
}

// A row that denies the second client ends the request with access_denied, whatever the second step could add (the same question with the
// methods `pwd otp mfa` is refused too, so a user with a factor is not sent to it), and no code row is made.
func TestAuthorizeReuseDenied(t *testing.T) {
	t.Parallel()
	m, pool, through, first, second := reuseApp(t, func(c cfx) string {
		return `{"key":"no-second","when":{"all":[{"field":"$actor.present","eq":true},{"field":"$request.action","eq":"create"},{"field":"client_id","ne":null},{"field":"client_id","eq":"` + c.id + `"}]},"then":{"effect":"deny"}}`
	})
	x := signed(t, m, "x@example.com", goodPassword, true)
	a := loggedIn(t, m, through, first, "x@example.com")
	factorOf(t, m, pool, x, true)
	_, chal := pkce()
	w := a.do("GET", authz(second, chal), nil)
	if w.Code != http.StatusSeeOther || errorOf(w) != "access_denied" {
		t.Errorf("a denied client: %d %v %s", w.Code, w.Header(), w.Body.String())
	}
	if n := countWhere(t, pool, "token", `kind = 'code' AND client_id = $1`, second.id); n != 0 {
		t.Errorf("%d code rows for the denied client", n)
	}
	if n := countWhere(t, pool, "token", `kind = 'mfa' AND actor_id = $1`, x); n != 0 {
		t.Errorf("%d second-step challenges for a refusal nothing lifts", n)
	}
}

// prompt=none cannot show the second step: a refusal that it would lift is interaction_required.
func TestAuthorizeReusePromptNone(t *testing.T) {
	t.Parallel()
	m, pool, through, first, second := reuseApp(t, needMFAFor)
	z := signed(t, m, "z@example.com", goodPassword, true)
	a := loggedIn(t, m, through, first, "z@example.com")
	factorOf(t, m, pool, z, true)
	_, chal := pkce()
	w := a.do("GET", authz(second, chal, "prompt", "none", "scope", "openid notes:read"), nil)
	if w.Code != http.StatusSeeOther || errorOf(w) != "interaction_required" {
		t.Errorf("prompt=none: %d %v %s", w.Code, w.Header(), w.Body.String())
	}
}
