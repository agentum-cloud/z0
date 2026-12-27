// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"fmt"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"
)

// publicPathsOf are the distinct paths of the public routes of m but its documents (discovery, the JWKS and the passkey endpoints), sorted.
func publicPathsOf(m *Identity) []string {
	var out []string
	for _, d := range publicRoutes(m) {
		if !strings.HasPrefix(d.Path, "/.well-known/") && !slices.Contains(out, d.Path) {
			out = append(out, d.Path)
		}
	}
	slices.Sort(out)
	return out
}

// The route of a discovery document is named by the document, and no two addresses of one issuer share an ID (an issuer with a path has two each).
func TestTheDiscoveryRoutesAreNamedByTheirDocument(t *testing.T) {
	t.Parallel()
	for path, want := range map[string]string{
		"/.well-known/oauth-authorization-server":          "oauth_authorization_server",
		"/.well-known/openid-configuration":                "openid_configuration",
		"/.well-known/oauth-authorization-server/tenant/a": "oauth_authorization_server",
		"/.well-known/openid-configuration/tenant/a":       "openid_configuration",
		"/tenant/a/.well-known/oauth-authorization-server": "oauth_authorization_server_appended",
		"/tenant/a/.well-known/openid-configuration":       "openid_configuration_appended",
	} {
		if got := discoveryID(path); got != want {
			t.Errorf("%s: %q, want %q", path, got, want)
		}
	}
}

// The routes the module declares are the public paths it served before they were routes (Plugin.PublicPaths), and the two of a passkey's
// sign-in and, with the provider, its two page routes, but for the exception: a token endpoint is served once, under Prefix without the provider and at the root of the host with it, never both.
func TestTheDeclaredRoutesAreTheOldPublicPathsOfEachMode(t *testing.T) {
	t.Parallel()
	pool := newDB(t, nil)
	off := newModule(t, pool, nil)
	m, _, _ := pm(t)
	sign := []string{"/signup", "/login", "/login/mfa", "/login/mfa/enrol", "/login/mfa/enrol/confirm", "/login/passkey/options", "/login/passkey", "/otp", "/otp/verify", "/invitations/accept"}
	wantOff := []string{"/auth/token", "/auth/revoke"}
	wantOn := []string{"/authorize", "/login", "/login/passkey", "/mfa", "/mfa/enrol", "/mfa/passkey", "/consent", "/logout", "/token", "/revoke", "/register", "/introspect", "/end_session", "/account", "/account/revoke", "/account/end",
		"/account/password", "/account/passkey", "/account/passkey/options", "/account/passkey/rename", "/account/passkey/remove", "/account/codes", "/forgot", "/signup", "/invitation"} // (the pages of a person's own way in: each is a form over a route of `sign`)
	for _, c := range []struct {
		name string
		m    *Identity
		want []string
	}{{"provider off", off, wantOff}, {"provider on", m, wantOn}} {
		want := slices.Clone(c.want)
		for _, p := range sign {
			want = append(want, c.m.cfg.Prefix+p)
		}
		slices.Sort(want)
		if got := publicPathsOf(c.m); !slices.Equal(got, want) {
			t.Errorf("%s:\n got %v\nwant %v", c.name, got, want)
		}
	}
	if n := len(publicRoutes(off)); n != 13 { // the twelve of its paths, and the document of the passkeys' other origins
		t.Errorf("provider off: %d public routes, want 13", n)
	}
	for _, d := range publicRoutes(m) { // the pair of the provider answers a script of a registered origin, and each reads the client's Authorization
		if d.ID == "token" || d.ID == "revoke" {
			if d.Path != "/"+d.ID || !d.Authorization || !d.CrossOrigin {
				t.Errorf("%s: %+v", d.ID, d)
			}
		}
	}
	for _, d := range publicRoutes(off) {
		if (d.ID == "token" || d.ID == "revoke") && (d.Path != off.cfg.Prefix+"/"+d.ID || !d.Authorization || d.CrossOrigin) {
			t.Errorf("provider off, %s: %+v", d.ID, d)
		}
	}
}

// OIDC Core 5.3: GET and POST /userinfo are two operations, each with its scope, and a token of a client that holds openid has both (Verify
// derives them: nothing is stored, so no list a client or a resource server reads holds one).
func TestUserinfoNeedsItsRouteScope(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	signed(t, m, "ann@example.com", goodPassword, true)
	h := userinfoApp(t, m, pool)
	c := newClient(t, pool, spaClient)
	scopeOf := func(out map[string]any) string { return fmt.Sprint(out["scope"]) }
	withOpenid := issued(t, m, c, "ann@example.com", "scope", "openid email")
	without := issued(t, m, c, "ann@example.com", "scope", "notes:read")
	for method, id := range map[string]string{"GET": "userinfo", "POST": "userinfo_post"} {
		if w := callUserinfo(h, method, withOpenid["access_token"].(string), ""); w.Code != http.StatusOK {
			t.Errorf("%s with openid: %d %s", method, w.Code, w.Body)
		}
		w := callUserinfo(h, method, without["access_token"].(string), "")
		if ch := w.Header().Get("WWW-Authenticate"); w.Code != http.StatusForbidden || !strings.Contains(ch, "insufficient_scope") || !strings.Contains(ch, "routes:"+id+`"`) {
			t.Errorf("%s without openid: %d %q", method, w.Code, ch)
		}
	}
	if s := scopeOf(withOpenid); strings.Contains(s, "routes:") {
		t.Errorf("the token response lists a route scope: %q", s)
	}
	p, err := m.Verify(t.Context(), withOpenid["access_token"].(string))
	if err != nil || !slices.Contains(p.Scopes, "routes:userinfo") || !slices.Contains(p.Scopes, "routes:userinfo_post") {
		t.Errorf("Verify: %v %v", p.Scopes, err)
	}
	if p, err = m.Verify(t.Context(), without["access_token"].(string)); err != nil || strings.Contains(strings.Join(p.Scopes, " "), "routes:") {
		t.Errorf("Verify of a token with no openid: %v %v", p.Scopes, err)
	}
	a := rs(t, pool, rsA)
	tok := issued(t, m, c, "ann@example.com", "scope", "openid", "resource", rsA)["access_token"].(string)
	if out := about(t, m, a, tok); out["active"] != true || strings.Contains(scopeOf(out), "routes:") || scopeOf(out) != "openid" {
		t.Errorf("introspection: %v", out)
	}
}

// docs/identity.md names the token and the revocation where each mode serves them, and nowhere promises them elsewhere: one address for each, the one the
// discovery document gives a client (RFC 8414, which RFC 7009 2 leaves the address to).
func TestThePageNamesTheTokenRoutesWhereTheyAre(t *testing.T) {
	t.Parallel()
	off := newModule(t, newDB(t, nil), nil)
	on, _, _ := pm(t)
	at := func(m *Identity) string {
		var out []string
		for _, p := range publicPathsOf(m) {
			if rest := strings.TrimPrefix(p, m.cfg.Prefix); rest == tokenPath || rest == revokePath {
				out = append(out, "`POST "+strings.Replace(p, m.cfg.Prefix, "{Prefix}", 1)+"`")
			}
		}
		return strings.Join(out, " and ")
	}
	want := fmt.Sprintf("Without an `Issuer` they are %s. With one they are %s, and there is nothing under the `Prefix`", at(off), at(on))
	for _, page := range []string{"../../docs/identity.md", "README.md"} {
		b, err := os.ReadFile(page)
		if err != nil {
			t.Fatal(err)
		}
		doc := string(b)
		if !strings.Contains(doc, want) {
			t.Errorf("%s does not say: %s", page, want)
		}
		for _, wrong := range []string{"{Prefix}/token", "{Prefix}/revoke"} {
			if n := strings.Count(doc, wrong); n != 1 {
				t.Errorf("%s names %s %d times, want the one sentence above", page, wrong, n)
			}
		}
	}
	a := newAgent(t, on)
	for path, want := range map[string]int{"/auth/revoke": http.StatusUnauthorized, "/revoke": http.StatusOK} {
		if got := a.do("POST", path, url.Values{"token": {"z0rt_none"}}).Code; got != want {
			t.Errorf("POST %s with an Issuer: %d, want %d", path, got, want)
		}
	}
}
