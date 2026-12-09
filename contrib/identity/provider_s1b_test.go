// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0"
)

// The consent page is skipped by nobody whose identity the provider cannot know: a public client on a loopback or a private-use address is
// asked every time (RFC 8252 8.6), a covering grant of an https client is reused, and a grant is per resource (MCP authorization, C6).
func TestConsentIsReusedOnlyForAClientWhoseIdentityIsProven_AndPerResource_Spec_RFC8252_8_6(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	signed(t, m, "ann@example.com", goodPassword, true)
	loop, private := "http://127.0.0.1/cb", "com.example.app:/cb"
	for name, tc := range map[string]struct {
		redirects []string
		redirect  string // sent by the client
		reused    bool
	}{
		"https, public":           {[]string{cb}, cb, true},
		"loopback, any port":      {[]string{loop}, "http://127.0.0.1:49152/cb", false},
		"loopback, the same port": {[]string{loop}, loop, false},
		"private-use scheme":      {[]string{private}, private, false},
	} {
		c := newClient(t, pool, func(o *cOpts) { o.redirects = tc.redirects })
		a := newAgent(t, m)
		_, chal := pkce()
		code, w := a.code(c, "ann@example.com", chal, "redirect_uri", tc.redirect)
		if code == "" {
			t.Fatalf("%s: no code: %d %v", name, w.Code, w.Header())
		}
		w = a.do("GET", authz(c, chal, "redirect_uri", tc.redirect), nil)
		if asked := strings.HasPrefix(w.Header().Get("Location"), "/consent"); asked == tc.reused {
			t.Errorf("%s: the second request asked=%v, want %v (%d %s)", name, asked, !tc.reused, w.Code, w.Header().Get("Location"))
		}
		if !tc.reused {
			continue
		}
		// per resource: the grant is for the API, the request is for /mcp
		w = a.do("GET", authz(c, chal, "resource", apiRes), nil)
		if !strings.HasPrefix(w.Header().Get("Location"), "https://app.example.com/cb?code=") {
			t.Errorf("%s: the same resource was asked again: %s", name, w.Header().Get("Location"))
		}
		w = a.do("GET", authz(c, chal, "resource", m.cfg.Resource+"/mcp"), nil)
		if !strings.HasPrefix(w.Header().Get("Location"), "/consent") {
			t.Errorf("%s: another resource reused the consent: %s", name, w.Header().Get("Location"))
		}
	}
	// a loopback redirect on another port still must be the registered host and path
	c := newClient(t, pool, func(o *cOpts) { o.redirects = []string{loop} })
	_, chal := pkce()
	for _, bad := range []string{"http://127.0.0.1:1/other", "http://localhost:1/cb", "https://127.0.0.1:1/cb"} {
		if w := newAgent(t, m).do("GET", authz(c, chal, "redirect_uri", bad), nil); w.Code != 400 {
			t.Errorf("redirect %s: %d", bad, w.Code)
		}
	}
}

// A refresh token comes only with offline_access, which the client may ask and the user consented to (RFC 9700 4.14.2, OIDC Core 11).
func TestARefreshTokenComesOnlyWithOfflineAccessAndTheConsentToIt_Spec_RFC9700_4_14_2(t *testing.T) {
	t.Parallel()
	m, pool, asker := pm(t)
	signed(t, m, "ann@example.com", goodPassword, true)
	c := newClient(t, pool, nil)
	out := issued(t, m, c, "ann@example.com", "scope", "notes:read")
	if _, has := out["refresh_token"]; has || out["access_token"] == nil {
		t.Errorf("no offline_access, yet: %v", out)
	}
	if n := countWhere(t, pool, "identity.token", "kind = 'refresh' AND client_id = $1", c.id); n != 0 {
		t.Errorf("%d refresh rows without offline_access", n)
	}
	// the earlier consent was for notes:read: offline_access is a new question
	a := newAgent(t, m)
	v, chal := pkce()
	before := asker.n.Load()
	code, _ := a.code(c, "ann@example.com", chal, "scope", "notes:read offline_access")
	if code == "" || asker.n.Load() == before {
		t.Fatalf("offline_access was not asked: %q, asked %d times", code, asker.n.Load()-before)
	}
	st, out, _ := a.token(exchange(code, v, c))
	rt, _ := out["refresh_token"].(string)
	if st != 200 || rt == "" || !strings.Contains(s2(out["scope"]), "offline_access") {
		t.Fatalf("with offline_access: %d %v", st, out)
	}
	st, out2, _ := a.token(url.Values{"grant_type": {"refresh_token"}, "refresh_token": {rt}, "client_id": {c.id}})
	if st != 200 || s2(out2["refresh_token"]) == "" {
		t.Errorf("the refresh: %d %v", st, out2)
	}
	// a client that is not allowed offline_access never gets one, whatever it asks
	plain := newClient(t, pool, func(o *cOpts) { o.scopes = "notes:read" })
	out = issued(t, m, plain, "ann@example.com", "scope", "notes:read offline_access")
	if _, has := out["refresh_token"]; has {
		t.Errorf("a client not allowed offline_access got a refresh token: %v", out)
	}
}

// The tokens of a public client (no secret, so no proof of who holds them) live shorter than a confidential client's (OAuth 2.1 2.4).
func TestPublicClientTokensLiveShorter_Spec_OAuth2_1_2_4(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	signed(t, m, "ann@example.com", goodPassword, true)
	lives := func(c cfx, extra url.Values) (access float64, refresh float64) {
		a := newAgent(t, m)
		v, chal := pkce()
		code, _ := a.code(c, "ann@example.com", chal, "scope", "notes:read offline_access")
		f := exchange(code, v, c)
		for k := range extra {
			f.Set(k, extra.Get(k))
		}
		st, out, _ := a.token(f)
		if st != 200 {
			t.Fatalf("token: %d %v", st, out)
		}
		if err := pool.QueryRow(context.Background(), `SELECT extract(epoch FROM expires_at - now()) FROM identity.token WHERE kind = 'refresh' AND client_id = $1 ORDER BY expires_at DESC LIMIT 1`, c.id).Scan(&refresh); err != nil {
			t.Fatal(err)
		}
		access, _ = out["expires_in"].(float64)
		return access, refresh
	}
	pa, pr := lives(newClient(t, pool, nil), nil)
	secret := strings.Repeat("s", 32)
	ca, cr := lives(newClient(t, pool, func(o *cOpts) { o.method, o.secret = authPost, secret }), url.Values{"client_secret": {secret}})
	if pa != 300 || pr > 7*24*3600 || ca <= pa || cr <= pr {
		t.Errorf("public: access %v refresh %v; confidential: access %v refresh %v", pa, pr, ca, cr)
	}
}

// An empty parameter is a missing one (RFC 6749 3.2), and a missing grant_type, code or refresh_token is invalid_request.
func TestAnEmptyParameterAtTheTokenEndpointIsInvalidRequest_Spec_RFC6749_3_2(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	c := newClient(t, pool, nil)
	for name, f := range map[string]url.Values{
		"grant_type empty":      {"grant_type": {""}, "client_id": {c.id}},
		"grant_type missing":    {"client_id": {c.id}},
		"refresh_token empty":   {"grant_type": {"refresh_token"}, "refresh_token": {""}, "client_id": {c.id}},
		"refresh_token missing": {"grant_type": {"refresh_token"}, "client_id": {c.id}},
		"code empty":            {"grant_type": {"authorization_code"}, "code": {""}, "redirect_uri": {cb}, "code_verifier": {strings.Repeat("a", 43)}, "client_id": {c.id}},
		"redirect_uri empty":    {"grant_type": {"authorization_code"}, "code": {"z0ac_x"}, "redirect_uri": {""}, "code_verifier": {strings.Repeat("a", 43)}, "client_id": {c.id}},
		"code_verifier empty":   {"grant_type": {"authorization_code"}, "code": {"z0ac_x"}, "redirect_uri": {cb}, "code_verifier": {""}, "client_id": {c.id}},
	} {
		if st, out, w := newAgent(t, m).token(f); st != 400 || out["error"] != "invalid_request" || w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("Pragma") != "no-cache" {
			t.Errorf("%s: %d %v", name, st, out)
		}
	}
	if st, out, _ := newAgent(t, m).token(url.Values{"grant_type": {"password"}, "client_id": {c.id}}); st != 400 || out["error"] != "unsupported_grant_type" {
		t.Errorf("a named grant type this server has not: %d %v", st, out)
	}
}

// /authorize, /login and /consent answer no Access-Control-* header, for a request with an Origin or a preflight: a page for a browser, never an API
// for another origin's script. After a POST the redirect is 303, never 307 (it would send the password on), and a wrong password is a page.
func TestTheBrowserRoutesSendNoCORSHeaderAnd303AfterAPost(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	signed(t, m, "ann@example.com", goodPassword, true)
	c := newClient(t, pool, nil)
	a := newAgent(t, m)
	_, chal := pkce()
	noCORS := func(what string, w interface{ Header() http.Header }) {
		t.Helper()
		for k := range w.Header() {
			if strings.HasPrefix(strings.ToLower(k), "access-control-") {
				t.Errorf("%s answered %s", what, k)
			}
		}
	}
	const evil = "https://evil.example"
	w := a.do("GET", authz(c, chal), nil, "Origin", evil)
	noCORS("authorize", w)
	id := reqID(w)
	for _, p := range []string{"/authorize", "/login", "/consent"} {
		req := httptest.NewRequest("OPTIONS", p, nil)
		req.Header.Set("Origin", evil)
		req.Header.Set("Access-Control-Request-Method", "POST")
		pw := httptest.NewRecorder()
		m.Public().ServeHTTP(pw, req)
		noCORS("preflight "+p, pw)
	}
	noCORS("login page", a.do("GET", "/login?request="+url.QueryEscape(id), nil, "Origin", evil))
	if w = a.do("POST", "/login", url.Values{"request": {id}, "csrf": {a.cookies[cookieCSRF]}, "username": {"ann@example.com"}, "password": {"wrong password here"}}); w.Code != 401 || w.Header().Get("Location") != "" {
		t.Errorf("a wrong password: %d %s", w.Code, w.Header().Get("Location"))
	}
	w = a.do("POST", "/login", url.Values{"request": {id}, "csrf": {a.cookies[cookieCSRF]}, "username": {"ann@example.com"}, "password": {goodPassword}})
	noCORS("login post", w)
	if w.Code != http.StatusSeeOther || !strings.HasPrefix(w.Header().Get("Location"), "/consent") {
		t.Errorf("login: %d %s", w.Code, w.Header().Get("Location"))
	}
	if w = a.do("GET", "/consent?request="+url.QueryEscape(id), nil, "Origin", evil); w.Code != 200 {
		t.Fatalf("consent page: %d", w.Code)
	}
	noCORS("consent page", w)
	w = a.do("POST", "/consent", a.consentForm(id, "approve"))
	noCORS("consent post", w)
	if w.Code != http.StatusSeeOther || !strings.HasPrefix(w.Header().Get("Location"), cb+"?code=") {
		t.Errorf("consent: %d %s", w.Code, w.Header().Get("Location"))
	}
	// an error of /authorize carries no CORS header either: a page for a visitor, the registered address for the signed-in user of a static client
	w = a.do("GET", authz(c, chal, "response_type", "token"), nil)
	noCORS("authorize error", w)
	if w.Code != http.StatusSeeOther || errorOf(w) != "unsupported_response_type" {
		t.Errorf("authorize error: %d %s", w.Code, w.Header().Get("Location"))
	}
	w = newAgent(t, m).do("GET", authz(c, chal, "response_type", "token"), nil)
	noCORS("authorize error page", w)
	if w.Code != http.StatusBadRequest || w.Header().Get("Location") != "" {
		t.Errorf("authorize error page: %d %s", w.Code, w.Header().Get("Location"))
	}
}

// A redirect address of a native app: a private-use scheme of a reverse domain name with one slash, an http loopback address of any port; an
// address with response parameters in its query (they would collide with the answer), a javascript: scheme or a plain host is refused.
func TestRedirectAddressesOfNativeApps_Spec_RFC8252_7_OAuth2_1_2_3(t *testing.T) {
	t.Parallel()
	for _, ok := range []string{"com.example.app:/cb", "http://127.0.0.1/cb", "http://[::1]:8080/cb", "http://localhost:3000/cb", "https://app.example.com/cb?tenant=a"} {
		if err := checkRedirect(ok); err != nil {
			t.Errorf("%s refused: %v", ok, err)
		}
	}
	for _, bad := range []string{"javascript:alert(1)", "app:/cb", "com.example.app://host/cb", "com.example.app:cb", "com.example.app:///cb", "data:text/html,x", "file:///etc/passwd",
		"https://app.example.com/cb?code=x", "https://app.example.com/cb?state=a", "https://app.example.com/cb?error=x", "com.example.app:/cb?access_token=1",
		"http://evil.example/cb", "http://127.0.0.1/cb#f", "https://u:p@app.example.com/cb", "https://app.example.com/cb d"} {
		if err := checkRedirect(bad); err == nil {
			t.Errorf("%s accepted", bad)
		}
	}
	reg := []string{"http://127.0.0.1/cb", "https://app.example.com/cb", "com.example.app:/cb"}
	for got, want := range map[string]bool{"http://127.0.0.1/cb": true, "http://127.0.0.1:49152/cb": true, "http://127.0.0.1:49152/cb?x=1": false, "http://127.0.0.1:1/other": false,
		"http://localhost:1/cb": false, "https://127.0.0.1:1/cb": false, "https://app.example.com:444/cb": false, "https://app.example.com/cb": true, "com.example.app:/cb": true,
		"com.example.app:/cb2": false} {
		if redirectMatch(reg, got) != want {
			t.Errorf("redirectMatch(%s) = %v", got, !want)
		}
	}
}

// A secret is never a registrant's choice: the API makes public clients, a confidential client is the operator's (z0identity client add --confidential).
func TestAClientSecretIsNeverChosenByARegistrant_Spec_RFC6749_2_3_1_10_10(t *testing.T) {
	t.Parallel()
	hook := OAuthClient{}.Hook()
	run := func(op z0.Op, old map[string]any, secret any, method string) error {
		rec := map[string]any{"name": "n", "redirect_uris": []any{cb}, "token_endpoint_auth_method": method, "secret": secret, "kind_ceiling": "agent", "trusted": false, "pkce_required": true}
		return hook(context.Background(), z0.Request{Op: op, Kind: z0.KindPerson, Actor: "u", Old: old}, rec)
	}
	digest := secretDigestP + hex.EncodeToString(digestOf("a"))
	for name, secret := range map[string]string{"short": "s", "long": strings.Repeat("s", 64), "a digest of a chosen value": digest} {
		var fe z0.FieldError
		if err := run(z0.OpCreate, nil, secret, authBasic); !errors.As(err, &fe) || fe.Code != "operator_only" {
			t.Errorf("%s: %v", name, err)
		}
	}
	var fe z0.FieldError
	if err := run(z0.OpCreate, nil, nil, authBasic); !errors.As(err, &fe) || fe.Field != "/token_endpoint_auth_method" {
		t.Errorf("a confidential client through the API: %v", err)
	}
	if err := run(z0.OpCreate, nil, nil, authNone); err != nil {
		t.Errorf("a public client: %v", err)
	}
	// a client the operator made keeps its secret and its method through a change of something else, and neither can be replaced through the API
	old := map[string]any{"secret": digest, "token_endpoint_auth_method": authBasic, "kind_ceiling": "agent", "trusted": false, "pkce_required": true, "client_id": nil, "owner": nil}
	if err := run(z0.OpUpdate, old, digest, authBasic); err != nil {
		t.Errorf("an unchanged secret: %v", err)
	}
	if err := run(z0.OpUpdate, old, strings.Repeat("x", 40), authBasic); !errors.As(err, &fe) || fe.Code != "operator_only" {
		t.Errorf("a replaced secret: %v", err)
	}
}

// RFC 6749 5.1: a successful answer of /token is JSON with access_token, token_type, expires_in, and the headers Cache-Control no-store and
// Pragma no-cache, for the code grant and the refresh grant alike.
func TestASuccessfulTokenAnswerIsNotCached_Spec_RFC6749_5_1(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	signed(t, m, "ann@example.com", goodPassword, true)
	c := newClient(t, pool, nil)
	a := newAgent(t, m)
	v, chal := pkce()
	code, _ := a.code(c, "ann@example.com", chal, "scope", "notes:read offline_access")
	st, out, w := a.token(exchange(code, v, c))
	check := func(what string, st int, out map[string]any, w *httptest.ResponseRecorder) {
		t.Helper()
		h := w.Header()
		if st != 200 || h.Get("Cache-Control") != "no-store" || h.Get("Pragma") != "no-cache" || !strings.HasPrefix(h.Get("Content-Type"), "application/json") ||
			!strings.EqualFold(s2(out["token_type"]), "bearer") || out["access_token"] == nil || out["expires_in"] == nil {
			t.Errorf("%s: %d %v %v", what, st, h, out)
		}
	}
	check("code grant", st, out, w)
	st, out, w = a.token(url.Values{"grant_type": {"refresh_token"}, "refresh_token": {s2(out["refresh_token"])}, "client_id": {c.id}})
	check("refresh grant", st, out, w)
}
