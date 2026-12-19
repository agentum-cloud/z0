// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
)

// IDR S03, OIDC-Core-3.1.2.6 and RFC9700-4.11.2 (owner decision 1): an error of the request goes back to the client, with error, state and iss,
// when the client is static or trusted and the user is signed in, now or after the login page (W6-AF2); every other case is the error page.
// L-IDR1: request_error_redirect, redirect_registered, prompt_none_alone, invalid_target_redirect_witness, control request_error_or_breaks;
// W6-AF2: OAuthSpec.request_error_after_login, request_error_page_unless_operator, request_error_no_code, request_error_login_witness.

// errorRedirect says w sent the browser to the registered address with the error and the state and iss.
func errorRedirect(t *testing.T, name string, w *httptest.ResponseRecorder, want string) {
	t.Helper()
	loc, _ := url.Parse(w.Header().Get("Location"))
	if w.Code != http.StatusSeeOther || loc == nil || loc.Scheme+"://"+loc.Host+loc.Path != cb || loc.Query().Get("error") != want ||
		loc.Query().Get("state") != "st-1" || loc.Query().Get("iss") != "https://id.example.com" || loc.Query().Has("error_description") {
		t.Errorf("%s: want a redirect with %s: %d %v", name, want, w.Code, w.Header().Get("Location"))
	}
}

// invalidRequestAt says w is the invalid_request of a request, at the registered address and with no code.
func invalidRequestAt(w *httptest.ResponseRecorder) bool {
	loc, _ := url.Parse(w.Header().Get("Location"))
	return w.Code == http.StatusSeeOther && loc != nil && loc.Scheme+"://"+loc.Host+loc.Path == cb && loc.Query().Get("error") == "invalid_request" && loc.Query().Get("code") == ""
}

// requestErrors are requests that fail after the client and its address are known good: each with the error it answers.
func requestErrors(c cfx, chal string) map[string][2]string {
	return map[string][2]string{
		"response_type token":   {authz(c, chal, "response_type", "token"), "unsupported_response_type"},
		"scope nope":            {authz(c, chal, "scope", "nope"), "invalid_scope"},
		"no code_challenge":     {authz(c, "", "scope", "notes:read"), "invalid_request"},
		"prompt bogus":          {authz(c, chal, "scope", "openid notes:read", "prompt", "bogus"), "invalid_request"},
		"prompt none and login": {authz(c, chal, "scope", "openid notes:read", "prompt", "none login"), "invalid_request"},
		"unknown resource":      {authz(c, chal, "resource", "https://evil.example"), "invalid_target"},
	}
}

func TestRequestErrorRedirectedForSignedInStaticClient(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	signed(t, m, "ann@example.com", goodPassword, true)
	static := newClient(t, pool, nil)
	trusted := newClient(t, pool, func(o *cOpts) { o.source, o.trusted = sourceAPI, true })
	a := signedIn(t, m, static, "ann@example.com")
	_, chal := pkce()
	for who, c := range map[string]cfx{"static": static, "trusted api": trusted} {
		for name, tc := range requestErrors(c, chal) {
			errorRedirect(t, who+", "+name, a.do("GET", tc[0], nil), tc[1])
		}
	}
}

// OIDC-Core-6.2-1 and 6.1-1: a request_uri is never fetched and is answered request_uri_not_supported; a request object, request_not_supported.
func TestARequestURIIsNeverFetched_Spec_OIDC_Core_6_1_and_6_2(t *testing.T) {
	t.Parallel()
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits.Add(1) }))
	t.Cleanup(srv.Close)
	m, pool, _ := pm(t)
	signed(t, m, "ann@example.com", goodPassword, true)
	static := newClient(t, pool, nil)
	a := signedIn(t, m, static, "ann@example.com")
	_, chal := pkce()
	errorRedirect(t, "a request_uri", a.do("GET", authz(static, chal, "request_uri", srv.URL+"/"), nil), "request_uri_not_supported")
	errorRedirect(t, "a request object", a.do("GET", authz(static, chal, "request", "eyJ"), nil), "request_not_supported")
	if n := hits.Load(); n != 0 {
		t.Errorf("the request_uri was fetched %d times", n)
	}
}

func TestRequestErrorPageOtherwise(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	signed(t, m, "ann@example.com", goodPassword, true)
	static := newClient(t, pool, nil)
	api := newClient(t, pool, func(o *cOpts) { o.source = sourceAPI })
	dynamic := newClient(t, pool, func(o *cOpts) { o.source = sourceDynamic })
	signedInAt := signedIn(t, m, static, "ann@example.com")
	_, chal := pkce()
	page := func(who string, w *httptest.ResponseRecorder, want string) {
		t.Helper()
		if w.Code != http.StatusBadRequest || w.Header().Get("Location") != "" || !strings.Contains(w.Body.String(), "("+want+")") {
			t.Errorf("%s: want a page naming %s: %d %v %s", who, want, w.Code, w.Header().Get("Location"), w.Body)
		}
	}
	// nobody is signed in at a client anybody may make: a page; at the operator's client, the login page first
	// (TestRequestErrorOfAVisitorIsAnsweredAfterTheLogin), but a page for prompt=none, which never shows the login page
	for name, tc := range requestErrors(dynamic, chal) {
		page("a visitor at a dynamic client, "+name, newAgent(t, m).do("GET", tc[0], nil), tc[1])
	}
	for name, tc := range requestErrors(static, chal) {
		w := newAgent(t, m).do("GET", tc[0], nil)
		if name == "prompt none and login" {
			page("a visitor at a static client, prompt=none", w, tc[1])
		} else if w.Code != http.StatusSeeOther || !strings.HasPrefix(w.Header().Get("Location"), loginPath+"?request=") {
			t.Errorf("a visitor at a static client, %s: want the login page: %d %v", name, w.Code, w.Header())
		}
	}
	// a user is signed in, the client is one anybody may make and nobody trusts: a page
	for who, c := range map[string]cfx{"api": api, "dynamic": dynamic} {
		for name, tc := range requestErrors(c, chal) {
			page(who+", "+name, signedInAt.do("GET", tc[0], nil), tc[1])
		}
	}
	// a client made by a metadata document is no row: the one condition, with a user signed in
	for name, c := range map[string]client{"cimd": {source: sourceCIMD}, "api": {source: sourceAPI}} {
		w := httptest.NewRecorder()
		m.requestError(w, httptest.NewRequest("GET", "/authorize", nil), c, true, url.Values{"redirect_uri": {cb}, "state": {"st-1"}}, "invalid_scope", "")
		if w.Code != http.StatusBadRequest || w.Header().Get("Location") != "" {
			t.Errorf("%s: %d %v", name, w.Code, w.Header())
		}
	}
	// an address that is not registered: a page for a signed-in user of a static client too
	if w := signedInAt.do("GET", authz(static, chal, "redirect_uri", "https://evil.example/cb", "response_type", "token"), nil); w.Code != http.StatusBadRequest || w.Header().Get("Location") != "" {
		t.Errorf("an unregistered address: %d %v", w.Code, w.Header())
	}
}

// toLogin says w sends the browser to the login page of a stored request, on the issuer and never to the client, and returns the request.
func toLogin(t *testing.T, name string, w *httptest.ResponseRecorder) string {
	t.Helper()
	if w.Code != http.StatusSeeOther || !strings.HasPrefix(w.Header().Get("Location"), loginPath+"?request=") {
		t.Fatalf("%s: want the login page: %d %v %s", name, w.Code, w.Header(), w.Body)
	}
	return reqID(w)
}

// W6-AF2 Go-must 8 and 11 (OAuthSpec.request_error_after_login, request_error_no_code; SPEC-3): a request error of a visitor at a static client, or a
// trusted one with a grant that covers it, is stored with its error and the visitor goes to the login page; after the login the error goes to the
// registered address with the state and iss, the request is used, and no code is made. The consent button of such a request answers its error too,
// and the code transaction refuses it.
func TestRequestErrorOfAVisitorIsAnsweredAfterTheLogin_Spec_RFC9700_4_11_2(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	uid := signed(t, m, "ann@example.com", goodPassword, true)
	static := newClient(t, pool, nil)
	trusted := newClient(t, pool, func(o *cOpts) { o.source, o.trusted = sourceAPI, true })
	signedIn(t, m, trusted, "ann@example.com") // a grant that covers the requests below: a trusted client gets it with no page
	codes := countWhere(t, pool, "token", "kind = 'code'")
	_, chal := pkce()
	for who, c := range map[string]cfx{"static": static, "trusted": trusted} {
		a := newAgent(t, m)
		id := toLogin(t, who, a.do("GET", authz(c, chal, "request", "eyJ"), nil))
		if n := countWhere(t, pool, "auth_request", "request_error = 'request_not_supported' AND state = 'st-1' AND client_id = $1", c.id); n != 1 {
			t.Errorf("%s: %d stored requests with the error", who, n)
		}
		w := a.login(id, "ann@example.com", goodPassword)
		errorRedirect(t, who+", after the login", a.do("GET", w.Header().Get("Location"), nil), "request_not_supported")
		if w := a.do("GET", "/consent?request="+url.QueryEscape(id), nil); w.Code != http.StatusBadRequest || w.Header().Get("Location") != "" || !strings.Contains(w.Body.String(), "start again") {
			t.Errorf("%s, the request again: %d %v %s", who, w.Code, w.Header(), w.Body)
		}
		// a second answer of the used request, as a route racing the first would ask it, finds it used: the page, never the error twice
		cl, _, err := m.client(appCtx(m), pool, c.id)
		if err != nil {
			t.Fatal(err)
		}
		w = httptest.NewRecorder()
		m.answerStored(w, httptest.NewRequest("GET", "/consent", nil).WithContext(appCtx(m)), id, areq{redirect: cb, state: "st-1", reqErr: "request_not_supported"}, cl)
		if w.Code != http.StatusBadRequest || w.Header().Get("Location") != "" || !strings.Contains(w.Body.String(), "already been used") {
			t.Errorf("%s, answered twice: %d %v %s", who, w.Code, w.Header(), w.Body)
		}
	}
	// the consent button, posted for such a request, answers its error
	a := newAgent(t, m)
	id := toLogin(t, "a second visitor", a.do("GET", authz(static, chal, "response_type", "token"), nil))
	a.login(id, "ann@example.com", goodPassword)
	errorRedirect(t, "the consent button", a.do("POST", "/consent", a.consentForm(id, "approve")), "unsupported_response_type")
	// a request with no state is answered with none, after the login and for a signed-in user
	b := newAgent(t, m)
	id = toLogin(t, "a visitor with no state", b.do("GET", authz(static, chal, "response_type", "token", "state", ""), nil))
	w := b.login(id, "ann@example.com", goodPassword)
	for name, w := range map[string]*httptest.ResponseRecorder{"after the login": b.do("GET", w.Header().Get("Location"), nil), "signed in": b.do("GET", authz(static, chal, "response_type", "token", "state", ""), nil)} {
		if loc, _ := url.Parse(w.Header().Get("Location")); loc == nil || loc.Query().Get("error") != "unsupported_response_type" || loc.Query().Has("state") {
			t.Errorf("no state, %s: %d %v", name, w.Code, w.Header())
		}
	}
	if n := countWhere(t, pool, "token", "kind = 'code'"); n != codes {
		t.Errorf("%d codes made for requests with an error", n-codes)
	}
	// the code transaction refuses a request with its error whatever route reaches it
	id, err := m.storeRequest(appCtx(m), areq{client: trusted.id, redirect: cb, scopes: []string{"notes:read"}, audience: []string{apiRes}, reqErr: "invalid_scope"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.issueCode(appCtx(m), id, liveSession(t, m, uid)); !errors.Is(err, errRequestGone) {
		t.Errorf("issueCode of a request with its error: %v, want errRequestGone", err)
	}
}

// AF2 L2, Go-must 8 (every route that resumes a stored request): a visitor with a second factor at a static client goes through the login page,
// the second step and /consent, and gets the stored error at the registered address; the request is used and no code is made.
func TestRequestErrorOfAVisitorIsAnsweredAfterTheSecondStep(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	servedWith(m) // the first app: it carries the shipped table the second step's question meets
	uid := signed(t, m, "ann@example.com", goodPassword, true)
	secret := factorOf(t, m, pool, uid, true)
	static := newClient(t, pool, nil)
	codes := countWhere(t, pool, "token", "kind = 'code'")
	_, chal := pkce()
	a := newAgent(t, m)
	id := toLogin(t, "a visitor with a factor", a.do("GET", authz(static, chal, "request", "eyJ"), nil))
	w := a.login(id, "ann@example.com", goodPassword)
	f := mfaPage.FindStringSubmatch(w.Body.String())
	if w.Code != 200 || f == nil || a.cookies[cookieSession] != "" {
		t.Fatalf("the password alone: want the second-step page: %d %s", w.Code, w.Body)
	}
	if w = a.do("POST", "/mfa", url.Values{"request": {f[1]}, "csrf": {a.cookies[cookieCSRF]}, "challenge": {f[2]}, "code": {totpNow(t, pool, secret)}}); w.Code != http.StatusSeeOther {
		t.Fatalf("the second step: %d %s", w.Code, w.Body)
	}
	if loc := w.Header().Get("Location"); strings.HasPrefix(loc, consentPath) {
		w = a.do("GET", loc, nil)
	}
	errorRedirect(t, "after the second step", w, "request_not_supported")
	if n := countWhere(t, pool, "auth_request", "consumed_at IS NOT NULL AND request_error = 'request_not_supported' AND client_id = $1", static.id); n != 1 {
		t.Errorf("%d used requests with the error, want 1", n)
	}
	if n := countWhere(t, pool, "token", "kind = 'code'"); n != codes {
		t.Errorf("%d codes made for a request with an error", n-codes)
	}
}

// W6-AF2 Go-must 8, 9 and 11 (OAuthSpec.request_error_page_unless_operator, prompt_none_no_ui): the same request at a dynamic client is a page with
// no Location, signed in and signed out; with prompt=none under an asked openid it is a page for a visitor at a static client too; neither stores a row.
func TestRequestErrorIsAPageForADynamicClientAndForPromptNone(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	signed(t, m, "ann@example.com", goodPassword, true)
	static := newClient(t, pool, nil)
	dynamic := newClient(t, pool, func(o *cOpts) { o.source = sourceDynamic })
	_, chal := pkce()
	rows := countWhere(t, pool, "auth_request", "true")
	page := func(name string, w *httptest.ResponseRecorder) {
		t.Helper()
		if w.Code != http.StatusBadRequest || w.Header().Get("Location") != "" {
			t.Errorf("%s: want a page: %d %v", name, w.Code, w.Header())
		}
	}
	page("a dynamic client, signed out", newAgent(t, m).do("GET", authz(dynamic, chal, "request", "eyJ"), nil))
	page("prompt=none, signed out", newAgent(t, m).do("GET", authz(static, chal, "request", "eyJ", "prompt", "none", "scope", "openid"), nil))
	page("prompt=none with another value, signed out", newAgent(t, m).do("GET", authz(static, chal, "prompt", "login none", "scope", "openid notes:read"), nil))
	// AF2 L1, Go-must 9 "any copy": prompt=none in a second copy, prompt=none first with another copy after it, and openid in a second copy of scope
	page("prompt=none in a second copy, signed out", newAgent(t, m).do("GET", authz(static, chal, "request", "eyJ", "scope", "openid", "prompt", "login")+"&prompt=none", nil))
	page("prompt=none, then another copy, signed out", newAgent(t, m).do("GET", authz(static, chal, "request", "eyJ", "scope", "openid", "prompt", "none")+"&prompt=login", nil))
	page("openid in a second copy of scope, signed out", newAgent(t, m).do("GET", authz(static, chal, "request", "eyJ", "scope", "notes:read", "prompt", "none")+"&scope=openid", nil))
	if n := countWhere(t, pool, "auth_request", "true"); n != rows {
		t.Errorf("%d rows stored for pages", n-rows)
	}
	page("a dynamic client, signed in", signedIn(t, m, static, "ann@example.com").do("GET", authz(dynamic, chal, "request", "eyJ"), nil))
}

// W6-AF2 Go-must 10: a visitor's errored requests pass the throttle of /authorize before their row is written: past the limit the answer is 429
// and nothing is stored.
func TestRequestErrorsOfVisitorsAreThrottled(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	m.prov.rate.Default = 2
	static := newClient(t, pool, nil)
	_, chal := pkce()
	q := authz(static, chal, "request", "eyJ")
	for i := range 2 {
		toLogin(t, "request "+string(rune('1'+i)), newAgent(t, m).do("GET", q, nil))
	}
	if w := newAgent(t, m).do("GET", q, nil); w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") == "" || w.Header().Get("Location") != "" {
		t.Errorf("past the limit: %d %v", w.Code, w.Header())
	}
	if n := countWhere(t, pool, "auth_request", "true"); n != 2 {
		t.Errorf("%d rows, want 2", n)
	}
}

// Low 2 of the Lean review: after the login the stored error is judged again against the client read then. A trust withdrawn in between gets the
// page, with no Location, and the request is used.
func TestRequestErrorAfterTheLoginReadsTheClientAgain(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	signed(t, m, "ann@example.com", goodPassword, true)
	trusted := newClient(t, pool, func(o *cOpts) { o.source, o.trusted = sourceAPI, true })
	_, chal := pkce()
	a := newAgent(t, m)
	id := toLogin(t, "a visitor", a.do("GET", authz(trusted, chal, "request", "eyJ"), nil))
	exec(t, pool, `UPDATE oauth_clients SET trusted = false WHERE client_id = $1`, trusted.id)
	w := a.login(id, "ann@example.com", goodPassword)
	if w = a.do("GET", w.Header().Get("Location"), nil); w.Code != http.StatusBadRequest || w.Header().Get("Location") != "" || !strings.Contains(w.Body.String(), "(request_not_supported)") {
		t.Errorf("a trust withdrawn before the login: %d %v %s", w.Code, w.Header(), w.Body)
	}
	if n := countWhere(t, pool, "auth_request", "consumed_at IS NOT NULL AND request_error IS NOT NULL"); n != 1 {
		t.Errorf("%d used requests, want 1", n)
	}
}
