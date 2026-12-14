// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

const (
	spa     = "https://spa.example.com"
	foreign = "https://evil.example"
)

// browser sends what a browser sends for a script of origin, through the whole app (the Host and Origin check, WithAuth, the module).
func browser(h http.Handler, method, target, origin string, form url.Values, hdr ...string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, strings.NewReader(form.Encode()))
	req.Host = "localhost"
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if origin != "" {
		req.Header.Set("Origin", origin)
		req.Header.Set("Sec-Fetch-Site", "cross-site")
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

func preflightFor(h http.Handler, path, origin, method, headers string) *httptest.ResponseRecorder {
	return browser(h, "OPTIONS", path, origin, nil, "Access-Control-Request-Method", method, "Access-Control-Request-Headers", headers)
}

// coreHeaders says w carries core's Allow-Headers: the headers z0 reads, MCP-Protocol-Version among them, and nothing a preflight asked for.
func coreHeaders(w *httptest.ResponseRecorder) bool {
	h := w.Header().Get("Access-Control-Allow-Headers")
	return strings.HasPrefix(h, "Authorization, Content-Type") && strings.Contains(h, "MCP-Protocol-Version") && strings.Contains(h, "If-None-Match") && !strings.Contains(strings.ToLower(h), "x-requested-with")
}

func corsHeaders(w *httptest.ResponseRecorder) (names []string) {
	for k := range w.Header() {
		if strings.HasPrefix(k, "Access-Control-") {
			names = append(names, k)
		}
	}
	return names
}

// spaClient is a public client whose redirect addresses are a web page (cb), another written with capitals and the default port, a native
// scheme and a loopback port.
func spaClient(o *cOpts) {
	o.redirects = []string{cb, "https://SPA.Example.com:443/app", "com.example.app:/cb", "http://localhost:5173/cb"}
	o.scopes = "openid email notes:read offline_access"
}

// OIDC Discovery 3 (SHOULD CORS at jwks): the discovery documents and the keys are public, a script of any origin reads them.
func TestCORSOfTheDiscoveryDocumentsAndTheKeys_Spec_OIDC_Disc_3_16(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	h := userinfoApp(t, m, pool)
	for _, p := range m.providerPaths() {
		for what, w := range map[string]*httptest.ResponseRecorder{"GET": browser(h, "GET", p, foreign, nil), "preflight": preflightFor(h, p, foreign, "GET", "mcp-protocol-version, if-none-match")} { // the JWKS answers a conditional GET
			if w.Code >= 300 || w.Header().Get("Access-Control-Allow-Origin") != "*" || w.Header().Get("Access-Control-Allow-Credentials") != "" {
				t.Errorf("%s %s: %d %v", what, p, w.Code, w.Header())
			}
			if what == "preflight" && (w.Code != 204 || !coreHeaders(w) || w.Header().Get("Access-Control-Allow-Methods") != "GET") { // core's answer: the one list of request headers z0 reads
				t.Errorf("preflight %s: %d %v", p, w.Code, w.Header())
			}
		}
	}
}

// OAuth 2.1 3.2: /token and /revoke take a script of another origin only for a client that registered a redirect address at exactly that
// origin; a refused request does nothing (the code is not spent, the token not rotated, no failure counted). Never with credentials.
func TestCORSOfTokenAndRevokeIsTheClientsOwnOrigins_Spec_OAuth21_3_2(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	signed(t, m, "ann@example.com", goodPassword, true)
	h := userinfoApp(t, m, pool)
	c := newClient(t, pool, spaClient)
	newClient(t, pool, func(o *cOpts) { o.redirects = []string{"https://other.example/cb"} })
	secret := newClient(t, pool, func(o *cOpts) { o.method, o.secret = authPost, "s3cret-of-the-client-000000" })
	for _, p := range []string{"/token", "/revoke"} {
		w := preflightFor(h, p, foreign, "POST", "x-requested-with")                                                                                                                                                          // names no client: every origin may send
		if w.Code != 204 || w.Header().Get("Access-Control-Allow-Origin") != "*" || w.Header().Get("Access-Control-Allow-Methods") != "POST" || !coreHeaders(w) || w.Header().Get("Access-Control-Allow-Credentials") != "" { // core's answer: the headers z0 reads, never credentials
			t.Errorf("preflight %s: %d %v", p, w.Code, w.Header())
		}
	}
	v, chal := pkce()
	code, _ := newAgent(t, m).code(c, "ann@example.com", chal, "scope", "notes:read offline_access")
	refused := func(what, path, origin string, f url.Values, hdr ...string) {
		t.Helper()
		if w := browser(h, "POST", path, origin, f, hdr...); w.Code != 400 || len(corsHeaders(w)) != 0 || jsonOf(t, w)["error"] != "invalid_request" { // RFC 6749 5.2
			t.Errorf("%s: %d %v %s", what, w.Code, w.Header(), w.Body)
		}
	}
	for what, origin := range map[string]string{"a stranger": foreign, "another client's origin": "https://other.example", "an opaque origin": "null", "another port": "http://localhost:5174", "another scheme": "http://app.example.com", "a suffix": spa + ".evil.example"} {
		refused(what, "/token", origin, exchange(code, v, c))
	}
	refused("no client named", "/token", spa, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {"x"}})
	refused("an unknown client", "/token", spa, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {"x"}, "client_id": {"nobody"}})
	throttles := countWhere(t, pool, "identity.attempt", "true")
	refused("a wrong secret from a stranger", "/token", foreign, url.Values{"grant_type": {"x"}, "client_id": {secret.id}, "client_secret": {"wrong"}})
	if n := countWhere(t, pool, "identity.attempt", "true"); n != throttles {
		t.Errorf("a refused origin wrote %d throttle rows", n-throttles)
	}
	allowed := func(what, origin string, w *httptest.ResponseRecorder, status int) {
		t.Helper()
		if w.Code != status || w.Header().Get("Access-Control-Allow-Origin") != origin || w.Header().Get("Access-Control-Allow-Credentials") != "" || w.Header().Get("Vary") != "Origin" {
			t.Fatalf("%s: %d %v %s", what, w.Code, w.Header(), w.Body)
		}
	}
	app := "https://app.example.com"
	w := browser(h, "POST", "/token", app, exchange(code, v, c)) // the refusals above spent nothing
	allowed("the code", app, w, 200)
	ref := jsonOf(t, w)["refresh_token"].(string)
	refresh := url.Values{"grant_type": {"refresh_token"}, "refresh_token": {ref}, "client_id": {c.id}}
	refused("a refresh by a stranger", "/token", foreign, refresh)
	// a Basic header that names another client than the form is no way around the origin: authentication refuses the two (the module
	// served alone: z0 itself passes no Authorization header to a public route)
	if code, _, w := newAgent(t, m).token(refresh, "Origin", spa, "Sec-Fetch-Site", "cross-site", "Authorization", "Basic eDp5"); code != 400 {
		t.Errorf("a Basic header of another client: %d %s", code, w.Body)
	}
	w = browser(h, "POST", "/token", spa, refresh) // the address with capitals and :443
	allowed("the refresh", spa, w, 200)
	ref = jsonOf(t, w)["refresh_token"].(string)
	allowed("an error a script reads", "http://localhost:5173", browser(h, "POST", "/token", "http://localhost:5173", url.Values{"grant_type": {"refresh_token"}, "refresh_token": {"gone"}, "client_id": {c.id}}), 400)
	revoke := url.Values{"token": {ref}, "client_id": {c.id}}
	refused("a revocation by a stranger", "/revoke", foreign, revoke)
	refused("a revocation of a login's token", "/revoke", spa, url.Values{"token": {ref}})
	w = browser(h, "POST", "/token", spa, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {ref}, "client_id": {c.id}})
	allowed("the token a stranger could not revoke", spa, w, 200)
	ref = jsonOf(t, w)["refresh_token"].(string)
	allowed("the revocation", spa, browser(h, "POST", "/revoke", spa, url.Values{"token": {ref}, "client_id": {c.id}}), 200)
	if w := browser(h, "POST", "/token", spa, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {ref}, "client_id": {c.id}}); w.Code != 400 {
		t.Errorf("a revoked token: %d", w.Code)
	}
}

// OIDC Core 5.3 (SHOULD CORS): /userinfo is read by a script at a redirect origin of the client the token was issued to.
func TestCORSOfUserinfoIsTheClientsOwnOrigins_Spec_OIDC_Core_5_3_4(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	signed(t, m, "ann@example.com", goodPassword, true)
	h := userinfoApp(t, m, pool)
	c := newClient(t, pool, spaClient)
	token := func(scope string) string {
		v, chal := pkce()
		a := newAgent(t, m)
		code, _ := a.code(c, "ann@example.com", chal, "scope", scope)
		_, out, _ := a.token(exchange(code, v, c))
		return "Bearer " + out["access_token"].(string)
	}
	w := preflightFor(h, "/userinfo", foreign, "GET", "authorization")
	if w.Code != 204 || w.Header().Get("Access-Control-Allow-Origin") != "*" || w.Header().Get("Access-Control-Allow-Methods") != "GET" || !strings.HasPrefix(w.Header().Get("Access-Control-Allow-Headers"), "Authorization") {
		t.Fatalf("preflight: %d %v %s", w.Code, w.Header(), w.Body)
	}
	if w := browser(h, "OPTIONS", "/userinfo", spa, nil); w.Code != 401 { // an OPTIONS that is no preflight is a request like another
		t.Errorf("OPTIONS: %d", w.Code)
	}
	tok := token("openid email")
	if w := browser(h, "OPTIONS", "/userinfo", spa, nil, "Authorization", tok); w.Code != 405 || w.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Errorf("OPTIONS with a token: %d %v", w.Code, w.Header())
	}
	for _, method := range []string{"GET", "POST"} {
		w = browser(h, method, "/userinfo", spa, nil, "Authorization", tok)
		if w.Code != 200 || w.Header().Get("Access-Control-Allow-Origin") != spa || w.Header().Get("Access-Control-Allow-Credentials") != "" {
			t.Errorf("%s: %d %v %s", method, w.Code, w.Header(), w.Body)
		}
	}
	if w = browser(h, "GET", "/userinfo", foreign, nil, "Authorization", tok); len(corsHeaders(w)) != 0 { // the handler's answer: its own origins only
		t.Errorf("a stranger reads: %v", w.Header())
	}
	// no scope openid: core refuses it at the route's scope (Verify gives routes:userinfo to a token that holds openid) before the handler,
	// and the 403 carries core's any-origin header (G3 ruling: a core refusal at a CrossOrigin route), so the script of the client reads it
	if w = browser(h, "GET", "/userinfo", spa, nil, "Authorization", token("notes:read")); w.Code != 403 || !strings.Contains(w.Header().Get("WWW-Authenticate"), `scope="routes:userinfo"`) || w.Header().Get("Access-Control-Allow-Origin") != "*" {
		t.Errorf("no scope openid: %d %v", w.Code, w.Header())
	}
	if w = browser(h, "GET", "/userinfo", spa, nil); w.Code != 401 || w.Header().Get("Access-Control-Allow-Origin") != "*" { // no token names no client
		t.Errorf("no token: %d %v", w.Code, w.Header())
	}
}

// RFC 9700 2.6: nothing else answers CORS, and nothing else takes a write of another origin.
func TestNoCORSOnRegistrationThePagesAndTheLoginRoutes_Spec_RFC9700_2_6(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	m.reg.dcr.Default = true
	h := userinfoApp(t, m, pool)
	for _, p := range []string{"/register", "/authorize", "/login", "/consent", "/logout", "/end_session", "/account", "/account/revoke", "/account/end", "/auth/token", "/auth/revoke", "/auth/signup", "/auth/login", "/auth/otp", "/api_keys", "/sessions"} {
		crossed := p == "/end_session" || p == "/authorize" // in the cross-origin set: core answers its preflight (any origin, no credentials)
		for what, w := range map[string]*httptest.ResponseRecorder{"preflight": preflightFor(h, p, spa, "POST", "content-type"), "GET": browser(h, "GET", p, spa, nil)} {
			if what == "preflight" && crossed {
				if w.Code != 204 || w.Header().Get("Access-Control-Allow-Origin") != "*" || w.Header().Get("Access-Control-Allow-Methods") != "POST" || w.Header().Get("Access-Control-Allow-Credentials") != "" {
					t.Errorf("preflight %s: %d %v", p, w.Code, w.Header())
				}
				continue
			}
			if n := corsHeaders(w); len(n) != 0 {
				t.Errorf("%s %s: %v", what, p, n)
			}
		}
		if crossed { // a relying party or a client posts it from its own site: a 303 to its own GET, no cookie read, no CORS header
			if w := browser(h, "POST", p, spa, url.Values{"a": {"b"}}); w.Code != 303 || len(corsHeaders(w)) != 0 {
				t.Errorf("POST %s of another origin: %d %s", p, w.Code, w.Body)
			}
			continue
		}
		if w := browser(h, "POST", p, spa, url.Values{"a": {"b"}}); w.Code != 403 || len(corsHeaders(w)) != 0 {
			t.Errorf("POST %s of another origin: %d %s", p, w.Code, w.Body)
		}
	}
	if n := countWhere(t, pool, "oauth_clients", "true"); n != 0 {
		t.Errorf("%d clients registered", n)
	}
}

// CORS is no security boundary: a program sends no Origin, or any it likes, and gets nothing it has no proof for. A browser's cookie is no
// proof at an endpoint a script of another origin may call.
func TestNoEndpointReliesOnCORS(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	signed(t, m, "ann@example.com", goodPassword, true)
	h := userinfoApp(t, m, pool)
	c := newClient(t, pool, spaClient)
	a := newAgent(t, m)
	_, chal := pkce()
	code, _ := a.code(c, "ann@example.com", chal, "scope", "openid")
	other, _ := pkce()
	for _, origin := range []string{"", spa} {
		if w := browser(h, "POST", "/token", origin, exchange(code, other, c)); w.Code != 400 {
			t.Errorf("a wrong verifier, origin %q: %d %s", origin, w.Code, w.Body)
		}
	}
	var cookies []string
	for k, v := range a.cookies {
		cookies = append(cookies, k+"="+v)
	}
	for _, origin := range []string{"", spa} {
		if w := browser(h, "GET", "/userinfo", origin, nil, "Cookie", strings.Join(cookies, "; ")); w.Code != 401 {
			t.Errorf("userinfo with the browser session, origin %q: %d", origin, w.Code)
		}
		if w := browser(h, "POST", "/token", origin, url.Values{"grant_type": {"authorization_code"}, "client_id": {c.id}}, "Cookie", strings.Join(cookies, "; ")); w.Code != 400 {
			t.Errorf("a token for the browser session, origin %q: %d %s", origin, w.Code, w.Body)
		}
	}
}

// A browser client may be known by its metadata document: its origins are those of the document the server holds (it was fetched at
// /authorize), and a script of an origin that document does not name, or of a client not held, fetches nothing and writes nothing.
func TestCORSOfAClientKnownByItsDocument(t *testing.T) {
	t.Parallel()
	r, _ := newDocRig(t, true)
	h := userinfoApp(t, r.m, r.pool)
	f := url.Values{"grant_type": {"refresh_token"}, "refresh_token": {"gone"}, "client_id": {r.id}}
	refused := func(what, origin string) {
		t.Helper()
		hits, rows, held := r.hits.Load(), countWhere(t, r.pool, "identity.attempt", "true"), r.cached(t)
		w := browser(h, "POST", "/token", origin, f)
		if w.Code != 400 || len(corsHeaders(w)) != 0 || jsonOf(t, w)["error"] != "invalid_request" {
			t.Errorf("%s: %d %v %s", what, w.Code, w.Header(), w.Body)
		}
		if n, rows2 := r.hits.Load()-hits, countWhere(t, r.pool, "identity.attempt", "true")-rows; n != 0 || rows2 != 0 || r.cached(t) != held {
			t.Errorf("%s: %d fetches, %d throttle rows, %d documents", what, n, rows2, r.cached(t)-held)
		}
	}
	refused("a document not held, a stranger", foreign)
	refused("a document not held, its own origin", "https://app.example.com")
	if err := r.m.refreshClient(appCtx(r.m), httptest.NewRequest("GET", "/authorize", nil), r.id); err != nil { // as /authorize does
		t.Fatal(err)
	}
	refused("a held document, a stranger", foreign)
	r.expire(t, true)
	refused("an old document, a stranger", foreign)
	hits := r.hits.Load()
	if w := browser(h, "POST", "/token", "https://app.example.com", f); w.Code != 400 || w.Header().Get("Access-Control-Allow-Origin") != "https://app.example.com" {
		t.Errorf("its origin: %d %v %s", w.Code, w.Header(), w.Body)
	}
	if n := r.hits.Load() - hits; n != 1 {
		t.Errorf("its origin with an old document: %d fetches", n)
	}
}

// The origin of a redirect address is written as a browser writes the Origin header.
func TestWebOriginIsWhatABrowserSends(t *testing.T) {
	t.Parallel()
	for uri, want := range map[string]string{
		"https://SPA.Example.com:443/app": "https://spa.example.com",
		"https://a.example:/cb":           "https://a.example",
		"https://a.example:80/cb":         "https://a.example:80",
		"http://a.example:80/cb":          "http://a.example",
		"http://localhost:5173/cb":        "http://localhost:5173",
		"http://[::1]:80/cb":              "http://[::1]",
		"http://[::1]:5173/cb":            "http://[::1]:5173",
		"https://bücher.example/cb":       "https://xn--bcher-kva.example",
		"https://BÜCHER.example:8443/cb":  "https://xn--bcher-kva.example:8443",
		"https://faß.example/cb":          "https://xn--fa-hia.example",
		"https://my_app.example.com/cb":   "https://my_app.example.com",
		"https://:443/cb":                 "",
		"com.example.app:/cb":             "",
	} {
		if got := webOrigin(uri); got != want {
			t.Errorf("webOrigin(%q) = %q, want %q", uri, got, want)
		}
	}
}

func jsonOf(t *testing.T, w *httptest.ResponseRecorder) (out map[string]any) {
	t.Helper()
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out
}
