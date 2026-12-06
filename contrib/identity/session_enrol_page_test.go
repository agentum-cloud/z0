// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// SET2 S08: a person the rows of session refuse at the password of the login page, who has no factor and whom the rows would let in with one,
// sees the page mfa_enroll (the secret, the otpauth link, a code field) and gets no browser session until the first code is right; the same page
// is the answer of /authorize to a session made before the rows, for a person with no factor. No QR code (an app replaces the page).

const personsNeedMFA = `{"key":"persons-need-mfa","when":{"all":[{"field":"$request.action","eq":"create"},{"field":"$request.kind","eq":"person"},{"field":"$request.amr","lacks":"mfa"}]},"then":{"effect":"deny"}}`

var (
	enrolChallenge = regexp.MustCompile(`name="challenge" value="(z0en_[^"]+)"`)
	enrolSecretIn  = regexp.MustCompile(`id="totp_secret">([A-Z2-7]+)<`)
	enrolRequestIn = regexp.MustCompile(`name="request" value="([^"]+)"`)
)

// enrolPageOf checks w is the enrolment page with its contract ids and returns what its form posts back: the request, the challenge and the secret.
func enrolPageOf(t *testing.T, w *httptest.ResponseRecorder, status int) (id, challenge string, secret []byte) {
	t.Helper()
	body := w.Body.String()
	ch, sec, req := enrolChallenge.FindStringSubmatch(body), enrolSecretIn.FindStringSubmatch(body), enrolRequestIn.FindStringSubmatch(body)
	if w.Code != status || ch == nil || sec == nil || req == nil || !strings.Contains(body, `id="totp_code"`) || !strings.Contains(body, `id="enroll_button"`) ||
		!strings.Contains(body, `name="csrf"`) || !strings.Contains(body, `href="otpauth://totp/`) || !strings.Contains(body, "secret="+sec[1]) {
		t.Fatalf("not the enrolment page: %d %s", w.Code, body)
	}
	raw, err := base32Plain.DecodeString(sec[1])
	if err != nil {
		t.Fatal(err)
	}
	return req[1], ch[1], raw
}

func (a *agent) enrol(id, challenge, code, csrf string) *httptest.ResponseRecorder {
	return a.do("POST", "/mfa/enrol", url.Values{"request": {id}, "csrf": {csrf}, "challenge": {challenge}, "code": {code}})
}

// The password at the login page is refused by the rows, and the person has no factor: the enrolment page, no browser session; the first
// right code makes the factor and the session (pwd otp mfa) and the request goes on to a code, whose ID token says so.
func TestPageForcedEnrol(t *testing.T) {
	m, p, through, _, _ := reuseApp(t, func(cfx) string { return personsNeedMFA })
	c := oidcClient(t, p, nil)
	uid := signed(t, m, "ann@example.com", goodPassword, true)
	a := newAgent(t, m)
	a.through = through
	v, chal := pkce()
	id := reqID(a.do("GET", authz(c, chal, "scope", "openid email"), nil))
	w := a.login(id, "ann@example.com", goodPassword)
	rid, ch, secret := enrolPageOf(t, w, http.StatusOK)
	if rid != id {
		t.Errorf("the page's request %q, want %q", rid, id)
	}
	if a.cookies[cookieSession] != "" || countWhere(t, p, "identity.token", `kind IN ('browser', 'access', 'refresh', 'code')`) != 0 {
		t.Fatalf("a login that must enrol made a session or a token: %v", a.cookies)
	}
	if n := countWhere(t, p, "identity.token", `kind = 'enrol' AND actor = $1 AND used_at IS NULL`, uid); n != 1 {
		t.Errorf("%d live enrol rows", n)
	}
	w = a.enrol(id, ch, totpNow(t, p, secret), a.cookies[cookieCSRF])
	if w.Code != http.StatusSeeOther || a.cookies[cookieSession] == "" {
		t.Fatalf("the first code: %d %s", w.Code, w.Body.String())
	}
	var amr []string
	if err := p.QueryRow(t.Context(), `SELECT amr FROM identity.token WHERE digest = $1 AND kind = 'browser'`, digestOf(a.cookies[cookieSession])).Scan(&amr); err != nil || strings.Join(amr, " ") != "pwd otp mfa" {
		t.Fatalf("the session's amr: %v %v", amr, err)
	}
	if n := countWhere(t, p, "identity.mfa", `user_id = $1 AND confirmed_at IS NOT NULL`, uid); n != 1 {
		t.Errorf("%d confirmed factors", n)
	}
	if n := countWhere(t, p, "identity.token", `kind = 'enrol' AND used_at IS NULL`); n != 0 {
		t.Errorf("%d live enrol rows after the code", n)
	}
	if w = a.do("GET", w.Header().Get("Location"), nil); w.Code != http.StatusOK {
		t.Fatalf("the consent page: %d %s", w.Code, w.Body.String())
	}
	w = a.do("POST", "/consent", url.Values{"request": {id}, "csrf": {a.cookies[cookieCSRF]}, "decision": {"approve"}})
	u, _ := url.Parse(w.Header().Get("Location"))
	if u == nil || u.Query().Get("code") == "" {
		t.Fatalf("no code at the client: %d %v", w.Code, w.Header())
	}
	st, out, _ := a.token(exchange(u.Query().Get("code"), v, c))
	if st != 200 {
		t.Fatalf("token: %d %v", st, out)
	}
	_, cl := claimsOf(t, out["id_token"].(string))
	if got, _ := cl["amr"].([]any); !slices.Equal(got, []any{"pwd", "otp", "mfa"}) || cl["acr"] != acrMFA {
		t.Errorf("the ID token: amr %v acr %v", cl["amr"], cl["acr"])
	}
}

// A wrong code shows the page again with the same secret (what the person scanned), counts a try on the challenge and makes no session; the
// right code after it still works.
func TestPageEnrolWrongCode(t *testing.T) {
	m, p, through, _, _ := reuseApp(t, func(cfx) string { return personsNeedMFA })
	c := oidcClient(t, p, nil)
	signed(t, m, "ann@example.com", goodPassword, true)
	a := newAgent(t, m)
	a.through = through
	_, chal := pkce()
	id := reqID(a.do("GET", authz(c, chal), nil))
	_, ch, secret := enrolPageOf(t, a.login(id, "ann@example.com", goodPassword), http.StatusOK)
	for i := 1; i <= 2; i++ {
		w := a.enrol(id, ch, "000000", a.cookies[cookieCSRF])
		_, ch2, again := enrolPageOf(t, w, http.StatusUnauthorized)
		if ch2 != ch || !slices.Equal(again, secret) || !strings.Contains(w.Body.String(), `id="error"`) || a.cookies[cookieSession] != "" {
			t.Fatalf("a wrong code: the page changed or a session was made: %d %s", w.Code, w.Body.String())
		}
		if n := countWhere(t, p, "identity.token", `kind = 'enrol' AND attempts = $1 AND used_at IS NULL`, i); n != 1 {
			t.Errorf("after %d wrong codes: %d rows with that many tries", i, n)
		}
	}
	if w := a.enrol(id, ch, totpNow(t, p, secret), a.cookies[cookieCSRF]); w.Code != http.StatusSeeOther || a.cookies[cookieSession] == "" {
		t.Errorf("the right code after wrong ones: %d %s", w.Code, w.Body.String())
	}
}

// The secret of the page belongs to its challenge: two challenges of one user get two secrets (the second replaces the first, a secret is never
// shown to the holder of another challenge), and a reload of the same challenge shows the same secret again.
func TestPageEnrolSecretIsPerChallenge(t *testing.T) {
	m, p, through, _, _ := reuseApp(t, func(cfx) string { return personsNeedMFA })
	c := oidcClient(t, p, nil)
	signed(t, m, "ann@example.com", goodPassword, true)
	var as [2]*agent
	var id, ch [2]string
	var secret [2][]byte
	for i := range as {
		as[i] = newAgent(t, m)
		as[i].through = through
		_, chal := pkce()
		rid := reqID(as[i].do("GET", authz(c, chal), nil))
		id[i], ch[i], secret[i] = enrolPageOf(t, as[i].login(rid, "ann@example.com", goodPassword), http.StatusOK)
	}
	if ch[0] == ch[1] || slices.Equal(secret[0], secret[1]) {
		t.Fatalf("two challenges, one secret: %q %q", secret[0], secret[1])
	}
	_, _, again := enrolPageOf(t, as[1].enrol(id[1], ch[1], "000000", as[1].cookies[cookieCSRF]), http.StatusUnauthorized)
	if !slices.Equal(again, secret[1]) {
		t.Errorf("a reload of the same challenge changed the secret")
	}
	_, _, other := enrolPageOf(t, as[0].enrol(id[0], ch[0], "000000", as[0].cookies[cookieCSRF]), http.StatusUnauthorized)
	if slices.Equal(other, secret[1]) {
		t.Errorf("the page of the first challenge showed the secret of the second")
	}
}

// With no key encryption key nobody enrols: the error page 503 at the login, no challenge, no session.
func TestPageEnrolNoKEK(t *testing.T) {
	m, p, through, _, _ := reuseApp(t, func(cfx) string { return personsNeedMFA })
	c := oidcClient(t, p, nil)
	signed(t, m, "ann@example.com", goodPassword, true)
	m.opt.kek = nil
	a := newAgent(t, m)
	a.through = through
	_, chal := pkce()
	id := reqID(a.do("GET", authz(c, chal), nil))
	w := a.login(id, "ann@example.com", goodPassword)
	if w.Code != http.StatusServiceUnavailable || strings.Contains(w.Body.String(), `id="totp_secret"`) || a.cookies[cookieSession] != "" ||
		countWhere(t, p, "identity.token", `kind IN ('enrol', 'browser')`) != 0 {
		t.Errorf("no key: %d %s", w.Code, w.Body.String())
	}
}

// A browser session made before the rows asked for mfa, reused for a client they name, by a person with no factor: the enrolment page (S05 answered
// access_denied); the first code replaces the session by one with mfa and the request goes on to its code.
func TestAuthorizeReuseEnrol(t *testing.T) {
	m, p, through, first, second := reuseApp(t, needMFAFor)
	uid := signed(t, m, "y@example.com", goodPassword, true)
	a := loggedIn(t, m, through, first, "y@example.com")
	old := a.cookies[cookieSession]
	_, chal := pkce()
	w := a.do("GET", authz(second, chal), nil)
	id, ch, secret := enrolPageOf(t, w, http.StatusOK)
	if w = a.enrol(id, ch, totpNow(t, p, secret), a.cookies[cookieCSRF]); w.Code != http.StatusSeeOther || a.cookies[cookieSession] == old {
		t.Fatalf("the first code: %d %s", w.Code, w.Body.String())
	}
	if n := countWhere(t, p, "identity.token", `kind = 'browser' AND actor = $1 AND revoked_at IS NULL AND 'mfa' = ANY (amr)`, uid); n != 1 {
		t.Errorf("%d live browser sessions with mfa", n)
	}
	if w = a.do("GET", w.Header().Get("Location"), nil); w.Code != http.StatusOK {
		t.Fatalf("the consent page: %d %s", w.Code, w.Body.String())
	}
	w = a.do("POST", "/consent", url.Values{"request": {id}, "csrf": {a.cookies[cookieCSRF]}, "decision": {"approve"}})
	if u, _ := url.Parse(w.Header().Get("Location")); u == nil || u.Query().Get("code") == "" {
		t.Errorf("no code after the enrolment: %d %v", w.Code, w.Header())
	}
}

// Enrolling a factor is a credential change: a browser session older than reauthWindow (10 minutes) is no ground for it. The person with no
// factor is sent to log in again (no enrol row, no page); the login that follows, being fresh, shows the enrolment page.
func TestAuthorizeReuseEnrolNeedsFreshLogin(t *testing.T) {
	m, p, through, first, second := reuseApp(t, needMFAFor)
	signed(t, m, "y@example.com", goodPassword, true)
	a := loggedIn(t, m, through, first, "y@example.com")
	exec(t, p, `UPDATE identity.token SET auth_time = now() - interval '11 minutes' WHERE kind = 'browser'`)
	_, chal := pkce()
	w := a.do("GET", authz(second, chal), nil)
	loc, _ := url.Parse(w.Header().Get("Location"))
	if w.Code != http.StatusSeeOther || loc == nil || loc.Path != loginPath || strings.Contains(w.Body.String(), `id="totp_secret"`) {
		t.Fatalf("a stale session with no factor: want the login page, got %d %s %s", w.Code, w.Header().Get("Location"), w.Body.String())
	}
	if n := countWhere(t, p, "identity.token", `kind = 'enrol'`); n != 0 {
		t.Errorf("%d enrol rows made on a stale session", n)
	}
	// the password is no refusal at the login (the rows name the client), so the login goes on to the consent route, which finds the session fresh
	w = a.login(loc.Query().Get("request"), "y@example.com", goodPassword)
	if w = a.do("GET", w.Header().Get("Location"), nil); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `id="totp_secret"`) {
		t.Errorf("the fresh login did not show the enrolment page: %d %s", w.Code, w.Body.String())
	}
}

// The form is CSRF-checked before anything is read, and the challenge of the enrolment is no second step: neither spends or counts it.
func TestPageEnrolCSRF(t *testing.T) {
	m, p, through, _, _ := reuseApp(t, func(cfx) string { return personsNeedMFA })
	c := oidcClient(t, p, nil)
	signed(t, m, "ann@example.com", goodPassword, true)
	a := newAgent(t, m)
	a.through = through
	_, chal := pkce()
	id := reqID(a.do("GET", authz(c, chal), nil))
	_, ch, secret := enrolPageOf(t, a.login(id, "ann@example.com", goodPassword), http.StatusOK)
	code := totpNow(t, p, secret)
	if w := a.enrol(id, ch, code, "x"); w.Code != http.StatusBadRequest || a.cookies[cookieSession] != "" {
		t.Errorf("without the CSRF token: %d", w.Code)
	}
	if w := a.do("POST", "/mfa", url.Values{"request": {id}, "csrf": {a.cookies[cookieCSRF]}, "challenge": {ch}, "code": {code}}); w.Code != http.StatusUnauthorized || a.cookies[cookieSession] != "" {
		t.Errorf("the enrol challenge as a second step: %d", w.Code)
	}
	if n := countWhere(t, p, "identity.token", `kind = 'enrol' AND attempts = 0 AND used_at IS NULL`); n != 1 {
		t.Errorf("the challenge was touched: %d untouched rows", n)
	}
	if n := countWhere(t, p, "identity.mfa", `confirmed_at IS NOT NULL`); n != 0 {
		t.Errorf("%d factors confirmed", n)
	}
}
