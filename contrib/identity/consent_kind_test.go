// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
)

var kindField = regexp.MustCompile(`name="kind" value="([^"]*)"`)

// IDR sec F3: the consent page names the earlier scopes of the grant only when the kind rises at the render. If the operator raises the client's
// ceiling between the page and the submit, the submit would write the merged record at the higher kind with scopes the person was never shown
// at it. The form carries the kind the page showed; when the kind at the submit is another one, the page is shown again and nothing is written.
func TestARaisedCeilingBetweenThePageAndTheSubmitShowsThePageAgain(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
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
	if shown == nil || shown[1] != "service" || strings.Contains(page.Body.String(), "notes:read") {
		t.Fatalf("the page names no kind, or the earlier scope: %v %s", shown, page.Body.String())
	}
	exec(t, pool, `UPDATE oauth_clients SET kind_ceiling = 'agent' WHERE client_id = $1`, c.id) // the operator raises the ceiling
	form := url.Values{"request": {id}, "csrf": {a.cookies[cookieCSRF]}, "decision": {"approve"}, "kind": {shown[1]}}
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

// A consent submit with no kind field (a form from before a deploy, or a page of an application that does not carry it) writes nothing and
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
	form := a.consentForm(id, "approve")
	form.Del("kind")
	if again := a.do("POST", "/consent", form); again.Code != http.StatusOK || !strings.Contains(again.Body.String(), "deny_button") {
		t.Fatalf("a submit with no kind: %d %v %s", again.Code, again.Header(), again.Body.String())
	}
	if n := countWhere(t, pool, "oauth_grants", "client_id = $1", c.id); n != 0 {
		t.Errorf("a submit with no kind wrote %d grants", n)
	}
	if done := a.do("POST", "/consent", a.consentForm(id, "approve")); !strings.Contains(done.Header().Get("Location"), "code=") {
		t.Fatalf("the submit with the page's kind: %d %v", done.Code, done.Header())
	}
	if n := countWhere(t, pool, "oauth_grants", "client_id = $1 AND revoked_at IS NULL", c.id); n != 1 {
		t.Errorf("%d grants after the submit with the kind", n)
	}
}

// 18.9 F8 (Q1): the scopes a request is covered for are the ones a code would carry (keptScopes), so a client narrowed after the request
// started is not asked again for the scope it lost: the grant holds the rest, and the code is issued with no consent page.
func TestAClientNarrowedAfterTheRequestIsNotAskedAgainForWhatItLost(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	signed(t, m, "ann@example.com", goodPassword, true)
	c := newClient(t, pool, nil)
	issued(t, m, c, "ann@example.com", "scope", "notes:read") // the grant holds notes:read
	a := newAgent(t, m)
	_, chal := pkce()
	w := a.do("GET", authz(c, chal, "scope", "notes:read notes:write"), nil)
	id := reqID(w)
	exec(t, pool, `UPDATE oauth_clients SET allowed_scopes = 'notes:read' WHERE client_id = $1`, c.id) // narrowed while the user signs in
	w = a.login(id, "ann@example.com", goodPassword)                                                   // the login sends the user to the consent address, which goes on by itself when the grant covers the request
	if w = a.do("GET", w.Header().Get("Location"), nil); !strings.Contains(w.Header().Get("Location"), "code=") {
		t.Fatalf("the grant holds what the client may still carry, yet the page is shown: %d %v", w.Code, w.Header().Get("Location"))
	}
}
