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

// IDR S02, OIDC-Core-3.1.2.1-1: the authorization endpoint takes GET and POST. The POST answers 303 to the GET with the same parameters (the
// session cookie is SameSite=Lax: it is sent with that GET, not with a POST from the client's site), so every check is the GET's.

func postForm(c cfx) url.Values {
	_, chal := pkce()
	u, _ := url.Parse(authz(c, chal))
	return u.Query()
}

// answerOf is where a request ends for the user: the answer itself, or, for a 303 to /authorize, the answer to that address.
func answerOf(a *agent, w *httptest.ResponseRecorder) *httptest.ResponseRecorder {
	if loc := w.Header().Get("Location"); w.Code == http.StatusSeeOther && strings.HasPrefix(loc, authorizePath+"?") {
		return a.do("GET", loc, nil)
	}
	return w
}

func TestAuthorizePostSameAsGet(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	signed(t, m, "ann@example.com", goodPassword, true)
	c := newClient(t, pool, nil)
	a := signedIn(t, m, c, "ann@example.com")
	for _, prompt := range []string{"", "none"} {
		form := postForm(c)
		if prompt != "" { // prompt is read for a request that asks the scope openid
			form.Set("prompt", prompt)
			form.Set("scope", "openid notes:read")
		}
		want := authorizePath + "?" + form.Encode()
		w := a.do("POST", authorizePath, form)
		if w.Code != http.StatusSeeOther || w.Header().Get("Location") != want || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("prompt %q: %d %v", prompt, w.Code, w.Header())
		}
		viaPost, viaGet := a.do("GET", w.Header().Get("Location"), nil), a.do("GET", want, nil)
		for name, r := range map[string]*httptest.ResponseRecorder{"post": viaPost, "get": viaGet} {
			loc, _ := url.Parse(r.Header().Get("Location"))
			if r.Code != http.StatusSeeOther || loc == nil || loc.Scheme+"://"+loc.Host+loc.Path != cb || loc.Query().Get("code") == "" || loc.Query().Get("state") != "st-1" || loc.Query().Get("iss") != "https://id.example.com" {
				t.Errorf("prompt %q, by %s: %d %v", prompt, name, r.Code, r.Header())
			}
		}
	}
	// nobody signed in: the page of the login, and prompt=none the error login_required, as the GET
	b := newAgent(t, m)
	if w := answerOf(b, b.do("POST", authorizePath, postForm(c))); !strings.HasPrefix(w.Header().Get("Location"), loginPath+"?request=") {
		t.Errorf("a visitor: %d %v", w.Code, w.Header())
	}
	form := postForm(c)
	form.Set("prompt", "none")
	form.Set("scope", "openid notes:read")
	if w := answerOf(b, b.do("POST", authorizePath, form)); errorOf(w) != "login_required" {
		t.Errorf("a visitor with prompt=none: %d %v", w.Code, w.Header())
	}
}

// A script or a page of the client's own site posts the form: the app does not refuse it as a request of another origin.
func TestAuthorizePostCrossSite(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	c := newClient(t, pool, nil)
	a := newAgent(t, m)
	w := a.do("POST", authorizePath, postForm(c), "Origin", "https://app.example.com", "Sec-Fetch-Site", "cross-site")
	if w.Code != http.StatusSeeOther || !strings.HasPrefix(w.Header().Get("Location"), authorizePath+"?") {
		t.Errorf("%d %v", w.Code, w.Header())
	}
}

// WithCrossOrigin lifts the refusal of a cross-site write for these two paths, never a read: a GET of either, which reads the cookie, answers a
// script of another origin no CORS header whatever its Origin says (a program sends any Origin it likes, but a browser shows the script nothing).
func TestACrossSiteGetOfAuthorizeAndEndSessionGetsNoCORSHeader(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	signed(t, m, "ann@example.com", goodPassword, true)
	c := newClient(t, pool, nil)
	a := signedIn(t, m, c, "ann@example.com")
	for _, target := range []string{authorizePath + "?" + postForm(c).Encode(), endSessionPath} {
		w := a.do("GET", target, nil, "Origin", "https://app.example.com", "Sec-Fetch-Site", "cross-site")
		if h := corsHeaders(w); len(h) != 0 || w.Code == 0 {
			t.Errorf("GET %s: %d with %v", target, w.Code, h)
		}
		w = a.do("GET", target, nil, "Origin", foreign, "Sec-Fetch-Site", "cross-site")
		if h := corsHeaders(w); len(h) != 0 {
			t.Errorf("GET %s from another origin: %v", target, h)
		}
	}
}

func TestAuthorizePostLimits(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	signed(t, m, "ann@example.com", goodPassword, true)
	c := newClient(t, pool, func(o *cOpts) { o.source = sourceAPI }) // not a static client: an error of its request is a page, not a redirect
	a := signedIn(t, m, c, "ann@example.com")
	page := func(name string, w *httptest.ResponseRecorder) {
		t.Helper()
		if w.Code != http.StatusBadRequest && w.Code != http.StatusRequestURITooLong || w.Header().Get("Location") != "" || !strings.Contains(w.Body.String(), `id="message"`) {
			t.Errorf("%s: not an error page: %d %v", name, w.Code, w.Header())
		}
	}
	long := postForm(c)
	long.Set("state", strings.Repeat("a", 5000))
	if w := a.do("POST", authorizePath, long); w.Code != http.StatusBadRequest || w.Header().Get("Location") != "" {
		t.Errorf("a body over 4096 bytes: %d %v", w.Code, w.Header())
	} else {
		page("a body over 4096 bytes", w)
	}
	twice := postForm(c)
	twice["state"] = []string{"a", "b"}
	page("a duplicate state", answerOf(a, a.do("POST", authorizePath, twice)))
	page("a content type that is not a form", a.do("POST", authorizePath, postForm(c), "Content-Type", "application/json"))
	page("a query on the address", a.do("POST", authorizePath+"?x=1", postForm(c)))
	// an empty value is omitted, as the GET does: no state comes back
	empty := postForm(c)
	empty.Set("state", "")
	loc, _ := url.Parse(answerOf(a, a.do("POST", authorizePath, empty)).Header().Get("Location"))
	if loc == nil || loc.Query().Get("code") == "" || loc.Query().Has("state") {
		t.Errorf("an empty state: %v", loc)
	}
}
