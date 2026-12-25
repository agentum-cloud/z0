// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0"
)

// bs is the browser session of the agent's cookies, as the module reads it.
func (a *agent) bs() bsession {
	a.t.Helper()
	req := httptest.NewRequest("GET", "/", nil)
	for k, v := range a.cookies {
		req.AddCookie(&http.Cookie{Name: k, Value: v})
	}
	bs, ok, err := a.m.browser(req)
	if err != nil || !ok {
		a.t.Fatalf("no browser session: %v %v", ok, err)
	}
	return bs
}

// tokenFrom sends a token request with a grant type nobody offers from an address, authenticated by the Basic header of the client: a 400
// unsupported_grant_type means the client was authenticated, 401 that it was not, 429 that its address is throttled.
func tokenFrom(m *Module, remote string, id, secret string) (int, string) {
	req := httptest.NewRequest("POST", "/token", strings.NewReader(url.Values{"grant_type": {"bogus"}}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.SetBasicAuth(url.QueryEscape(id), url.QueryEscape(secret))
	req.RemoteAddr = remote
	w := httptest.NewRecorder()
	served(m).ServeHTTP(w, req)
	return w.Code, w.Header().Get("Retry-After")
}

// RFC 6749 2.3.1 with the lead's ruling: only a failure is counted, by the address and by (client, address), NEVER by the client alone, the
// secret is verified first and a correct one is accepted whatever the counters say, and a failure writes only its throttle rows.
func TestClientAuthenticationCountsFailuresByAddressNeverByClientAlone_Spec_RFC6749_2_3_1(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	secret := "a secret with a space+plus%"
	x := newClient(t, pool, func(o *cOpts) { o.method, o.secret = authBasic, secret })
	rows := func(table string) int { return countWhere(t, pool, table, "true") }
	before := map[string]int{"identity.token": rows("identity.token"), "oauth_grants": rows("oauth_grants"), "identity.auth_request": rows("identity.auth_request")}
	attempts := rows("identity.attempt")
	if st, _ := tokenFrom(m, "198.51.100.1:1", x.id, secret); st != http.StatusBadRequest {
		t.Fatalf("the right secret: %d", st)
	}
	if rows("identity.attempt") != attempts {
		t.Error("a success wrote a throttle row")
	}
	if st, _ := tokenFrom(m, "198.51.100.1:1", x.id, "wrong"); st != http.StatusUnauthorized {
		t.Fatalf("a wrong secret: %d", st)
	}
	if got := rows("identity.attempt"); got != attempts+2 { // the pair and the address
		t.Errorf("a failure wrote %d throttle rows, want 2", got-attempts)
	}
	for table, n := range before {
		if rows(table) != n {
			t.Errorf("a failed authentication wrote to %s", table)
		}
	}
	// the sixth wrong secret of one address is throttled, and the right one is still accepted from it
	var st int
	var retry string
	for range 6 {
		st, retry = tokenFrom(m, "198.51.100.2:1", x.id, "wrong")
	}
	if st != http.StatusTooManyRequests || retry == "" {
		t.Errorf("the sixth wrong secret: %d Retry-After %q", st, retry)
	}
	if st, _ := tokenFrom(m, "198.51.100.2:1", x.id, secret); st != http.StatusBadRequest {
		t.Errorf("the right secret from a throttled address: %d", st)
	}
	// strangers cannot lock the client out: 1000 failures from other addresses leave a new address and the client itself untouched
	for i := range 1000 {
		tokenFrom(m, fmt.Sprintf("10.%d.%d.7:1", i/250, i%250), x.id, "wrong")
	}
	if st, _ := tokenFrom(m, "203.0.113.9:1", x.id, "wrong"); st != http.StatusUnauthorized {
		t.Errorf("a wrong secret from a new address after 1000 elsewhere: %d (a counter of the client alone locks it out)", st)
	}
	if st, _ := tokenFrom(m, "203.0.113.10:1", x.id, secret); st != http.StatusBadRequest {
		t.Errorf("the right secret from a new address after 1000 failures elsewhere: %d", st)
	}
}

// RFC 6749 2.3.1: the id and the secret of a Basic header are form-url-encoded first, and one method only; a parameter is not sent twice.
func TestBasicAuthenticationDecodesAndRefusesTwoMethodsOrTwoIds_Spec_RFC6749_2_3_1(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	secret := "p w+d%41"
	c := newClient(t, pool, func(o *cOpts) { o.method, o.secret = authBasic, secret })
	if st, _ := tokenFrom(m, "198.51.100.3:1", c.id, secret); st != http.StatusBadRequest {
		t.Errorf("the encoded id and secret: %d", st)
	}
	oddSecret := "p w+d%41 odd" // a digest is unique among live rows: not the first client's secret
	odd := newClient(t, pool, func(o *cOpts) { o.method, o.secret = authBasic, oddSecret })
	exec(t, pool, `UPDATE oauth_clients SET client_id = 'an id+with%25 signs' WHERE client_id = $1`, odd.id)
	if st, _ := tokenFrom(m, "198.51.100.3:1", "an id+with%25 signs", oddSecret); st != http.StatusBadRequest {
		t.Errorf("an id with a space, a plus and a percent: %d", st)
	}
	// the raw value, not encoded, is another secret
	raw := httptest.NewRequest("POST", "/token", strings.NewReader("grant_type=bogus"))
	raw.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	raw.Header.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(c.id+":"+secret)))
	w := httptest.NewRecorder()
	served(m).ServeHTTP(w, raw)
	if w.Code != http.StatusUnauthorized {
		t.Errorf("an unencoded secret with a plus and a percent: %d", w.Code)
	}
	for name, body := range map[string]string{"basic and the secret in the body": "grant_type=bogus&client_secret=x", "client_id twice": "grant_type=bogus&client_id=" + c.id + "&client_id=" + c.id,
		"client_id of another": "grant_type=bogus&client_id=other"} {
		req := httptest.NewRequest("POST", "/token", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.SetBasicAuth(url.QueryEscape(c.id), url.QueryEscape(secret))
		if name == "client_id twice" {
			req.Header.Del("Authorization")
		}
		w := httptest.NewRecorder()
		served(m).ServeHTTP(w, req)
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "invalid_request") {
			t.Errorf("%s: %d %s", name, w.Code, w.Body.String())
		}
	}
}

// RFC 6749 3.2: a parameter is not sent twice.
func TestGrantTypeSentTwiceIsInvalidRequest_Spec_RFC6749_3_2(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	c := newClient(t, pool, nil)
	st, out, _ := newAgent(t, m).token(url.Values{"grant_type": {"refresh_token", "refresh_token"}, "refresh_token": {"x"}, "client_id": {c.id}})
	if st != http.StatusBadRequest || out["error"] != "invalid_request" {
		t.Errorf("%d %v", st, out)
	}
}

// OAuth 2.1 4.3.3, RFC 6749 6: a narrower refresh narrows the access token of that answer; the new refresh token keeps the scope of the old.
func TestARefreshThatNarrowsKeepsTheScopeOfTheNewRefreshToken_Spec_RFC6749_6(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	uid := signed(t, m, "ann@example.com", goodPassword, true)
	c := newClient(t, pool, nil)
	rt, _ := seedFamily(t, m, pool, uid, c)
	refresh := func(rt string, extra ...string) map[string]any {
		f := url.Values{"grant_type": {"refresh_token"}, "refresh_token": {rt}, "client_id": {c.id}}
		for i := 0; i+1 < len(extra); i += 2 {
			f.Set(extra[i], extra[i+1])
		}
		st, out, _ := newAgent(t, m).token(f)
		if st != 200 {
			t.Fatalf("refresh: %d %v", st, out)
		}
		return out
	}
	narrow := refresh(rt, "scope", "notes:read")
	if p, _ := m.Verify(context.Background(), s2(narrow["access_token"])); strings.Join(p.Scopes, " ") != "notes:read" {
		t.Errorf("the access token of a narrowed refresh: %v", p.Scopes)
	}
	again := refresh(s2(narrow["refresh_token"]))
	if p, _ := m.Verify(context.Background(), s2(again["access_token"])); len(p.Scopes) != 3 {
		t.Errorf("the refresh token after a narrowed one lost its scope: %v", p.Scopes)
	}
}

// RFC 9700 4.11.2 and OIDC Core 3.1.2.6 (owner decision 1, 2026-12-06; it was "a page for everybody"): an error of the request whose client and
// address are known good is a page for a visitor and goes to the registered address, with error, state and iss, for a user who is signed in at
// a static client; an unknown client or address is a page for everybody. The user's own refusal (access_denied) is still the consent page's.
func TestARequestErrorIsRedirectedToAStaticClientOfASignedInUser_Spec_RFC9700_4_11_2(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	signed(t, m, "ann@example.com", goodPassword, true)
	c := newClient(t, pool, nil)
	_, chal := pkce()
	a := signedIn(t, m, c, "ann@example.com")
	long := strings.Repeat("s", 513)
	for name, tc := range map[string]struct {
		q        string
		status   int    // the page's status: of a visitor, and of anybody when the error is not redirected
		err      string // the code the page names, and the error the redirect carries
		redirect bool   // a signed-in user is sent to the registered address
	}{
		"missing response_type": {authz(c, chal, "response_type", ""), 400, "invalid_request", true},
		"unsupported type":      {authz(c, chal, "response_type", "token"), 400, "unsupported_response_type", true},
		"state too long":        {authz(c, chal, "state", long), 400, "invalid_request", true},
		"nonce too long":        {authz(c, chal, "nonce", long), 400, "invalid_request", true},
		"scope not allowed":     {authz(c, chal, "scope", "notes:admin"), 400, "invalid_scope", true},
		"no challenge":          {authz(c, "", "scope", "notes:read"), 400, "invalid_request", true},
		"unknown client":        {authz(cfx{id: "nobody"}, chal), 400, "", false},
		"no client":             {authz(c, chal, "client_id", ""), 400, "", false},
		"another address":       {authz(c, chal, "redirect_uri", "https://evil.example/cb"), 400, "", false},
		"no address":            {authz(c, chal, "redirect_uri", ""), 400, "", false},
		"address twice":         {authz(c, chal) + "&redirect_uri=https://evil.example/cb", 400, "", false},
		"query too long":        {authz(c, chal, "state", strings.Repeat("s", 512), "x", strings.Repeat("p", 4096)), 414, "", false},
	} {
		anon, w := get(m, tc.q), a.do("GET", tc.q, nil)
		if anon.Code != tc.status || anon.Header().Get("Location") != "" {
			t.Errorf("%s, signed out: want a %d page: %d %v", name, tc.status, anon.Code, anon.Header().Get("Location"))
		} else if tc.err != "" && !strings.Contains(anon.Body.String(), "("+tc.err+")") {
			t.Errorf("%s, signed out: the page does not name %s: %s", name, tc.err, anon.Body.String())
		}
		if !tc.redirect {
			if w.Code != tc.status || w.Header().Get("Location") != "" {
				t.Errorf("%s, signed in: want a %d page: %d %v", name, tc.status, w.Code, w.Header().Get("Location"))
			}
			continue
		}
		loc, _ := url.Parse(w.Header().Get("Location"))
		if w.Code != http.StatusSeeOther || loc == nil || loc.Scheme+"://"+loc.Host+loc.Path != cb || loc.Query().Get("error") != tc.err || loc.Query().Get("iss") != "https://id.example.com" || loc.Query().Has("error_description") {
			t.Errorf("%s, signed in: want a redirect with %s: %d %v", name, tc.err, w.Code, w.Header().Get("Location"))
		} else if want := map[bool]string{true: long, false: "st-1"}[name == "state too long"]; loc.Query().Get("state") != want {
			t.Errorf("%s, signed in: the state came back as %q", name, loc.Query().Get("state"))
		}
	}
	// an empty parameter is as omitted: no error at all
	if w := a.do("GET", authz(c, chal, "request", "")+"&request=", nil); w.Code != http.StatusSeeOther || strings.Contains(w.Header().Get("Location"), "error=") {
		t.Errorf("an empty request object: %d %v", w.Code, w.Header().Get("Location"))
	}
	// the user's own refusal is redirected to the exact registered address, with the state and the issuer
	id := reqID(a.do("GET", authz(newClient(t, pool, nil), chal), nil)) // a client nobody consented to
	w := a.consent(id, "deny")
	loc, _ := url.Parse(w.Header().Get("Location"))
	if w.Code != http.StatusSeeOther || loc == nil || loc.Scheme+"://"+loc.Host+loc.Path != cb || loc.Query().Get("error") != "access_denied" || loc.Query().Get("state") != "st-1" || loc.Query().Get("iss") == "" {
		t.Errorf("a refusal: %d %v", w.Code, w.Header().Get("Location"))
	}
	// a denial is by a signed-in user only: with no session the consent answer goes to the login
	anon := newAgent(t, m)
	id = reqID(a.do("GET", authz(newClient(t, pool, nil), chal), nil)) // a request of the signed-in user that nobody consented to
	if id == "" {
		t.Fatal("no request id")
	}
	anon.cookies[cookieCSRF] = strings.Repeat("c", bodyLen)
	w = anon.do("POST", "/consent", url.Values{"request": {id}, "csrf": {anon.cookies[cookieCSRF]}, "decision": {"deny"}})
	if strings.HasPrefix(w.Header().Get("Location"), "https://") || !strings.HasPrefix(w.Header().Get("Location"), "/login") {
		t.Errorf("a denial with no session: %d %v", w.Code, w.Header().Get("Location"))
	}
}

// RFC 6749 3.1.2: the registered query is kept as written, and the parameters follow it.
func TestTheRegisteredQueryOfARedirectAddressIsKeptAsWritten_Spec_RFC6749_3_1_2(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	signed(t, m, "ann@example.com", goodPassword, true)
	reg := "https://app.example.com/cb?z=1&flag&a=%7E"
	c := newClient(t, pool, func(o *cOpts) { o.redirects = []string{reg} })
	a := newAgent(t, m)
	_, chal := pkce()
	_, w := a.code(c, "ann@example.com", chal, "redirect_uri", reg)
	if loc := w.Header().Get("Location"); !strings.HasPrefix(loc, reg+"&") || !strings.Contains(loc, "code=") {
		t.Errorf("code: %v", loc)
	}
	// the refusal of the user is the one error that goes to the address
	other := newClient(t, pool, func(o *cOpts) { o.redirects = []string{reg} })
	id := reqID(a.do("GET", authz(other, chal, "redirect_uri", reg), nil))
	w = a.consent(id, "deny")
	if loc := w.Header().Get("Location"); !strings.HasPrefix(loc, reg+"&") || !strings.Contains(loc, "error=access_denied") {
		t.Errorf("error: %v", loc)
	}
}

// ASVS V7.4.4: POST /logout ends the browser session, behind the form token; the consent page says how long the consent lasts and offers it.
func TestLogoutEndsTheBrowserSessionAndTheConsentPageSaysHowLongItLasts_Spec_ASVS_V7_4_4_RFC6749_10_2(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	signed(t, m, "ann@example.com", goodPassword, true)
	c := newClient(t, pool, nil)
	a := newAgent(t, m)
	_, chal := pkce()
	w := a.do("GET", authz(c, chal), nil)
	id := reqID(w)
	if w = a.login(id, "ann@example.com", goodPassword); w.Code != http.StatusSeeOther {
		t.Fatalf("login: %d", w.Code)
	}
	page := a.do("GET", "/consent?request="+url.QueryEscape(id), nil).Body.String()
	for _, want := range []string{"This consent lasts until it is withdrawn", "Each access it gives lasts", `id="logout_button"`, `action="/logout"`} {
		if !strings.Contains(page, want) {
			t.Errorf("the consent page lacks %q", want)
		}
	}
	for name, form := range map[string]url.Values{"no form token": {}, "a wrong form token": {"csrf": {strings.Repeat("x", bodyLen)}}} {
		if w := a.do("POST", "/logout", form); w.Code != http.StatusBadRequest {
			t.Errorf("%s: %d", name, w.Code)
		}
		if _, ok, _ := m.browser(httptestReq(a)); !ok {
			t.Fatalf("%s: the session ended", name)
		}
	}
	w = a.do("POST", "/logout", url.Values{"csrf": {a.cookies[cookieCSRF]}})
	if w.Code != 200 || !strings.Contains(w.Body.String(), "signed out") {
		t.Errorf("logout: %d %s", w.Code, w.Body.String())
	}
	if _, has := a.cookies[cookieSession]; has {
		t.Error("the cookie was not cleared")
	}
	if n := countWhere(t, pool, "identity.token", "kind = 'browser' AND revoked_at IS NULL"); n != 0 {
		t.Errorf("%d browser sessions are still live", n)
	}
	if loc := a.do("GET", authz(c, chal), nil).Header().Get("Location"); !strings.HasPrefix(loc, "/login") {
		t.Errorf("after logout: %v", loc)
	}
}

// httptestReq is a request carrying the cookies of an agent.
func httptestReq(a *agent) *http.Request {
	req := httptest.NewRequest("GET", "/", nil)
	for k, v := range a.cookies {
		req.AddCookie(&http.Cookie{Name: k, Value: v})
	}
	return req
}

// A1: a request of /authorize is a row of at most 4 KiB; nothing stored outlives its expiry, one address starts only so many, and what is
// too long is refused before anything is stored.
func TestAuthorizeStoresBoundedRowsThatPruneDeletesAndRateLimitsAnAddress_Spec_RFC6749_3_1(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	c := newClient(t, pool, nil)
	_, chal := pkce()
	long := authz(c, chal, "state", strings.Repeat("s", 512), "nonce", strings.Repeat("n", 512), "resource", apiRes)
	for range 20 {
		if w := get(m, long); w.Code != http.StatusSeeOther {
			t.Fatalf("a long request: %d", w.Code)
		}
	}
	var size int
	if err := pool.QueryRow(context.Background(), `SELECT sum(pg_column_size(t.*)) FROM identity.auth_request t`).Scan(&size); err != nil || size > 20*4096 {
		t.Errorf("20 requests are %d bytes (%v)", size, err)
	}
	exec(t, pool, `UPDATE identity.auth_request SET expires_at = now() - interval '1 second'`)
	if n, err := m.Prune(appCtx(m)); err != nil || n < 20 {
		t.Errorf("Prune: %d %v", n, err)
	}
	if n := countWhere(t, pool, "identity.auth_request", "true"); n != 0 {
		t.Errorf("%d expired requests stay after Prune", n)
	}
	// too long: a page, no row
	before := countWhere(t, pool, "identity.auth_request", "true")
	if w := get(m, authz(c, chal, "x", strings.Repeat("p", 4096))); w.Code != http.StatusRequestURITooLong {
		t.Errorf("a query over 4 KiB: %d", w.Code)
	}
	if countWhere(t, pool, "identity.auth_request", "true") != before {
		t.Error("an over-long request stored a row")
	}
}

func TestAuthorizeRateLimitsOneAddress(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	c := newClient(t, pool, nil)
	_, chal := pkce()
	var last *httptest.ResponseRecorder
	for i := 0; i < 121; i++ {
		last = get(m, authz(c, chal))
		if i < 120 && last.Code != http.StatusSeeOther {
			t.Fatalf("request %d: %d", i+1, last.Code)
		}
	}
	if last.Code != http.StatusTooManyRequests || last.Header().Get("Retry-After") == "" {
		t.Errorf("the 121st request of one address: %d %v", last.Code, last.Header())
	}
	req := httptest.NewRequest("GET", authz(c, chal), nil)
	req.RemoteAddr = "198.51.100.77:1"
	w := httptest.NewRecorder()
	publicApp(m).ServeHTTP(w, req)
	if w.Code != http.StatusSeeOther {
		t.Errorf("another address: %d", w.Code)
	}
}

// state and nonce are at most 512 bytes: a request with more is invalid_request (a page for a visitor, the address of a static client for a signed-in
// user) and stores nothing.
func TestStateAndNonceAreAtMost512Bytes(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	signed(t, m, "ann@example.com", goodPassword, true)
	c := newClient(t, pool, nil)
	a := signedIn(t, m, c, "ann@example.com")
	_, chal := pkce()
	n := countWhere(t, pool, "identity.auth_request", "true")
	for _, k := range []string{"state", "nonce"} {
		q := authz(c, chal, k, strings.Repeat("s", 513))
		if w := get(m, q); w.Code != http.StatusBadRequest || w.Header().Get("Location") != "" || !strings.Contains(w.Body.String(), "(invalid_request)") || !strings.Contains(w.Body.String(), "512") {
			t.Errorf("%s of 513 bytes, a visitor: %d %v", k, w.Code, w.Body.String())
		}
		if w := a.do("GET", q, nil); !invalidRequestAt(w) {
			t.Errorf("%s of 513 bytes, signed in: %d %v", k, w.Code, w.Header().Get("Location"))
		}
	}
	if countWhere(t, pool, "identity.auth_request", "true") != n {
		t.Error("a refused request stored a row")
	}
	if loc := a.do("GET", authz(c, chal, "state", strings.Repeat("s", 512)), nil).Header().Get("Location"); strings.Contains(loc, "error=") {
		t.Errorf("512 bytes is allowed: %v", loc)
	}
}

// B-F15: the guards of the code and the request that no other test held.
func TestACodeIsIssuedOnceADenialConsumesAndAnExpiredOrSignedOutRequestIsGone(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	if got := newProviderSettings().code.Max; got != 10*time.Minute { // RFC 6749 4.1.2: a code lives a short time, 10 minutes at the most
		t.Errorf("code_ttl may be set up to %v", got)
	}
	signed(t, m, "ann@example.com", goodPassword, true)
	c := newClient(t, pool, nil)
	a := signedIn(t, m, c, "ann@example.com")
	ctx := appCtx(m) // the issue asks the rows of session: the context of the app, as the module's code has it
	_, chal := pkce()
	fresh := func() string {
		id, err := m.storeRequest(ctx, areq{client: c.id, redirect: cb, scopes: []string{"notes:read"}, audience: []string{apiRes}, challenge: chal}, nil)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	id := fresh()
	if _, err := m.issueCode(ctx, id, a.bs()); err != nil {
		t.Fatalf("the first code: %v", err)
	}
	if _, err := m.issueCode(ctx, id, a.bs()); !errors.Is(err, errRequestGone) {
		t.Errorf("a second code of one request: %v", err)
	}
	// a request that expired is not read, shown or answered
	id = fresh()
	exec(t, pool, `UPDATE identity.auth_request SET expires_at = now() - interval '1 second' WHERE digest = $1`, digestOf(id))
	if _, found, _ := m.peekRequest(ctx, id); found {
		t.Error("an expired request was read")
	}
	if _, err := m.issueCode(ctx, id, a.bs()); !errors.Is(err, errRequestGone) {
		t.Errorf("a code for an expired request: %v", err)
	}
	// a denial consumes the request: approving it afterwards finds it gone
	other := newClient(t, pool, nil)
	id = reqID(a.do("GET", authz(other, chal), nil))
	w := a.consent(id, "deny")
	if loc := w.Header().Get("Location"); !strings.Contains(loc, "error=access_denied") {
		t.Fatalf("deny: %d %v", w.Code, loc)
	}
	if w := a.do("POST", "/consent", url.Values{"request": {id}, "csrf": {a.cookies[cookieCSRF]}, "decision": {"approve"}}); w.Code != http.StatusBadRequest {
		t.Errorf("approving a denied request: %d", w.Code)
	}
	// a browser session that was ended in between: no code
	id = fresh()
	bs := a.bs()
	exec(t, pool, `UPDATE identity.token SET revoked_at = now() WHERE kind = 'browser'`)
	if _, err := m.issueCode(ctx, id, bs); !errors.Is(err, errRequestGone) {
		t.Errorf("a code for a session that ended: %v", err)
	}
}

// OAuthClient declares its scopes: a client may carry only scopes the application declares (the operations' scopes and the OIDC ones).
func TestAClientsScopesAreAmongTheDeclaredOnes(t *testing.T) {
	t.Parallel()
	hook := OAuthClient{declared: []string{"notes:read", "openid"}}.Hook()
	run := func(scopes string) error {
		return hook(context.Background(), z0.Request{Op: z0.OpCreate, Kind: z0.KindPerson, Actor: "u"}, map[string]any{"name": "n", "redirect_uris": []any{cb}, "allowed_scopes": scopes,
			"token_endpoint_auth_method": authNone, "kind_ceiling": "agent", "trusted": false, "pkce_required": true, "signup": modeClosed})
	}
	var fe z0.FieldError
	if err := run("notes:read admin"); !errors.As(err, &fe) || fe.Code != "unknown_scope" {
		t.Errorf("an undeclared scope: %v", err)
	}
	if err := run("notes:read openid"); err != nil {
		t.Errorf("declared scopes: %v", err)
	}
	// a row that holds an undeclared scope anyway (written by SQL) never gives it
	m, pool, _ := pm(t)
	signed(t, m, "ann@example.com", goodPassword, true)
	c := newClient(t, pool, func(o *cOpts) { o.scopes = "notes:read admin" })
	a := signedIn(t, m, c, "ann@example.com")
	_, chal := pkce()
	if w := get(m, authz(c, chal, "scope", "admin")); w.Code != http.StatusBadRequest || w.Header().Get("Location") != "" || !strings.Contains(w.Body.String(), "(invalid_scope)") {
		t.Errorf("asking for an undeclared scope, a visitor: %d %v", w.Code, w.Header().Get("Location"))
	}
	if w := a.do("GET", authz(c, chal, "scope", "admin"), nil); w.Code != http.StatusSeeOther || errorOf(w) != "invalid_scope" {
		t.Errorf("asking for an undeclared scope, signed in: %d %v", w.Code, w.Header().Get("Location"))
	}
	out := issued(t, m, c, "ann@example.com", "scope", "")
	if p, _ := m.Verify(context.Background(), s2(out["access_token"])); strings.Join(p.Scopes, " ") != "notes:read" {
		t.Errorf("the default scopes of the client: %v", p.Scopes)
	}
}

// A client that is deleted takes its grants and every token of it with it, in the transaction of the delete; a restore brings none back.
func TestDeletingAClientRevokesItsGrantsAndTokens_Spec_RFC7009_RFC6749_6(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	signed(t, m, "ann@example.com", goodPassword, true)
	c := newClient(t, pool, nil)
	out := issued(t, m, c, "ann@example.com", "scope", "notes:read offline_access")
	ctx := context.Background()
	if _, err := m.Verify(ctx, s2(out["access_token"])); err != nil {
		t.Fatalf("before: %v", err)
	}
	if err := deleteClientAsModule(t, m, c.id); err != nil { // the engine's delete: the Hook ends each grant, the trigger revokes the tokens
		t.Fatal(err)
	}
	if _, err := m.Verify(ctx, s2(out["access_token"])); err == nil {
		t.Error("the access token of a deleted client is still valid")
	}
	if n := countWhere(t, pool, "oauth_grants", "client_id = $1 AND revoked_at IS NULL AND deleted_at IS NULL", c.id); n != 0 {
		t.Errorf("%d grants of a deleted client are live", n)
	}
	if n := countWhere(t, pool, "identity.token", "client_id = $1 AND revoked_at IS NULL", c.id); n != 0 {
		t.Errorf("%d tokens of a deleted client are live", n)
	}
	st, body, _ := newAgent(t, m).token(url.Values{"grant_type": {"refresh_token"}, "refresh_token": {s2(out["refresh_token"])}, "client_id": {c.id}})
	if st != http.StatusUnauthorized || body["error"] != "invalid_client" { // the client no longer exists
		t.Errorf("refresh of a deleted client: %d %v", st, body)
	}
	exec(t, pool, `UPDATE oauth_clients SET deleted_at = NULL WHERE client_id = $1`, c.id) // a restore by SQL
	if _, err := m.Verify(ctx, s2(out["access_token"])); err == nil {
		t.Error("a restore brought a token back")
	}
	if n := countWhere(t, pool, "oauth_grants", "client_id = $1 AND revoked_at IS NULL AND deleted_at IS NULL", c.id); n != 0 {
		t.Errorf("a restore brought %d grants back", n)
	}
}

// A soft delete of the row by SQL (not the engine's delete) revokes the tokens of the client in its own transaction and leaves the grants: they end in the
// Hook of the engine's delete, one write each. A grant that stays is no consent of a client that is gone: the client is not found.
func TestARawSoftDeleteOfAClientRevokesItsTokensAndLeavesTheGrants_Spec_RFC7009_RFC6749_6(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	signed(t, m, "ann@example.com", goodPassword, true)
	c := newClient(t, pool, nil)
	out := issued(t, m, c, "ann@example.com", "scope", "notes:read offline_access")
	exec(t, pool, `UPDATE oauth_clients SET deleted_at = now() WHERE client_id = $1`, c.id)
	if _, err := m.Verify(context.Background(), s2(out["access_token"])); err == nil {
		t.Error("the access token of a deleted client is still valid")
	}
	if n := countWhere(t, pool, "identity.token", "client_id = $1 AND revoked_at IS NULL", c.id); n != 0 {
		t.Errorf("%d tokens of a deleted client are live", n)
	}
	if n := countWhere(t, pool, "oauth_grants", "client_id = $1 AND revoked_at IS NULL AND deleted_at IS NULL", c.id); n != 1 {
		t.Errorf("the trigger no longer ends grants: %d live, want 1", n)
	}
	if st, body, _ := newAgent(t, m).token(url.Values{"grant_type": {"refresh_token"}, "refresh_token": {s2(out["refresh_token"])}, "client_id": {c.id}}); st != http.StatusUnauthorized || body["error"] != "invalid_client" {
		t.Errorf("refresh of a deleted client: %d %v", st, body)
	}
}

// A hard DELETE of the row (SQL, or a purge) revokes the tokens of the client the same way, its grants having gone before it (the edge is a foreign key):
// nothing is issued on a client that is gone.
func TestAHardDeleteOfAClientRevokesItsGrantsAndTokens_Spec_RFC7009_RFC6749_6(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	signed(t, m, "ann@example.com", goodPassword, true)
	c := newClient(t, pool, nil)
	out := issued(t, m, c, "ann@example.com", "scope", "notes:read offline_access")
	ctx := context.Background()
	if _, err := m.Verify(ctx, s2(out["access_token"])); err != nil {
		t.Fatalf("before: %v", err)
	}
	exec(t, pool, `DELETE FROM oauth_grants WHERE client_id = $1`, c.id) // the grants name the row (the edge, a foreign key): they go before the row does
	exec(t, pool, `DELETE FROM oauth_clients WHERE client_id = $1`, c.id)
	if _, err := m.Verify(ctx, s2(out["access_token"])); err == nil {
		t.Error("the access token of a client that was deleted from the table is still valid")
	}
	_, chal := pkce()
	if w := get(m, authz(c, chal)); w.Code != http.StatusBadRequest || w.Header().Get("Location") != "" {
		t.Errorf("the authorization endpoint knows a removed client: %d %v", w.Code, w.Header().Get("Location"))
	}
	if n := countWhere(t, pool, "identity.token", "client_id = $1 AND revoked_at IS NULL", c.id); n != 0 {
		t.Errorf("%d tokens of a removed client are live", n)
	}
	if st, body, _ := newAgent(t, m).token(url.Values{"grant_type": {"refresh_token"}, "refresh_token": {s2(out["refresh_token"])}, "client_id": {c.id}}); st != http.StatusUnauthorized {
		t.Errorf("refresh of a removed client: %d %v", st, body)
	}
}

// G1: when the kind a token would have rises above the kind of the grant (the ceiling was raised), the user is asked about the scopes consented to
// before AND the requested ones, the page lists all of them, and a refusal keeps the old kind and the old scopes: the higher kind never reaches
// a scope that was consented to only at the lower one.
func TestARaisedKindAsksAboutTheEarlierScopesToo(t *testing.T) {
	t.Parallel()
	m, pool, ask := pm(t)
	anyKindConsents(m) // a consent at the service kind
	signed(t, m, "ann@example.com", goodPassword, true)
	c := newClient(t, pool, func(o *cOpts) { o.ceiling = "service" })
	ctx := context.Background()
	out := issued(t, m, c, "ann@example.com", "scope", "notes:read notes:write")
	if p, _ := m.Verify(ctx, s2(out["access_token"])); p.Kind != z0.KindService || len(p.Scopes) != 2 {
		t.Fatalf("the first token: %v %v", p.Kind, p.Scopes)
	}
	exec(t, pool, `UPDATE oauth_clients SET kind_ceiling = 'agent' WHERE client_id = $1`, c.id)
	a := newAgent(t, m)
	v, chal := pkce()
	start := func() string { // a request for notes:read alone: the page, not yet answered
		t.Helper()
		w := a.do("GET", authz(c, chal, "scope", "notes:read"), nil)
		id := reqID(w)
		if strings.HasPrefix(w.Header().Get("Location"), "/login") {
			w = a.login(id, "ann@example.com", goodPassword)
		}
		if !strings.HasPrefix(w.Header().Get("Location"), "/consent") {
			t.Fatalf("a raised ceiling was not asked again: %d %v", w.Code, w.Header().Get("Location"))
		}
		page := a.do("GET", w.Header().Get("Location"), nil)
		if !strings.Contains(page.Body.String(), "notes:read") || !strings.Contains(page.Body.String(), "notes:write") {
			t.Errorf("the page does not list the earlier scope too: %s", page.Body.String())
		}
		return id
	}
	grantNow := func() (kind, scopes string) {
		t.Helper()
		if err := pool.QueryRow(ctx, `SELECT consent_kind, scopes FROM oauth_grants WHERE client_id = $1 AND revoked_at IS NULL`, c.id).Scan(&kind, &scopes); err != nil {
			t.Fatal(err)
		}
		return kind, scopes
	}
	id := start() // a refusal keeps the grant as it was
	a.do("POST", "/consent", url.Values{"request": {id}, "csrf": {a.cookies[cookieCSRF]}, "decision": {"deny"}})
	if k, s := grantNow(); k != "service" || s != "notes:read notes:write" {
		t.Errorf("a refusal changed the grant: %s %q", k, s)
	}
	id = start() // an approval is asked, and given, for both scopes
	w := a.do("POST", "/consent", a.consentForm(id, "approve"))
	if got := ask.last.Load(); got != "notes:read notes:write" {
		t.Errorf("the policy was asked about %q", got)
	}
	u, _ := url.Parse(w.Header().Get("Location"))
	_, tok, _ := a.token(exchange(u.Query().Get("code"), v, c))
	if p, _ := m.Verify(ctx, s2(tok["access_token"])); p.Kind != z0.KindAgent || len(p.Scopes) != 1 {
		t.Errorf("the token of the approved request: %v %v", p.Kind, p.Scopes)
	}
	if k, s := grantNow(); k != "agent" || s != "notes:read notes:write" {
		t.Errorf("the grant after the approval: %s %q", k, s)
	}
	// both scopes were consented to at the agent kind, so a request for the other one needs no question
	asked := ask.n.Load()
	v2, chal2 := pkce()
	code, _ := a.code(c, "ann@example.com", chal2, "scope", "notes:write")
	_, tok, _ = a.token(exchange(code, v2, c))
	if p, _ := m.Verify(ctx, s2(tok["access_token"])); p.Kind != z0.KindAgent || ask.n.Load() != asked {
		t.Errorf("notes:write after the approval: %v, %d questions", p.Kind, ask.n.Load()-asked)
	}
}

// R2-2, G2: a token never has a kind higher than the one the grant was last consented at, at the code and at the refresh: a user who consented
// again at a lower kind (a ceiling that was lowered) is not served the higher kind when the owner raises the ceiling back, by a code or a
// refresh token of before.
func TestAKindConsentedAtLaterBoundsTheCodeAndTheRefresh(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	anyKindConsents(m) // consents at the agent and service kinds
	signed(t, m, "ann@example.com", goodPassword, true)
	ctx := context.Background()
	ceiling := func(c cfx, k string) {
		exec(t, pool, `UPDATE oauth_clients SET kind_ceiling = $2 WHERE client_id = $1`, c.id, k)
	}
	// the user consents again, at the lowered ceiling, for a scope the grant did not hold (so the consent page is shown, and it rewrites the kind)
	again := func(a *agent, c cfx) {
		t.Helper()
		ceiling(c, "service")
		_, chal := pkce()
		if code, w := a.code(c, "ann@example.com", chal, "scope", "notes:write"); code == "" {
			t.Fatalf("the second consent: %d %v", w.Code, w.Header().Get("Location"))
		}
		if got := countWhere(t, pool, "oauth_grants", "client_id = $1 AND consent_kind = 'service' AND revoked_at IS NULL", c.id); got != 1 {
			t.Fatalf("the grant was not consented again at the lower kind: %d", got)
		}
		ceiling(c, "agent")
	}
	// (a) a refresh token of before
	c := newClient(t, pool, func(o *cOpts) { o.ceiling = "agent" })
	out := issued(t, m, c, "ann@example.com", "scope", "notes:read offline_access")
	if p, _ := m.Verify(ctx, s2(out["access_token"])); p.Kind != z0.KindAgent {
		t.Fatalf("the first token: %v", p.Kind)
	}
	a := newAgent(t, m)
	again(a, c)
	st, body, _ := a.token(url.Values{"grant_type": {"refresh_token"}, "refresh_token": {s2(out["refresh_token"])}, "client_id": {c.id}})
	if st != 200 {
		t.Fatalf("the refresh: %d %v", st, body)
	}
	if p, _ := m.Verify(ctx, s2(body["access_token"])); p.Kind != z0.KindService {
		t.Errorf("a refresh token of before got %v after a consent at the lower kind", p.Kind)
	}
	// (b) a code of before, redeemed after
	c = newClient(t, pool, func(o *cOpts) { o.ceiling = "agent" })
	b := newAgent(t, m)
	v, chal := pkce()
	code, _ := b.code(c, "ann@example.com", chal, "scope", "notes:read")
	if code == "" {
		t.Fatal("no code")
	}
	again(b, c)
	_, tok, _ := b.token(exchange(code, v, c))
	if p, _ := m.Verify(ctx, s2(tok["access_token"])); p.Kind != z0.KindService {
		t.Errorf("a code of before got %v after a consent at the lower kind", p.Kind)
	}
}

// A3: a grant remembers the kind it was consented at. A ceiling that rises asks again, and a token never has the higher kind unasked.
func TestAGrantRemembersItsKindAndARaisedCeilingAsksAgain(t *testing.T) {
	t.Parallel()
	m, pool, ask := pm(t)
	anyKindConsents(m) // a consent at the service kind
	signed(t, m, "ann@example.com", goodPassword, true)
	c := newClient(t, pool, func(o *cOpts) { o.ceiling = "service" })
	ctx := context.Background()
	out := issued(t, m, c, "ann@example.com")
	if p, _ := m.Verify(ctx, s2(out["access_token"])); p.Kind != z0.KindService {
		t.Fatalf("the first token: %v", p.Kind)
	}
	if got := countWhere(t, pool, "oauth_grants", "client_id = $1 AND consent_kind = 'service'", c.id); got != 1 {
		t.Fatalf("the grant was not stored with the kind it was consented at: %d", got)
	}
	exec(t, pool, `UPDATE oauth_clients SET kind_ceiling = 'agent' WHERE client_id = $1`, c.id)
	asked := ask.n.Load()
	a := newAgent(t, m)
	v, chal := pkce()
	code, _ := a.code(c, "ann@example.com", chal)
	if ask.n.Load() == asked {
		t.Error("a raised ceiling was served without asking again")
	}
	_, tok, _ := a.token(exchange(code, v, c))
	if p, _ := m.Verify(ctx, s2(tok["access_token"])); p.Kind != z0.KindAgent {
		t.Errorf("after consent at the higher kind: %v", p.Kind)
	}
	// a trusted client skips the page, never the question: a raised ceiling is asked again by the policy, with no page
	tc := newClient(t, pool, func(o *cOpts) { o.ceiling, o.trusted = "service", true })
	ta := newAgent(t, m)
	if code, _ := ta.code(tc, "ann@example.com", chal); code == "" {
		t.Fatal("a trusted client got no code")
	}
	exec(t, pool, `UPDATE oauth_clients SET kind_ceiling = 'agent' WHERE client_id = $1`, tc.id)
	asked = ask.n.Load()
	if loc := ta.do("GET", authz(tc, chal), nil).Header().Get("Location"); !strings.Contains(loc, "code=") || ask.n.Load() == asked {
		t.Errorf("a trusted client after the ceiling rose: %v (asked %d times)", loc, ask.n.Load()-asked)
	}
	// a ceiling raised between the question and the code: the code is not made
	exec(t, pool, `UPDATE oauth_clients SET kind_ceiling = 'service' WHERE client_id = $1`, c.id)
	if err := m.writeGrant(appCtx(m), a.bs(), client{id: c.id, ceiling: "service", scopes: []string{"notes:read"}}, []string{"notes:read"}, []string{apiRes}); err != nil {
		t.Fatal(err)
	}
	id, _ := m.storeRequest(ctx, areq{client: c.id, redirect: cb, scopes: []string{"notes:read"}, audience: []string{apiRes}, challenge: chal}, nil)
	exec(t, pool, `UPDATE oauth_clients SET kind_ceiling = 'agent' WHERE client_id = $1`, c.id)
	if _, err := m.issueCode(ctx, id, a.bs()); !errors.Is(err, errNoGrant) {
		t.Errorf("a code after the ceiling rose: %v", err)
	}
}

// RFC 6749 4.1.2, RFC 9700 4.5: a code used twice is refused and what the first use made is revoked.
func TestAReusedCodeRevokesWhatItMade_Spec_RFC6749_4_1_2_RFC9700_4_5(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	signed(t, m, "ann@example.com", goodPassword, true)
	c := newClient(t, pool, nil)
	a := newAgent(t, m)
	v, chal := pkce()
	code, _ := a.code(c, "ann@example.com", chal, "scope", "notes:read offline_access")
	st, out, _ := a.token(exchange(code, v, c))
	if st != 200 {
		t.Fatalf("the first use: %d %v", st, out)
	}
	if st, again, _ := a.token(exchange(code, v, c)); st != http.StatusBadRequest || again["error"] != "invalid_grant" {
		t.Errorf("the second use: %d %v", st, again)
	}
	if _, err := m.Verify(context.Background(), s2(out["access_token"])); err == nil {
		t.Error("the access token of a reused code is still valid")
	}
	if st, body, _ := a.token(url.Values{"grant_type": {"refresh_token"}, "refresh_token": {s2(out["refresh_token"])}, "client_id": {c.id}}); st != http.StatusBadRequest {
		t.Errorf("the refresh token of a reused code: %d %v", st, body)
	}
}

// MCP authorization (C6), RFC 8707: a consent is per resource; a trusted client skips the page, never the question, for each new resource.
func TestAGrantForTheAPIDoesNotCoverTheMCPResource_Spec_RFC8707(t *testing.T) {
	t.Parallel()
	m, pool, ask := pm(t)
	signed(t, m, "ann@example.com", goodPassword, true)
	c := newClient(t, pool, func(o *cOpts) { o.trusted = true })
	a := newAgent(t, m)
	_, chal := pkce()
	if code, _ := a.code(c, "ann@example.com", chal); code == "" {
		t.Fatal("no code for the API")
	}
	asked := ask.n.Load()
	loc := a.do("GET", authz(c, chal, "resource", apiRes+"/mcp"), nil).Header().Get("Location")
	if !strings.Contains(loc, "code=") || ask.n.Load() == asked {
		t.Errorf("the MCP resource was served on the grant of the API: %v (asked %d times)", loc, ask.n.Load()-asked)
	}
}
