// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// IDR S03, OIDC-Core-3.1.2.6 and RFC9700-4.11.2 (owner decision 1): an error of the request goes back to the client, with error, state and iss,
// when the user is signed in and the client is static or trusted; every other case is the error page. L-IDR1: request_error_redirect,
// redirect_registered, prompt_none_alone, invalid_target_redirect_witness, control request_error_or_breaks.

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
	// nobody is signed in: a page, though the client is the operator's
	for name, tc := range requestErrors(static, chal) {
		page("a visitor, "+name, newAgent(t, m).do("GET", tc[0], nil), tc[1])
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
