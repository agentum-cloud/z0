// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
)

// The rest of the MUSTs of RFC 9700 and RFC 6749 that bind the endpoints of the provider, read line by line and not covered by another test.

// RFC 9700 2.1.1 and 4.8.2: a token request that carries a code_verifier is accepted only for a code that was made with a challenge; a code that
// was made with one is redeemed only with the verifier; a public client has a challenge whatever its row says.
func TestAPKCEDowngradeIsRefused_Spec_RFC9700_2_1_1_and_4_8_2(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	signed(t, m, "ann@example.com", goodPassword, true)
	secret := strings.Repeat("k", 40)
	conf := newClient(t, pool, func(o *cOpts) { o.method = authBasic; o.secret = secret; o.pkce = false })
	auth := "Basic " + base64.StdEncoding.EncodeToString([]byte(conf.id+":"+secret))
	a := newAgent(t, m)

	code, w := a.code(conf, "ann@example.com", "")
	if code == "" {
		t.Fatalf("a client with pkce_required false gets a code with no challenge: %v", w.Header())
	}
	v, _ := pkce()
	if st, out, _ := a.token(exchange(code, v, conf), "Authorization", auth); st != 400 || out["error"] != "invalid_grant" {
		t.Errorf("a verifier for a code with no challenge (the downgrade): %d %v", st, out)
	}
	f := exchange(code, "", conf)
	f.Del("code_verifier")
	if st, out, _ := a.token(f, "Authorization", auth); st != 200 {
		t.Errorf("the refused downgrade spent the code: %d %v", st, out)
	}

	// a code made with a challenge is not redeemed without its verifier, even by a client that need not use PKCE
	v2, chal := pkce()
	code2, _ := a.code(conf, "ann@example.com", chal)
	f = exchange(code2, "", conf)
	f.Del("code_verifier")
	if st, out, _ := a.token(f, "Authorization", auth); st != 400 {
		t.Errorf("a code with a challenge, no verifier: %d %v", st, out)
	}
	if st, out, _ := a.token(exchange(code2, v2, conf), "Authorization", auth); st != 200 {
		t.Errorf("the verifier redeems it: %d %v", st, out)
	}

	// a public client never goes without PKCE
	pub := newClient(t, pool, func(o *cOpts) { o.pkce = false })
	if code, w := a.code(pub, "ann@example.com", ""); code != "" || !invalidRequestAt(w) { // the user is signed in at a static client: the error is at its address
		t.Errorf("a public client with no challenge: %d %v", w.Code, w.Header().Get("Location"))
	}
}

// RFC 9700 2.1 and 4.11.2: no URL of the provider forwards the browser to an address read from a request; a request with no session meets the
// login page, never the client's address; the browser leaves only for the address the client registered.
func TestTheProviderIsNoOpenRedirector_Spec_RFC9700_2_1_and_4_11_2(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	signed(t, m, "ann@example.com", goodPassword, true)
	c := newClient(t, pool, nil)
	a := newAgent(t, m)
	_, chal := pkce()
	w := a.do("GET", authz(c, chal), nil)
	loc := w.Header().Get("Location")
	if w.Code != 303 || !strings.HasPrefix(loc, "/login?request=") || strings.Contains(loc, "error") {
		t.Fatalf("no session: %d %v", w.Code, loc)
	}
	id := reqID(w)
	evil := "https://evil.example/steal"
	fields := []string{"next", "return_to", "redirect_uri", "continue", "url", "returnTo", "redirect"}
	failed := url.Values{"request": {id}, "csrf": {a.cookies[cookieCSRF]}, "username": {"ann@example.com"}, "password": {"wrong password here"}}
	for _, field := range fields {
		if p := a.do("GET", "/login?request="+url.QueryEscape(id)+"&"+field+"="+url.QueryEscape(evil), nil); p.Code != 200 || strings.Contains(p.Body.String(), "evil") {
			t.Errorf("login page with %s: %d", field, p.Code)
		}
		failed.Set(field, evil)
	}
	if p := a.do("POST", "/login", failed); strings.Contains(p.Header().Get("Location"), "evil") || strings.Contains(p.Body.String(), "evil") {
		t.Errorf("a failed login with the fields: %d %v", p.Code, p.Header())
	}
	// a request id that is a URL is no request
	if p := a.do("GET", "/login?request="+url.QueryEscape(evil), nil); p.Header().Get("Location") != "" || strings.Contains(p.Body.String(), "evil") {
		t.Errorf("a request that is an address: %d %v", p.Code, p.Header())
	}
	f := url.Values{"request": {id}, "csrf": {a.cookies[cookieCSRF]}, "username": {"ann@example.com"}, "password": {goodPassword}, "next": {evil}, "redirect_uri": {evil}}
	p := a.do("POST", "/login", f)
	if p.Code != 303 || p.Header().Get("Location") != "/consent?request="+url.QueryEscape(id) {
		t.Fatalf("the login answers with its own page, whatever the form adds: %d %v", p.Code, p.Header().Get("Location"))
	}
	// a denial and an approval leave for the registered address only
	for _, decision := range []string{"deny", "approve"} {
		a2 := newAgent(t, m)
		w := a2.do("GET", authz(c, chal), nil)
		id := reqID(w)
		out := a2.login(id, "ann@example.com", goodPassword)
		if out.Code != 303 {
			t.Fatalf("login: %d", out.Code)
		}
		out = a2.consent(id, decision, "Referer", evil)
		to, _ := url.Parse(out.Header().Get("Location"))
		if out.Code != 303 || to == nil || to.Scheme+"://"+to.Host+to.Path != cb || to.Query().Get("iss") != "https://id.example.com" || to.Query().Get("state") != "st-1" {
			t.Errorf("%s: %d %v", decision, out.Code, out.Header().Get("Location"))
		}
		if (decision == "deny") != (to.Query().Get("error") == "access_denied") || (decision == "approve") != (to.Query().Get("code") != "") {
			t.Errorf("%s: %v", decision, to.Query())
		}
	}
}

var (
	attrAddress = regexp.MustCompile(`(?i)<(script|link|iframe|img|object|embed|base|meta http-equiv)\b|\b(src|href|srcset|data)\s*=`)
	ownLink     = regexp.MustCompile(`<a( class="[a-z ]*")? id="[a-z_]+" href="/[a-z][^"]*">`)
	anyOrigin   = regexp.MustCompile(`(?i)access-control-`)
)

// RFC 9700 4.16 and 4.2.4: every answer of the provider, the error ones too, refuses framing and carries no referrer; no page has a script (but
// the module's own passkey ceremony, allowed by its hash), a link or an asset of another origin; no answer has a CORS header (RFC 9700 2.6, for the endpoint a browser is sent to).
func TestEveryAnswerOfTheProviderRefusesFramingAndLeaksNoReferrer_Spec_RFC9700_4_16_and_4_2_4(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	signed(t, m, "ann@example.com", goodPassword, true)
	c := newClient(t, pool, nil)
	a := newAgent(t, m)
	_, chal := pkce()
	id := reqID(a.do("GET", authz(c, chal), nil))
	a.login(id, "ann@example.com", goodPassword)
	cases := map[string]*httptest.ResponseRecorder{
		"error page, unknown client": a.do("GET", "/authorize?response_type=code&client_id=nope&redirect_uri="+url.QueryEscape(cb), nil),
		"error redirect":             a.do("GET", authz(c, chal, "response_type", "token"), nil),
		"login page":                 newAgent(t, m).do("GET", "/login?request="+url.QueryEscape(id), nil),
		"login of a gone request":    a.do("GET", "/login?request=gone", nil),
		"consent page":               a.do("GET", "/consent?request="+url.QueryEscape(id), nil),
		"consent of a gone request":  a.do("GET", "/consent?request=gone", nil),
		"forgotten password":         a.do("GET", "/forgot?request="+url.QueryEscape("//evil.example"), nil),
		"link of an invitation":      a.do("GET", "/invitation?token=secret&client_id=web", nil), // (its address holds the token)
		"change of the password":     a.do("GET", "/account/password", nil),
		"a new passkey":              a.do("GET", "/account/passkey", nil),
		"new recovery codes":         a.do("GET", "/account/codes", nil),
		"token error":                a.do("POST", "/token", url.Values{"grant_type": {"x"}}),
		// the module's own handler: through the app the answer is the app's 403 problem document, which is no page of the provider
		"cross-origin POST": (&agent{t: t, m: m, cookies: a.cookies, through: publicApp(m)}).do("POST", "/consent", url.Values{"request": {id}, "decision": {"approve"}}, "Origin", "https://evil.example"),
	}
	for name, w := range cases {
		h := w.Header()
		csp := h.Get("Content-Security-Policy")
		if h.Get("X-Frame-Options") != "DENY" || !strings.Contains(csp, "frame-ancestors 'none'") || strings.Contains(csp, "unsafe-") || !strings.Contains(csp, "default-src 'none'") ||
			h.Get("Referrer-Policy") != "no-referrer" || h.Get("Cache-Control") != "no-store" || h.Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("%s: headers %v", name, h)
		}
		for k := range h {
			if anyOrigin.MatchString(k) {
				t.Errorf("%s: %s", name, k)
			}
		}
		// the scripts a page may carry are the module's two, inline and each allowed by its hash alone: no other, no asset, and a link to a page
		// of this host only
		if body := ownLink.ReplaceAllString(strings.NewReplacer("<script>"+passkeyScript+"</script>", "", "<script>"+accountScript+"</script>", "").Replace(w.Body.String()), "<a>"); attrAddress.MatchString(body) {
			t.Errorf("%s: the page has a script, a link or an asset: %s", name, body)
		}
	}
	if cases["login page"].Code != 200 || cases["consent page"].Code != 200 || cases["cross-origin POST"].Code != 403 {
		t.Errorf("the cases are not the pages they name: %d %d %d", cases["login page"].Code, cases["consent page"].Code, cases["cross-origin POST"].Code)
	}
	// /authorize is CrossSite (a client posts it from its own site as a navigation), never CrossOrigin: its preflight gets no CORS header (RFC 9700 2.6)
	if w := a.do("OPTIONS", "/authorize", nil, "Origin", "https://evil.example", "Access-Control-Request-Method", "POST"); len(corsHeaders(w)) != 0 {
		t.Errorf("a preflight at /authorize: %d %v", w.Code, w.Header())
	}
}

// RFC 9700 4.13: a header a proxy may carry (or an attacker send) never reaches an address of the provider: every address is built from the
// issuer, a path or the client's registered address.
func TestAForwardedHeaderNeverReachesAnAddress_Spec_RFC9700_4_13(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	signed(t, m, "ann@example.com", goodPassword, true)
	c := newClient(t, pool, nil)
	a := newAgent(t, m)
	_, chal := pkce()
	hdr := []string{"X-Forwarded-Host", "evil.example", "X-Forwarded-Proto", "http", "X-Forwarded-Prefix", "/evil", "Forwarded", "host=evil.example;proto=http",
		"X-Original-URL", "https://evil.example/", "X-Forwarded-Server", "evil.example", "X-Host", "evil.example"}
	check := func(what string, w *httptest.ResponseRecorder) {
		t.Helper()
		if strings.Contains(w.Header().Get("Location"), "evil") || strings.Contains(w.Body.String(), "evil") {
			t.Errorf("%s: %v %s", what, w.Header(), w.Body.String())
		}
	}
	w := a.do("GET", authz(c, chal), nil, hdr...)
	check("authorize", w)
	id := reqID(w)
	check("authorize error", a.do("GET", authz(c, chal, "response_type", "token"), nil, hdr...))
	check("authorize page", a.do("GET", "/authorize?client_id=nope", nil, hdr...))
	check("login page", a.do("GET", "/login?request="+url.QueryEscape(id), nil, hdr...))
	check("login", a.do("POST", "/login", url.Values{"request": {id}, "csrf": {a.cookies[cookieCSRF]}, "username": {"ann@example.com"}, "password": {goodPassword}}, hdr...))
	check("consent page", a.do("GET", "/consent?request="+url.QueryEscape(id), nil, hdr...))
	check("consent", a.do("POST", "/consent", a.consentForm(id, "approve"), hdr...))
	check("token", a.do("POST", "/token", url.Values{"grant_type": {"authorization_code"}}, hdr...))
	// the host of the request line is no input either
	if w := a.do("GET", "https://evil.example"+authz(c, chal), nil); strings.Contains(w.Header().Get("Location"), "evil") {
		t.Errorf("a request line with another host: %v", w.Header())
	}
}

// RFC 6749 3.1 and 3.3: an empty parameter is an omitted one, an unknown one is ignored, one sent twice is invalid_request; the scope of the
// answer is what was granted.
func TestAuthorizeParametersAreReadAsRFC6749_3_1_Says_AndTheScopeAnswersWhatWasGranted_3_3(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	signed(t, m, "ann@example.com", goodPassword, true)
	c := newClient(t, pool, nil)
	_, chal := pkce()
	toAs := func(a *agent, q string) *url.URL { // a request that is fine goes on to the login or the consent
		t.Helper()
		w := a.do("GET", q, nil)
		u, _ := url.Parse(w.Header().Get("Location"))
		if w.Code != 303 || u == nil {
			t.Fatalf("%s: %d %v", q, w.Code, w.Header())
		}
		return u
	}
	base := authz(c, chal)
	anon := newAgent(t, m)
	if u := toAs(anon, base+"&foo=1&bar=2"); u.Path != "/login" || u.Query().Get("error") != "" {
		t.Errorf("an unknown parameter is ignored: %v", u)
	}
	if u := toAs(anon, base+"&resource=&nonce="); u.Path != "/login" || u.Query().Get("error") != "" {
		t.Errorf("an empty resource is no resource: %v", u)
	}
	// an error of the request is a page for a visitor at a client anybody may make (RFC 9700 4.11.2); at a static client it goes to the address once
	// the user is signed in (request_error_test.go)
	dyn := newClient(t, pool, func(o *cOpts) { o.source = sourceDynamic })
	page := func(q string) string {
		t.Helper()
		q = strings.Replace(q, "client_id="+c.id, "client_id="+dyn.id, 1)
		w := newAgent(t, m).do("GET", q, nil)
		if w.Code != http.StatusBadRequest || w.Header().Get("Location") != "" {
			t.Fatalf("%s: %d %v", q, w.Code, w.Header())
		}
		return w.Body.String()
	}
	if p := page(authz(c, chal, "response_type", "token") + "&state="); !strings.Contains(p, "(unsupported_response_type)") {
		t.Errorf("an empty state beside a state is not a second one: %v", p)
	}
	if p := page(base + "&scope=notes%3Aread"); !strings.Contains(p, "(invalid_request)") {
		t.Errorf("scope twice: %v", p)
	}
	if p := page(base + "&code_challenge=" + chal); !strings.Contains(p, "(invalid_request)") {
		t.Errorf("code_challenge twice: %v", p)
	}

	// the scope of the answer: asked and allowed, or all that is allowed when none was asked
	for _, tc := range []struct{ asked, want string }{
		{"notes:read admin", "notes:read"}, {"", "notes:read notes:write offline_access"}, {"notes:write notes:read", "notes:read notes:write"},
	} {
		out := issued(t, m, c, "ann@example.com", "scope", tc.asked)
		if got := strings.Fields(s2(out["scope"])); strings.Join(got, " ") != tc.want && !sameSet(got, strings.Fields(tc.want)) {
			t.Errorf("asked %q: the answer's scope is %q, want %q", tc.asked, out["scope"], tc.want)
		}
	}
}

func sameSet(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	have := map[string]bool{}
	for _, s := range a {
		have[s] = true
	}
	for _, s := range b {
		if !have[s] {
			return false
		}
	}
	return true
}

// RFC 6749 3.2, 4.1.3, 4.3, 4.4 and 2.3.1: what /token takes and refuses. The grants that are not offered are named, a parameter sent twice or
// an unknown one is read as the RFC says, a credential in the address is no credential, and the authorization endpoint is read by GET alone.
func TestTheTokenEndpointRefusesWhatItDoesNotOffer_Spec_RFC6749_3_2_4_3_4_4_2_3_1(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	signed(t, m, "ann@example.com", goodPassword, true)
	secret := strings.Repeat("s", 40)
	post := newClient(t, pool, func(o *cOpts) { o.method = authPost; o.secret = secret })
	pub := newClient(t, pool, nil)
	a := newAgent(t, m)
	for _, g := range []string{"password", "implicit", "urn:ietf:params:oauth:grant-type:jwt-bearer", "urn:ietf:params:oauth:grant-type:device_code", "Authorization_Code", "refresh token"} {
		st, out, w := a.token(url.Values{"grant_type": {g}, "client_id": {pub.id}, "username": {"ann@example.com"}, "password": {goodPassword}, "scope": {"notes:read"}})
		if st != 400 || out["error"] != "unsupported_grant_type" || w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("Pragma") != "no-cache" {
			t.Errorf("grant_type %q: %d %v", g, st, out)
		}
	}
	// a secret in the address is no secret; the code is not spent by the refusal
	v, chal := pkce()
	code, _ := a.code(post, "ann@example.com", chal)
	f := exchange(code, v, post)
	if w := a.do("POST", "/token?client_secret="+secret, f); w.Code != 401 || !strings.Contains(w.Body.String(), "invalid_client") {
		t.Errorf("a secret in the query: %d %s", w.Code, w.Body.String())
	}
	f.Set("client_secret", secret)
	twice := url.Values{}
	for k, v := range f {
		twice[k] = v
	}
	twice.Add("code", code)
	if st, out, _ := a.token(twice); st != 400 || out["error"] != "invalid_request" {
		t.Errorf("a parameter twice: %d %v", st, out)
	}
	f.Set("foo", "bar") // an unknown parameter is ignored
	if st, out, _ := a.token(f); st != 200 {
		t.Errorf("the right request after the refused ones: %d %v", st, out)
	}
	// the methods: the token endpoint is read by POST only; the authorization endpoint takes GET and POST (OIDC Core 3.1.2.1), and the POST goes on as the GET
	if w := a.do("GET", "/token?grant_type=refresh_token", nil); w.Code != 405 {
		t.Errorf("GET /token: %d", w.Code)
	}
	if w := a.do("POST", "/authorize", url.Values{"response_type": {"code"}}); w.Code != 303 || w.Header().Get("Location") != "/authorize?response_type=code" {
		t.Errorf("POST /authorize: %d %v", w.Code, w.Header())
	}
}
