// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0"
)

// A person the rows of session refuse at the password of the login page, who has no factor and whom the rows would let in with one,
// sees the page mfa_enrol (the secret, the otpauth link, a code field) and gets no browser session until the first code is right; the same page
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
	if w.Code != status || ch == nil || sec == nil || req == nil || !strings.Contains(body, `id="totp_code"`) || !strings.Contains(body, `id="enrol_button"`) ||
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

var (
	recoveryIn  = regexp.MustCompile(`<li><code>([^<]+)</code></li>`)
	mfaChalIn   = regexp.MustCompile(`name="challenge" value="([^"]+)"`)
	recoveryIDs = `id="recovery_codes"`
)

// recoveryPage checks w, the answer of the first right code, is the page of the recovery codes (the session is made, and the page offers the way on)
// and goes on by its form: it returns the codes shown and the answer of the consent route.
func recoveryPage(t *testing.T, a *agent, w *httptest.ResponseRecorder, id string) (codes []string, next *httptest.ResponseRecorder) {
	t.Helper()
	body := w.Body.String()
	if w.Code != http.StatusOK || !strings.Contains(body, recoveryIDs) || !strings.Contains(body, `id="continue_button"`) || a.cookies[cookieSession] == "" {
		t.Fatalf("not the page of the recovery codes: %d %s", w.Code, body)
	}
	for _, m := range recoveryIn.FindAllStringSubmatch(body, -1) {
		codes = append(codes, m[1])
	}
	if len(codes) != recoveryCodes {
		t.Fatalf("%d recovery codes on the page, want %d: %s", len(codes), recoveryCodes, body)
	}
	return codes, a.do("GET", "/consent?request="+url.QueryEscape(id), nil)
}

// The password at the login page is refused by the rows, and the person has no factor: the enrolment page, no browser session; the first
// right code makes the factor and the session (pwd otp mfa) and the request goes on to a code, whose ID token says so.
func TestPageForcedEnrol(t *testing.T) {
	t.Parallel()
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
	if a.cookies[cookieSession] != "" || countWhere(t, p, "token", `kind IN ('browser', 'access', 'refresh', 'code')`) != 0 {
		t.Fatalf("a login that must enrol made a session or a token: %v", a.cookies)
	}
	if n := countWhere(t, p, "token", `kind = 'enrol' AND actor_id = $1 AND used_at IS NULL`, uid); n != 1 {
		t.Errorf("%d live enrol rows", n)
	}
	_, next := recoveryPage(t, a, a.enrol(id, ch, totpNow(t, p, secret), a.cookies[cookieCSRF]), id)
	var amr string
	if err := p.QueryRow(t.Context(), `SELECT amr FROM token WHERE digest = $1 AND kind = 'browser'`, z0.DigestOf(a.cookies[cookieSession])).Scan(&amr); err != nil || amr != "pwd otp mfa" {
		t.Fatalf("the session's amr: %v %v", amr, err)
	}
	if n := countWhere(t, p, "mfa", `user_id = $1 AND identity.factor_on(user_id)`, uid); n != 1 {
		t.Errorf("%d confirmed factors", n)
	}
	if n := countWhere(t, p, "token", `kind = 'enrol' AND used_at IS NULL`); n != 0 {
		t.Errorf("%d live enrol rows after the code", n)
	}
	if w = next; w.Code != http.StatusOK {
		t.Fatalf("the consent page: %d %s", w.Code, w.Body.String())
	}
	w = a.do("POST", "/consent", a.consentForm(id, "approve"))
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

// The answer that confirms the factor shows the recovery codes, once: a reload (the same form again) shows none, no later page shows them, and one
// of them logs in at the second step (and only once).
func TestPageEnrolShowsRecoveryCodesOnce(t *testing.T) {
	t.Parallel()
	m, p, through, _, _ := reuseApp(t, func(cfx) string { return personsNeedMFA })
	c := oidcClient(t, p, nil)
	signed(t, m, "ann@example.com", goodPassword, true)
	a := newAgent(t, m)
	a.through = through
	_, chal := pkce()
	id := reqID(a.do("GET", authz(c, chal), nil))
	_, ch, secret := enrolPageOf(t, a.login(id, "ann@example.com", goodPassword), http.StatusOK)
	code := totpNow(t, p, secret)
	codes, consent := recoveryPage(t, a, a.enrol(id, ch, code, a.cookies[cookieCSRF]), id)
	if len(slices.Compact(slices.Sorted(slices.Values(codes)))) != len(codes) {
		t.Errorf("the codes are not distinct: %v", codes)
	}
	if n := countWhere(t, p, "recovery", `used_at IS NULL`); n != len(codes) {
		t.Errorf("%d stored codes for %d shown", n, len(codes))
	}
	shows := func(w *httptest.ResponseRecorder) bool {
		return strings.Contains(w.Body.String(), recoveryIDs) || strings.Contains(w.Body.String(), codes[0])
	}
	if shows(consent) || shows(a.do("GET", "/account", nil)) {
		t.Error("a page after the confirm shows the recovery codes again")
	}
	if w := a.enrol(id, ch, code, a.cookies[cookieCSRF]); shows(w) || w.Code == http.StatusOK {
		t.Errorf("a reload of the confirm: %d %s", w.Code, w.Body.String())
	}
	var logins [2]*httptest.ResponseRecorder
	for i := range logins {
		b := newAgent(t, m)
		b.through = through
		_, chal := pkce()
		id2 := reqID(b.do("GET", authz(c, chal), nil))
		mfa := mfaChalIn.FindStringSubmatch(b.login(id2, "ann@example.com", goodPassword).Body.String())
		if mfa == nil {
			t.Fatal("no second step for a person with a factor")
		}
		logins[i] = b.do("POST", "/mfa", url.Values{"request": {id2}, "csrf": {b.cookies[cookieCSRF]}, "challenge": {mfa[1]}, "code": {codes[0]}})
		if (logins[i].Code == http.StatusSeeOther) != (i == 0) {
			t.Errorf("recovery code used %d times: %d", i+1, logins[i].Code)
		}
	}
}

// A wrong code shows the page again with the same secret (what the person scanned), counts a try on the challenge and makes no session; the
// right code after it still works.
func TestPageEnrolWrongCode(t *testing.T) {
	t.Parallel()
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
		if n := countWhere(t, p, "token", `kind = 'enrol' AND attempts = $1 AND used_at IS NULL`, i); n != 1 {
			t.Errorf("after %d wrong codes: %d rows with that many tries", i, n)
		}
	}
	recoveryPage(t, a, a.enrol(id, ch, totpNow(t, p, secret), a.cookies[cookieCSRF]), id) // the right code after wrong ones
}

// The secret of the page belongs to its challenge: two challenges of one user get two secrets (the second replaces the first, a secret is never
// shown to the holder of another challenge), and a reload of the same challenge shows the same secret again.
func TestPageEnrolSecretIsPerChallenge(t *testing.T) {
	t.Parallel()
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

// A browser session made before the rows asked for mfa, reused for a client they name, by a person with no factor: the enrolment page; the first code replaces the session by one with mfa and the request goes on to its code.
func TestAuthorizeReuseEnrol(t *testing.T) {
	t.Parallel()
	m, p, through, first, second := reuseApp(t, needMFAFor)
	uid := signed(t, m, "y@example.com", goodPassword, true)
	a := loggedIn(t, m, through, first, "y@example.com")
	old := a.cookies[cookieSession]
	_, chal := pkce()
	w := a.do("GET", authz(second, chal), nil)
	id, ch, secret := enrolPageOf(t, w, http.StatusOK)
	_, next := recoveryPage(t, a, a.enrol(id, ch, totpNow(t, p, secret), a.cookies[cookieCSRF]), id)
	if a.cookies[cookieSession] == old {
		t.Fatal("the first code did not replace the session")
	}
	if n := countWhere(t, p, "token", `kind = 'browser' AND actor_id = $1 AND deleted_at IS NULL AND 'mfa' = ANY (string_to_array(amr, ' '))`, uid); n != 1 {
		t.Errorf("%d live browser sessions with mfa", n)
	}
	if w = next; w.Code != http.StatusOK {
		t.Fatalf("the consent page: %d %s", w.Code, w.Body.String())
	}
	w = a.do("POST", "/consent", a.consentForm(id, "approve"))
	if u, _ := url.Parse(w.Header().Get("Location")); u == nil || u.Query().Get("code") == "" {
		t.Errorf("no code after the enrolment: %d %v", w.Code, w.Header())
	}
}

// Enrolling a factor is a credential change: a browser session older than reauthWindow (10 minutes) is no ground for it. The person with no
// factor is sent to log in again (no enrol row, no page); the login that follows, being fresh, shows the enrolment page.
func TestAuthorizeReuseEnrolNeedsFreshLogin(t *testing.T) {
	t.Parallel()
	m, p, through, first, second := reuseApp(t, needMFAFor)
	signed(t, m, "y@example.com", goodPassword, true)
	a := loggedIn(t, m, through, first, "y@example.com")
	exec(t, p, `UPDATE token SET auth_time = now() - interval '11 minutes' WHERE kind = 'browser'`)
	_, chal := pkce()
	w := a.do("GET", authz(second, chal), nil)
	loc, _ := url.Parse(w.Header().Get("Location"))
	if w.Code != http.StatusSeeOther || loc == nil || loc.Path != loginPath || strings.Contains(w.Body.String(), `id="totp_secret"`) {
		t.Fatalf("a stale session with no factor: want the login page, got %d %s %s", w.Code, w.Header().Get("Location"), w.Body.String())
	}
	if n := countWhere(t, p, "token", `kind = 'enrol'`); n != 0 {
		t.Errorf("%d enrol rows made on a stale session", n)
	}
	// the password is no refusal at the login (the rows name the client), so the login goes on to the consent route, which finds the session fresh
	w = a.login(loc.Query().Get("request"), "y@example.com", goodPassword)
	if w = a.do("GET", w.Header().Get("Location"), nil); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `id="totp_secret"`) {
		t.Errorf("the fresh login did not show the enrolment page: %d %s", w.Code, w.Body.String())
	}
}

// The pages enrol no factor on an address nobody verified: the password at the login page of a person let in unverified
// (identity.login.allow_unverified) whom the rows let in only with a factor, and /authorize's reuse of a fresh session for a client the rows ask mfa
// for once the person's address is no longer verified, each answer 403 with the words of verified_email_required, and write no enrol row and no
// session.
func TestPagesRefuseTheEnrolmentOfAnUnverifiedAddress(t *testing.T) {
	t.Parallel()
	refused := func(t *testing.T, p *pgxpool.Pool, w *httptest.ResponseRecorder) {
		t.Helper()
		if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), unverifiedDetail) || strings.Contains(w.Body.String(), `id="totp_secret"`) {
			t.Errorf("an enrolment of an unverified address: %d %s, want 403 %q", w.Code, w.Body.String(), unverifiedDetail)
		}
		if n := countWhere(t, p, "token", `kind = 'enrol'`); n != 0 {
			t.Errorf("%d enrol rows for an unverified address", n)
		}
	}
	t.Run("the login page", func(t *testing.T) {
		t.Parallel()
		m, p, through, _, _ := reuseAppWith(t, func(cfx) string { return personsNeedMFA }, func(m *Identity) { m.acct.allowUnverified.Default = true })
		c := oidcClient(t, p, nil)
		signed(t, m, "ann@example.com", goodPassword, false)
		a := newAgent(t, m)
		a.through = through
		_, chal := pkce()
		id := reqID(a.do("GET", authz(c, chal), nil))
		refused(t, p, a.login(id, "ann@example.com", goodPassword))
		if a.cookies[cookieSession] != "" {
			t.Error("the refused login made a browser session")
		}
	})
	t.Run("the reuse at authorize", func(t *testing.T) {
		t.Parallel()
		m, p, through, first, second := reuseApp(t, needMFAFor)
		uid := signed(t, m, "y@example.com", goodPassword, true)
		a := loggedIn(t, m, through, first, "y@example.com")
		exec(t, p, `UPDATE users SET email_verified_at = NULL WHERE id = $1`, uid)
		_, chal := pkce()
		refused(t, p, a.do("GET", authz(second, chal), nil))
	})
}

// The form is CSRF-checked before anything is read, and the challenge of the enrolment is no second step: neither spends or counts it.
func TestPageEnrolCSRF(t *testing.T) {
	t.Parallel()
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
	if n := countWhere(t, p, "token", `kind = 'enrol' AND attempts = 0 AND used_at IS NULL`); n != 1 {
		t.Errorf("the challenge was touched: %d untouched rows", n)
	}
	if n := countWhere(t, p, "mfa", `identity.factor_on(user_id)`); n != 0 {
		t.Errorf("%d factors confirmed", n)
	}
}

// A second step and an enrolment that /authorize begins from a browser session end with that session, for whoever holds the challenge: a sign-out (as each end of its row) and the
// idle limit, and for the enrolment a login that has grown older than reauthWindow. A
// browser with no session answers them no more; the same challenge while the session lives is good (the control).
func TestAStepOfASessionEndsWithIt(t *testing.T) {
	t.Parallel()
	const own = `kind = 'browser' AND deleted_at IS NULL`
	ends := map[string]func(t *testing.T, a *agent, p *pgxpool.Pool){
		"a sign-out": func(t *testing.T, a *agent, _ *pgxpool.Pool) {
			if w := a.do("POST", "/logout", url.Values{"csrf": {a.cookies[cookieCSRF]}}); w.Code != http.StatusOK {
				t.Fatalf("the sign-out: %d", w.Code)
			}
		},
		"the idle limit": func(t *testing.T, _ *agent, p *pgxpool.Pool) {
			exec(t, p, `UPDATE token SET used_at = now() - interval '3 hours' WHERE `+own)
		},
		"nothing": func(*testing.T, *agent, *pgxpool.Pool) {},
		"an old login": func(t *testing.T, _ *agent, p *pgxpool.Pool) {
			exec(t, p, `UPDATE token SET auth_time = now() - interval '11 minutes' WHERE `+own)
		},
	}
	for name, end := range ends {
		for _, factor := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, a factor on %v", name, factor), func(t *testing.T) {
				t.Parallel()
				m, p, through, first, second := reuseApp(t, needMFAFor)
				uid := signed(t, m, "y@example.com", goodPassword, true)
				a := loggedIn(t, m, through, first, "y@example.com")
				var secret []byte
				if factor {
					secret = factorOf(t, m, p, uid, true)
				}
				_, chal := pkce()
				w := a.do("GET", authz(second, chal), nil)
				thief := newAgent(t, m) // a browser that holds the challenge and no session
				thief.through = through

				live := name == "nothing" || factor && name == "an old login" // a second step asks no fresh login: the code is asked again
				if factor {
					ch := mfaChalIn.FindStringSubmatch(w.Body.String())
					if ch == nil {
						t.Fatalf("no second step: %d %s", w.Code, w.Body.String())
					}
					end(t, a, p)
					id := enrolRequestIn.FindStringSubmatch(w.Body.String())[1]
					got := thief.do("POST", "/mfa", url.Values{"request": {id}, "csrf": {thief.csrf(t, id)}, "challenge": {ch[1]}, "code": {totpNow(t, p, secret)}})
					if (got.Code == http.StatusSeeOther) != live || (thief.cookies[cookieSession] != "") != live {
						t.Errorf("the second step: %d, a session %v, want one %v", got.Code, thief.cookies[cookieSession] != "", live)
					}
					return
				}
				id, ch, secret := enrolPageOf(t, w, http.StatusOK)
				end(t, a, p)
				shown := thief.enrol(id, ch, "000000", thief.csrf(t, id))
				if strings.Contains(shown.Body.String(), `id="totp_secret"`) != live {
					t.Errorf("the secret is shown again: %d, want %v", shown.Code, live)
				}
				if live == strings.Contains(shown.Body.String(), "start again from the application") {
					t.Errorf("what the page of the first code says: %s", shown.Body.String())
				}
				got := thief.enrol(id, ch, totpNow(t, p, secret), thief.cookies[cookieCSRF]) // the browser's token as it is after that page
				if (got.Code == http.StatusOK) != live || (thief.cookies[cookieSession] != "") != live {
					t.Errorf("the code: %d, a session %v, want one %v", got.Code, thief.cookies[cookieSession] != "", live)
				}
				if n := countWhere(t, p, "mfa", `user_id = $1 AND identity.factor_on(user_id)`, uid); (n == 1) != live {
					t.Errorf("%d factors on", n)
				}
			})
		}
	}
}

// csrf opens the login page of an authorization request and returns the token the browser was given.
func (a *agent) csrf(t *testing.T, id string) string {
	t.Helper()
	if w := a.do("GET", "/login?request="+url.QueryEscape(id), nil); w.Code != http.StatusOK {
		t.Fatalf("the login page: %d", w.Code)
	}
	return a.cookies[cookieCSRF]
}
