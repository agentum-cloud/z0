// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
)

var (
	kindField = regexp.MustCompile(`name="kind" value="([^"]*)"`)
	markField = regexp.MustCompile(`name="mark" value="([^"]*)"`)
)

// The consent page distinguishes scopes already held from the ones requested. If the operator raises the client's
// ceiling between the page and the submit, the submit would write the merged record at the higher kind with scopes the person was never shown
// at it. The form carries the kind the page showed; when the kind at the submit is another one, the page is shown again and nothing is written.
func TestARaisedCeilingBetweenThePageAndTheSubmitShowsThePageAgain(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	anyKindConsents(m) // a consent at the service kind
	signed(t, m, "ann@example.com", goodPassword, true)
	c := newClient(t, pool, func(o *cOpts) { o.ceiling = "service" })
	issued(t, m, c, "ann@example.com", "scope", "notes:read") // consented at the service kind
	a := newAgent(t, m)
	_, chal := pkce()
	w := a.do("GET", authz(c, chal, "scope", "notes:write"), nil)
	id := reqID(w)
	if strings.HasPrefix(w.Header().Get("Location"), "/login") {
		w = a.login(id, "ann@example.com", goodPassword)
	}
	if !strings.HasPrefix(w.Header().Get("Location"), "/consent") {
		t.Fatalf("a scope the grant does not hold was not asked: %d %v", w.Code, w.Header().Get("Location"))
	}
	page := a.do("GET", w.Header().Get("Location"), nil)
	shown := kindField.FindStringSubmatch(page.Body.String())
	_, asks, ok := strings.Cut(page.Body.String(), `id="asks"`)
	if !ok || shown == nil || shown[1] != "service" || !strings.Contains(page.Body.String(), "Already granted for this address <strong>notes:read</strong>") ||
		!strings.Contains(page.Body.String(), "Adding <strong>notes:write</strong>") || strings.Contains(asks, "notes:read") {
		t.Fatalf("wrong kind or scope breakdown: %v %s", shown, page.Body.String())
	}
	exec(t, pool, `UPDATE oauth_clients SET kind_ceiling = 'agent' WHERE client_id = $1`, c.id) // the operator raises the ceiling
	form := url.Values{"request": {id}, "csrf": {a.cookies[cookieCSRF]}, "decision": {"approve"}, "kind": {shown[1]}, "mark": {a.mark}}
	again := a.do("POST", "/consent", form)
	if again.Code != http.StatusOK || !strings.Contains(again.Body.String(), "notes:read") || !strings.Contains(again.Body.String(), "notes:write") {
		t.Fatalf("the page was not shown again with every scope: %d %v %s", again.Code, again.Header(), again.Body.String())
	}
	if n := countWhere(t, pool, "oauth_grants", "client_id = $1 AND revoked_at IS NULL AND scopes = 'notes:read' AND consent_kind = 'service'", c.id); n != 1 {
		t.Errorf("a submit of the old page changed the grant: %d unchanged live grants", n)
	}
	// the page shown again carries the new kind, and its submit grants both scopes at it
	shown = kindField.FindStringSubmatch(again.Body.String())
	if shown == nil || shown[1] != "agent" {
		t.Fatalf("the second page names the kind %v", shown)
	}
	form.Set("kind", shown[1])
	form.Set("csrf", a.cookies[cookieCSRF]) // the page set a new token
	if done := a.do("POST", "/consent", form); !strings.Contains(done.Header().Get("Location"), "code=") {
		t.Fatalf("the second submit: %d %v", done.Code, done.Header())
	}
	if n := countWhere(t, pool, "oauth_grants", "client_id = $1 AND consent_kind = 'agent' AND scopes = 'notes:read notes:write'", c.id); n != 1 {
		t.Errorf("%d grants at the new kind with both scopes", n)
	}
}

// A consent submit with no kind field or no mark field (a form from before a deploy, or a page of an application that does not carry it) writes nothing and
// shows the consent page; the submit with the page's own kind writes.
func TestAConsentSubmitWithNoKindFieldShowsThePageAgain(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	signed(t, m, "ann@example.com", goodPassword, true)
	c := newClient(t, pool, nil)
	a := newAgent(t, m)
	_, chal := pkce()
	w := a.do("GET", authz(c, chal), nil)
	id := reqID(w)
	if w = a.login(id, "ann@example.com", goodPassword); !strings.HasPrefix(w.Header().Get("Location"), "/consent") {
		t.Fatalf("no consent asked: %d %v", w.Code, w.Header())
	}
	if page := a.do("GET", w.Header().Get("Location"), nil); page.Code != http.StatusOK || a.kind == "" {
		t.Fatalf("the page names no kind: %d %s", page.Code, page.Body.String())
	}
	for _, field := range []string{"kind", "mark"} {
		form := a.consentForm(id, "approve")
		form.Del(field)
		if again := a.do("POST", "/consent", form); again.Code != http.StatusOK || !strings.Contains(again.Body.String(), "deny_button") {
			t.Fatalf("a submit with no %s: %d %v %s", field, again.Code, again.Header(), again.Body.String())
		}
		if n := countWhere(t, pool, "oauth_grants", "client_id = $1", c.id); n != 0 {
			t.Errorf("a submit with no %s wrote %d grants", field, n)
		}
	}
	if done := a.do("POST", "/consent", a.consentForm(id, "approve")); !strings.Contains(done.Header().Get("Location"), "code=") {
		t.Fatalf("the submit with the page's kind: %d %v", done.Code, done.Header())
	}
	if n := countWhere(t, pool, "oauth_grants", "client_id = $1 AND revoked_at IS NULL", c.id); n != 1 {
		t.Errorf("%d grants after the submit with the kind", n)
	}
}

// The scopes a request is covered for are the ones a code would carry (keptScopes), so a client narrowed after the request
// started is not asked again for the scope it lost: the grant holds the rest, and the code is issued with no consent page.
func TestAClientNarrowedAfterTheRequestIsNotAskedAgainForWhatItLost(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	signed(t, m, "ann@example.com", goodPassword, true)
	c := newClient(t, pool, nil)
	issued(t, m, c, "ann@example.com", "scope", "notes:read") // the grant holds notes:read
	a := newAgent(t, m)
	verifier, chal := pkce()
	w := a.do("GET", authz(c, chal, "scope", "notes:read notes:write"), nil)
	id := reqID(w)
	exec(t, pool, `UPDATE oauth_clients SET allowed_scopes = 'notes:read' WHERE client_id = $1`, c.id) // narrowed while the user signs in
	w = a.login(id, "ann@example.com", goodPassword)                                                   // the login sends the user to the consent address, which goes on by itself when the grant covers the request
	if w = a.do("GET", w.Header().Get("Location"), nil); !strings.Contains(w.Header().Get("Location"), "code=") {
		t.Fatalf("the grant holds what the client may still carry, yet the page is shown: %d %v", w.Code, w.Header().Get("Location"))
	}
	// the code is redeemed for what the client may still carry, notes:read alone
	u, _ := url.Parse(w.Header().Get("Location"))
	if st, out, _ := a.token(exchange(u.Query().Get("code"), verifier, c)); st != 200 || out["scope"] != "notes:read" {
		t.Errorf("the redemption: %d scope %v, want 200 and notes:read alone", st, out["scope"])
	}
}

// A request that no page may ask about (prompt=none) whose client has lost every scope it asked since the request was stored is the
// error invalid_scope at the client's address, never a consent page or a code with no scope (OpenID Connect Core 3.1.2.6).
func TestAPromptNoneRequestOfAClientNarrowedToNothingIsInvalidScope(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	signed(t, m, "ann@example.com", goodPassword, true)
	c := newClient(t, pool, nil)
	a := signedIn(t, m, c, "ann@example.com")
	before := countWhere(t, pool, "oauth_grants", "client_id = $1", c.id)
	_, chal := pkce()
	id, err := m.storeRequest(context.Background(), areq{client: c.id, redirect: cb, scopes: []string{"notes:read"}, audience: []string{m.cfg.Resource}, challenge: chal, state: "st-1", none: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	exec(t, pool, `UPDATE oauth_clients SET allowed_scopes = 'notes:write' WHERE client_id = $1`, c.id) // nothing of what was asked is left
	w := a.do("GET", "/consent?request="+url.QueryEscape(id), nil)
	loc := w.Header().Get("Location")
	if w.Code != http.StatusSeeOther || !strings.Contains(loc, "error=invalid_scope") || strings.Contains(loc, "code=") || strings.HasPrefix(loc, "/consent") {
		t.Errorf("a prompt=none request of a client with no scope left: %d %v %.100s", w.Code, loc, w.Body.String())
	}
	if n := countWhere(t, pool, "oauth_grants", "client_id = $1", c.id); n != before {
		t.Errorf("%d grants, %d before: one was written", n, before)
	}
}

// A consent given for a request the client was narrowed after stores the scopes the client may still have, not the ones it lost.
func TestAConsentStoresNoScopeTheClientLostSinceTheRequest(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	signed(t, m, "ann@example.com", goodPassword, true)
	c := newClient(t, pool, nil)
	a := newAgent(t, m)
	_, chal := pkce()
	id := reqID(a.do("GET", authz(c, chal, "scope", "notes:read notes:write"), nil))
	exec(t, pool, `UPDATE oauth_clients SET allowed_scopes = 'notes:read' WHERE client_id = $1`, c.id)
	w := a.login(id, "ann@example.com", goodPassword)
	if w = a.do("GET", w.Header().Get("Location"), nil); w.Code != http.StatusOK {
		t.Fatalf("no consent page: %d %v", w.Code, w.Header())
	}
	if strings.Contains(w.Body.String(), "notes:write") {
		t.Errorf("the page asks for the scope the client lost")
	}
	if done := a.do("POST", "/consent", a.consentForm(id, "approve")); !strings.Contains(done.Header().Get("Location"), "code=") {
		t.Fatalf("the consent: %d %v", done.Code, done.Header())
	}
	if n := countWhere(t, pool, "oauth_grants", "client_id = $1 AND revoked_at IS NULL AND scopes = 'notes:read'", c.id); n != 1 {
		t.Errorf("%d grants with notes:read alone", n)
	}
}

// Two tabs share the cookies, but only the form that showed the current account can answer the request.
func TestConsentFollowsTheAccountThatSawThePage(t *testing.T) {
	t.Parallel()
	for _, decision := range []string{"approve", "deny"} {
		t.Run(decision, func(t *testing.T) {
			m, pool, _ := pm(t)
			signed(t, m, "ann@example.com", goodPassword, true)
			bob := signed(t, m, "bob@example.com", goodPassword, true)
			c := newClient(t, pool, nil)
			a := newAgent(t, m)
			_, chal := pkce()
			id := reqID(a.do("GET", authz(c, chal), nil))
			w := a.login(id, "ann@example.com", goodPassword)
			page := a.do("GET", w.Header().Get("Location"), nil)
			if page.Code != http.StatusOK || !strings.Contains(page.Body.String(), "ann@example.com") {
				t.Fatal("the first page must name Ann")
			}
			old := a.consentForm(id, decision)
			other := reqID(a.do("GET", authz(c, chal, "prompt", "login"), nil))
			if w = a.login(other, "bob@example.com", goodPassword); w.Code != http.StatusSeeOther {
				t.Fatalf("login in the other tab: %d", w.Code)
			}
			again := a.do("POST", "/consent", old)
			if again.Code != http.StatusOK || !strings.Contains(again.Body.String(), "bob@example.com") || strings.Contains(again.Body.String(), "ann@example.com") || a.mark == old.Get("mark") {
				t.Fatalf("a stale %s must show Bob a new decision, got %d", decision, again.Code)
			}
			if countWhere(t, pool, "oauth_grants", "client_id = $1", c.id) != 0 {
				t.Fatal("an old form wrote a grant")
			}
			done := a.do("POST", "/consent", a.consentForm(id, "approve"))
			if !strings.Contains(done.Header().Get("Location"), "code=") || countWhere(t, pool, "oauth_grants", "client_id = $1 AND actor_id = $2", c.id, bob) != 1 {
				t.Fatal("Bob's own decision did not grant access")
			}
		})
	}
}
