// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/agentum-cloud/z0"
)

// TestAnApplicationsOwnPagesReplaceTheDefaultOnes: with WithPageHandler the login and the consent page are the application's, which finds
// its values with PageFrom; the flow, the checks and the security headers stay the module's, and the value of the client's name reaches the
// handler as the plain text registered (the handler escapes it).
func TestAnApplicationsOwnPagesReplaceTheDefaultOnes(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	var seen []Page
	own := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, ok := PageFrom(r)
		if !ok {
			t.Error("no page in the request")
		}
		mu.Lock()
		seen = append(seen, p)
		mu.Unlock()
		w.Header().Set("Content-Type", "text/html")
		w.WriteHeader(p.Status)
		_, _ = w.Write([]byte("<html>own page " + p.Name + `<input type="hidden" name="kind" value="` + p.Kind + `"><input type="hidden" name="mark" value="` + p.Mark + `"></html>`))
	})
	pool := newDB(t, nil)
	m := provider(t, pool, "https://id.example.com", WithScopes("notes:read", "notes:write"), WithPageHandler(own))
	m.grantsBy(&asker{kinds: map[z0.Kind]bool{z0.KindPerson: true}})
	signed(t, m, "ann@example.com", goodPassword, true)
	c := newClient(t, pool, func(o *cOpts) { o.name = "<b>Notes</b>" })
	a := newAgent(t, m)
	_, chal := pkce()
	w := a.do("GET", authz(c, chal), nil)
	id := reqID(w)
	if w = a.do("GET", "/login?request="+url.QueryEscape(id), nil); !strings.Contains(w.Body.String(), "own page login") || w.Header().Get("Content-Security-Policy") == "" || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("the login page: %d %q %v", w.Code, w.Body.String(), w.Header())
	}
	if w = a.do("POST", "/login", url.Values{"request": {id}, "csrf": {a.cookies[cookieCSRF]}, "username": {"ann@example.com"}, "password": {"wrong password"}}); w.Code != http.StatusUnauthorized || !strings.Contains(w.Body.String(), "own page login") {
		t.Fatalf("a wrong login: %d %q", w.Code, w.Body.String())
	}
	if w = a.login(id, "ann@example.com", goodPassword); w.Code != http.StatusSeeOther {
		t.Fatalf("the login: %d", w.Code)
	}
	if w = a.do("GET", "/consent?request="+url.QueryEscape(id), nil); !strings.Contains(w.Body.String(), "own page consent") {
		t.Fatalf("the consent page: %d %q", w.Code, w.Body.String())
	}
	if w = a.do("POST", "/consent", a.consentForm(id, "approve")); !strings.Contains(w.Header().Get("Location"), "code=") {
		t.Fatalf("the consent answer: %d %v", w.Code, w.Header())
	}
	mu.Lock()
	defer mu.Unlock()
	last := seen[len(seen)-1]
	if last.Name != "consent" || last.Client != "<b>Notes</b>" || last.Request != id || last.CSRF == "" || len(last.Scopes) == 0 || seen[1].Status != http.StatusUnauthorized || !seen[1].Failed {
		t.Errorf("what the handler was given: %+v", seen)
	}
}
