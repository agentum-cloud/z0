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

// IDR S01: the sign-out reaches the module through the assembled app (round table 62, endpoints row 1: POST /logout was missing from
// PublicPaths, so the app answered 401 and the session stayed). The agent goes through served(m) by default.

// POST /logout with the cookie and a CSRF pair: the session row is revoked, the cookie cleared (Max-Age < 0); with the hint of the
// session and a registered address it is a 303 there, with the button of the consent page alone it is the module's page; without a valid
// CSRF pair it is a 400 and the session stays.
func TestLogoutThroughApp(t *testing.T) {
	t.Parallel()
	_, pool, c, a, idt := logoutRig(t, nil)
	end(a) // a live session with no hint is asked first: the page sets the CSRF cookie
	csrf := a.cookies[cookieCSRF]
	if csrf == "" || sessions(t, pool) != 1 {
		t.Fatalf("no csrf cookie (%q) or sessions %d", csrf, sessions(t, pool))
	}
	if w := a.do("POST", logoutPath, url.Values{"csrf": {strings.Repeat("a", 43)}}); w.Code != http.StatusBadRequest || sessions(t, pool) != 1 {
		t.Fatalf("a wrong csrf pair: %d, sessions %d", w.Code, sessions(t, pool))
	}
	if w := a.do("POST", logoutPath, url.Values{}); w.Code != http.StatusBadRequest || sessions(t, pool) != 1 {
		t.Fatalf("no csrf field: %d, sessions %d", w.Code, sessions(t, pool))
	}
	w := a.do("POST", logoutPath, url.Values{"csrf": {csrf}, "id_token_hint": {idt}, "client_id": {c.id}, "post_logout_redirect_uri": {out}, "state": {"s"}})
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != out+"?state=s" || sessions(t, pool) != 0 {
		t.Fatalf("the hint and a registered address: %d %v, sessions %d", w.Code, w.Header(), sessions(t, pool))
	}
	cleared := false
	for _, ck := range w.Result().Cookies() {
		cleared = cleared || ck.Name == cookieSession && ck.MaxAge < 0
	}
	if !cleared {
		t.Errorf("the session cookie is not cleared: %v", w.Header()["Set-Cookie"])
	}
}

// The Sign out button of the consent page: POST /logout with the CSRF pair alone.
func TestLogoutButtonThroughApp(t *testing.T) {
	t.Parallel()
	_, pool, _, a, _ := logoutRig(t, nil)
	end(a)
	if w := a.do("POST", logoutPath, url.Values{"csrf": {a.cookies[cookieCSRF]}}); !signedOut(w) || sessions(t, pool) != 0 || a.cookies[cookieSession] != "" {
		t.Errorf("%d %s, sessions %d", w.Code, w.Body, sessions(t, pool))
	}
}

// GET /end_session with no hint asks (200); the answer is POST /logout: yes ends the session, no keeps it.
func TestEndSessionConfirmThroughApp(t *testing.T) {
	t.Parallel()
	_, pool, _, a, _ := logoutRig(t, nil)
	if w := end(a); !asks(w) || sessions(t, pool) != 1 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if w := answer(a, "no"); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "still signed in") || sessions(t, pool) != 1 {
		t.Fatalf("no: %d %s, sessions %d", w.Code, w.Body, sessions(t, pool))
	}
	if w := answer(a, "yes"); !signedOut(w) || sessions(t, pool) != 0 {
		t.Fatalf("yes: %d %s, sessions %d", w.Code, w.Body, sessions(t, pool))
	}
}

// patternLog is the mux that remembers every pattern mounted on it.
type patternLog struct{ patterns []string }

func (r *patternLog) Handle(pattern string, _ http.Handler) { r.patterns = append(r.patterns, pattern) }

// A route that providerRoutes mounts and PublicPaths does not name is answered 401 by the app before the module sees it (the Bearer
// challenge of the app): none may be.
func TestEveryProviderRouteIsPublicThroughApp(t *testing.T) {
	t.Parallel()
	m, _, _ := pm(t)
	var rec patternLog
	m.providerRoutes(&rec)
	if len(rec.patterns) < 10 {
		t.Fatalf("only %d patterns recorded: %v", len(rec.patterns), rec.patterns)
	}
	for _, p := range rec.patterns {
		method, path, ok := strings.Cut(p, " ")
		if !ok {
			t.Fatalf("pattern %q has no method", p)
		}
		w := httptest.NewRecorder()
		served(m).ServeHTTP(w, httptest.NewRequest(method, path, nil))
		if ch := w.Header().Get("WWW-Authenticate"); w.Code == http.StatusUnauthorized && strings.HasPrefix(ch, "Bearer") {
			t.Errorf("%s: the app answers %d (%q) before the module: add it to PublicPaths", p, w.Code, ch)
		}
	}
}
