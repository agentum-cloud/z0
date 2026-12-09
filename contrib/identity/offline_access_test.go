// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0"
)

// IDR S04, OIDC-Core-11-1 and 11-2, RFC 9700 4.14.2: a client's token comes with a refresh token only when the grant holds offline_access
// (offlineConsented), and a grant gets it from a consent page that names it or for a client the operator trusts; in both the policy is asked
// with the scope.

const offlineScopes = "notes:read offline_access"

func codeOf(w *httptest.ResponseRecorder) string {
	u, _ := url.Parse(w.Header().Get("Location"))
	if u == nil {
		return ""
	}
	return u.Query().Get("code")
}

func TestOfflineAccessMatrix(t *testing.T) {
	t.Parallel()
	m, pool, ask := pm(t)
	signed(t, m, "ann@example.com", goodPassword, true)
	redeem := func(a *agent, c cfx, w *httptest.ResponseRecorder, v string) (refresh string) {
		t.Helper()
		code := codeOf(w)
		if code == "" {
			t.Fatalf("no code: %d %v", w.Code, w.Header())
		}
		st, out, _ := a.token(exchange(code, v, c))
		if st != http.StatusOK {
			t.Fatalf("token: %d %v", st, out)
		}
		refresh, _ = out["refresh_token"].(string)
		return refresh
	}

	// (1) a client that is not trusted: the page lists the scope in words; after Allow there is a refresh token
	c := newClient(t, pool, nil)
	a := newAgent(t, m)
	v, chal := pkce()
	id := reqID(a.do("GET", authz(c, chal, "scope", offlineScopes), nil))
	a.login(id, "ann@example.com", goodPassword)
	page := a.do("GET", "/consent?request="+url.QueryEscape(id), nil)
	if page.Code != http.StatusOK || !strings.Contains(page.Body.String(), "stay connected when you are away (offline_access)") {
		t.Fatalf("(1) the page: %d %s", page.Code, page.Body)
	}
	w := a.do("POST", "/consent", a.consentForm(id, "approve"))
	if redeem(a, c, w, v) == "" {
		t.Error("(1) approved offline_access: no refresh token")
	}

	// (2) the stored grant holds it: no page, a refresh token
	v, chal = pkce()
	if w := a.do("GET", authz(c, chal, "scope", offlineScopes), nil); redeem(a, c, w, v) == "" {
		t.Error("(2) a grant that holds offline_access: no refresh token")
	}
	// the same grant, a request without the scope: a token with none
	v, chal = pkce()
	if w := a.do("GET", authz(c, chal, "scope", "notes:read"), nil); redeem(a, c, w, v) != "" {
		t.Error("(2) a request without offline_access got a refresh token")
	}

	// (3) a stored grant without it and a request with it: the page
	c3 := newClient(t, pool, nil)
	_, chal = pkce()
	if code, w := a.code(c3, "ann@example.com", chal); code == "" {
		t.Fatalf("(3) the first consent: %d %v", w.Code, w.Header())
	}
	_, chal = pkce()
	if w := a.do("GET", authz(c3, chal, "scope", offlineScopes), nil); !strings.HasPrefix(w.Header().Get("Location"), consentPath+"?request=") {
		t.Errorf("(3) a scope the grant lacks: %d %v", w.Code, w.Header())
	}

	// (4) a trusted client: no page, the policy asked once with the scope, a refresh token
	ct := newClient(t, pool, func(o *cOpts) { o.trusted = true })
	v, chal = pkce()
	before := ask.n.Load()
	w = a.do("GET", authz(ct, chal, "scope", offlineScopes), nil)
	if redeem(a, ct, w, v) == "" || ask.n.Load() != before+1 || ask.last.Load() != offlineScopes {
		t.Errorf("(4) a trusted client: %d questions (want 1), the last asked %v", ask.n.Load()-before, ask.last.Load())
	}

	// (5) prompt=consent shows the page again, a trusted client's included
	_, chal = pkce()
	if w := a.do("GET", authz(ct, chal, "scope", "openid "+offlineScopes, "prompt", "consent"), nil); !strings.HasPrefix(w.Header().Get("Location"), consentPath+"?request=") {
		t.Errorf("(5) prompt=consent at a trusted client: %d %v", w.Code, w.Header())
	}
}

// (4) with a row of oauth_grant that refuses the scope: no grant is written and the user sees the 403 page, not a token; the same client with a
// request that does not carry the scope gets its grant.
func TestOfflineAccessTrustedClientAsksTheRows(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	m.consent = allowedConsent{} // the engine of the app below, not the double
	servedWith(m, z0.WithSeed([]byte(`[{"name":"oauth_grant","resource":"oauth_grant","table":{"hit":"PRIORITY","outputs":[{"name":"effect","values":["deny","allow"]}],`+
		`"default":{"effect":"deny"},"rows":[{"key":"no-offline","when":{"field":"scopes","eq":"`+offlineScopes+`"},"then":{"effect":"deny"}},`+
		`{"key":"all","when":{"field":"$request.action","ne":null},"then":{"effect":"allow"}}]}},`+keysEntry(moduleKeysActions)+`]`)))
	signed(t, m, "ann@example.com", goodPassword, true)
	ct := newClient(t, pool, func(o *cOpts) { o.trusted = true })
	a := newAgent(t, m)
	_, chal := pkce()
	if code, w := a.code(ct, "ann@example.com", chal, "scope", offlineScopes); code != "" || w.Code != http.StatusForbidden || countWhere(t, pool, "oauth_grants", "client_id = $1", ct.id) != 0 {
		t.Fatalf("a deny row on the scope: code %q, %d %v", code, w.Code, w.Header())
	}
	_, chal = pkce()
	if code, w := a.code(ct, "ann@example.com", chal); code == "" || countWhere(t, pool, "oauth_grants", "client_id = $1", ct.id) != 1 {
		t.Errorf("the same client without the scope: %d %v", w.Code, w.Header())
	}
}
