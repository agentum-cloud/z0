// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// W6-AF2 (z0-laws Session: authorize_honours_acr, acr_voluntary_under_openid, second_step_only_with_factor, p_story): acr_values is voluntary
// under openid (OpenID Core 3.1.2.1, 5.5.1.1 and 15.1; Calvin, round table 77) and necessary without it (RFC 9470 5). openid is the scopes the
// answer would carry (lead ruling 1). The tests are the Go-must list of tools/briefs/VERDICT-lean-w6-af2.md.

// advertised is the acr this server says it meets, as a relying party reads it: acr_values_supported of the discovery document, never a constant
// of the Go (RFC9470-5-2).
func advertised(t *testing.T, m *Identity) string {
	t.Helper()
	var d struct {
		ACR []string `json:"acr_values_supported"`
	}
	w := get(m, openidMetadataName)
	if err := json.Unmarshal(w.Body.Bytes(), &d); err != nil || len(d.ACR) != 1 || d.ACR[0] == "" {
		t.Fatalf("acr_values_supported: %v %s", err, w.Body)
	}
	return d.ACR[0]
}

// unmetAt says w is unmet_authentication_requirements at the registered address, with the state and no code.
func unmetAt(t *testing.T, name string, w interface{ Header() http.Header }) {
	t.Helper()
	u, _ := url.Parse(w.Header().Get("Location"))
	if u == nil || u.Scheme+"://"+u.Host+u.Path != cb || u.Query().Get("error") != "unmet_authentication_requirements" || u.Query().Get("state") != "st-1" || u.Query().Has("code") {
		t.Errorf("%s: want unmet_authentication_requirements at the client: %v", name, w.Header())
	}
}

// P1 (OIDC-Core-3.1.2.1-15, OIDC-Core-15.1-3, RFC9470-5-2; authorize_honours_acr (2)): under openid the advertised acr asked of a user with no
// factor is no error: the code, an ID token whose amr is the login's and that has no acr, and introspection with no acr.
func TestACRValuesAreVoluntaryUnderOpenID_P1_Spec_OIDC_Core_3_1_2_1(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	signed(t, m, "ann@example.com", goodPassword, true)
	c, rsa := oidcClient(t, pool, nil), rs(t, pool, rsA)
	a := newAgent(t, m)
	v, chal := pkce()
	code, w := a.code(c, "ann@example.com", chal, "scope", "openid notes:read", "resource", rsA, "acr_values", advertised(t, m))
	if code == "" || errorOf(w) != "" {
		t.Fatalf("no code: %d %v %s", w.Code, w.Header(), w.Body)
	}
	st, out, _ := a.token(exchange(code, v, c))
	if st != 200 {
		t.Fatalf("token %d %v", st, out)
	}
	if _, cl := claimsOf(t, out["id_token"].(string)); !reflect.DeepEqual(cl["amr"], []any{"pwd"}) || cl["acr"] != nil {
		t.Errorf("the ID token: %v", cl)
	}
	if got := about(t, m, rsa, out["access_token"].(string)); got["active"] != true || !reflect.DeepEqual(got["amr"], []any{"pwd"}) || got["acr"] != nil {
		t.Errorf("introspection: %v", got)
	}
}

// P2 (OIDC-Core-15.1-3, Core 5.5.1.1; second_step_only_with_factor): a user WITH a factor and a password session. prompt=none shows no page, so
// it gets the code with no acr; without prompt=none the second step is offered, and its code says the multi-factor acr.
func TestACRValuesUnderOpenIDOfferTheStepButNotToPromptNone_P2(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	uid := signed(t, m, "ann@example.com", goodPassword, true)
	c := oidcClient(t, pool, nil)
	a := newAgent(t, m)
	_, chal := pkce()
	if code, w := a.code(c, "ann@example.com", chal, "scope", "openid notes:read"); code == "" { // the session, and a grant of the scopes below
		t.Fatalf("no code: %d %v", w.Code, w.Header())
	}
	secret := factorOf(t, m, pool, uid, true) // after the session: its amr is pwd
	acr := advertised(t, m)
	v, chal := pkce()
	w := a.do("GET", authz(c, chal, "scope", "openid notes:read", "acr_values", acr, "prompt", "none"), nil)
	u, _ := url.Parse(w.Header().Get("Location"))
	if w.Code != http.StatusSeeOther || u == nil || u.Query().Get("code") == "" {
		t.Fatalf("prompt=none: %d %v", w.Code, w.Header())
	}
	st, out, _ := a.token(exchange(u.Query().Get("code"), v, c))
	if _, cl := claimsOf(t, s2(out["id_token"])); st != 200 || cl["acr"] != nil || !reflect.DeepEqual(cl["amr"], []any{"pwd"}) {
		t.Errorf("prompt=none: %d %v", st, cl)
	}
	v, chal = pkce()
	code := a.stepped(t, pool, a.do("GET", authz(c, chal, "scope", "openid notes:read", "acr_values", acr), nil), secret)
	st, out, _ = a.token(exchange(code, v, c))
	if _, cl := claimsOf(t, s2(out["id_token"])); st != 200 || cl["acr"] != acr || !slices.Contains(cl["amr"].([]any), any("mfa")) {
		t.Errorf("after the second step: %d %v", st, cl)
	}
}

// P3 (RFC9470-5-1; authorize_honours_acr (1) and (4)): without openid the multi-factor acr is necessary: a user with no factor gets
// unmet_authentication_requirements with the state, a user with a factor the second step.
func TestACRValuesWithoutOpenIDAreNecessary_P3_Spec_RFC9470_5(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	signed(t, m, "ann@example.com", goodPassword, true)
	bob := signed(t, m, "bob@example.com", goodPassword, true)
	c := newClient(t, pool, nil)
	acr := advertised(t, m)
	_, chal := pkce()
	unmetAt(t, "no factor", signedIn(t, m, c, "ann@example.com").do("GET", authz(c, chal, "acr_values", acr), nil))
	b := signedIn(t, m, c, "bob@example.com")
	secret := factorOf(t, m, pool, bob, true)
	if code := b.stepped(t, pool, b.do("GET", authz(c, chal, "acr_values", acr), nil), secret); code == "" {
		t.Error("a factor: no code after the second step")
	}
}

// G1 (lead ruling 1): openid is what is granted. A client that may not hold openid and asks it has a plain OAuth request, where the acr is
// necessary: a user with no factor gets unmet_authentication_requirements with the state.
func TestACRValuesOfARequestNotGrantedOpenIDAreNecessary_G1(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	signed(t, m, "ann@example.com", goodPassword, true)
	c := newClient(t, pool, nil) // its allowed scopes lack openid
	_, chal := pkce()
	unmetAt(t, "openid asked, not granted", signedIn(t, m, c, "ann@example.com").do("GET", authz(c, chal, "scope", "openid notes:read", "acr_values", advertised(t, m)), nil))
}

// G2 (lead ruling 2, RFC9470-5-1): values this server never meets are necessary without openid: unmet_authentication_requirements for a signed-in
// user, and for a visitor after the login page (never before it). Under openid they are voluntary: the code with no acr.
func TestUnknownACRValuesWithoutOpenIDAreUnmet_G2_Spec_RFC9470_5(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	signed(t, m, "ann@example.com", goodPassword, true)
	c := oidcClient(t, pool, nil)
	_, chal := pkce()
	a := signedIn(t, m, c, "ann@example.com")
	unmetAt(t, "signed in", a.do("GET", authz(c, chal, "acr_values", "urn:example:loa:high"), nil))
	visitor := newAgent(t, m)
	w := visitor.do("GET", authz(c, chal, "acr_values", "urn:example:loa:high"), nil)
	if !strings.HasPrefix(w.Header().Get("Location"), loginPath+"?request=") {
		t.Fatalf("a visitor: the login page first: %d %v", w.Code, w.Header())
	}
	if w = visitor.login(reqID(w), "ann@example.com", goodPassword); w.Code != http.StatusSeeOther {
		t.Fatalf("login: %d", w.Code)
	}
	unmetAt(t, "a visitor after the login", visitor.do("GET", w.Header().Get("Location"), nil))
	v, chal := pkce()
	code, w := a.code(c, "ann@example.com", chal, "scope", "openid notes:read", "acr_values", "1 2")
	st, out, _ := a.token(exchange(code, v, c))
	if _, cl := claimsOf(t, s2(out["id_token"])); code == "" || st != 200 || cl["acr"] != nil {
		t.Errorf("under openid: %q %d %v %v", code, st, w.Header(), cl)
	}
	if n := countWhere(t, pool, "token", "kind = 'code'"); n != 2 { // signedIn's and the openid one
		t.Errorf("%d codes", n)
	}
}

// Go-must 7: a voluntary acr skips no question of the rows of session. A row refusing a code from a session whose amr lacks mfa still sends a
// user with no factor to enrol under openid, never to a code.
func TestAVoluntaryACRStillAsksTheRows(t *testing.T) {
	t.Parallel()
	m, pool, through, first, second := reuseApp(t, needMFAFor)
	exec(t, pool, `UPDATE oauth_clients SET allowed_scopes = 'openid notes:read' WHERE client_id = $1`, second.id)
	y := signed(t, m, "y@example.com", goodPassword, true)
	ay := loggedIn(t, m, through, first, "y@example.com")
	_, chal := pkce()
	enrolPageOf(t, ay.do("GET", authz(second, chal, "scope", "openid notes:read", "acr_values", acrMFA), nil), http.StatusOK)
	if n := countWhere(t, pool, "token", `kind = 'code' AND client_id = $1 AND actor_id = $2`, second.id, y); n != 0 {
		t.Errorf("%d codes for the client the rows refuse", n)
	}
}

// p_story: a voluntary acr loosens nothing else: a login older than max_age, with prompt=none, is login_required.
func TestAVoluntaryACRKeepsMaxAge(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	signed(t, m, "ann@example.com", goodPassword, true)
	c := oidcClient(t, pool, nil)
	a := newAgent(t, m)
	_, chal := pkce()
	if code, w := a.code(c, "ann@example.com", chal, "scope", "openid notes:read"); code == "" {
		t.Fatalf("no code: %d %v", w.Code, w.Header())
	}
	exec(t, pool, `UPDATE token SET auth_time = auth_time - interval '1 hour' WHERE kind = 'browser'`)
	if w := a.do("GET", authz(c, chal, "scope", "openid notes:read", "acr_values", acrMFA, "prompt", "none", "max_age", "60"), nil); errorOf(w) != "login_required" {
		t.Errorf("a stale max_age: %d %v", w.Code, w.Header())
	}
}

// Low 1 of the Lean review: openid is judged on what the answer carries. A client narrowed between the request and the consent button has a plain
// OAuth request, where a user with no factor gets no code; and at the code, a grant that does not hold openid makes the code plain OAuth too.
func TestACodeThatLosesOpenIDKeepsTheACRNecessary(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	uid := signed(t, m, "ann@example.com", goodPassword, true)
	c := oidcClient(t, pool, nil)
	a := newAgent(t, m)
	_, chal := pkce()
	id := reqID(a.do("GET", authz(c, chal, "scope", "openid notes:read", "acr_values", acrMFA), nil))
	w := a.login(id, "ann@example.com", goodPassword)
	if w = a.do("GET", w.Header().Get("Location"), nil); w.Code != http.StatusOK {
		t.Fatalf("under openid, the consent page: %d %v", w.Code, w.Header())
	}
	exec(t, pool, `UPDATE oauth_clients SET allowed_scopes = 'notes:read' WHERE client_id = $1`, c.id)
	if w = a.do("POST", "/consent", a.consentForm(id, "approve")); !strings.HasPrefix(w.Header().Get("Location"), loginPath) || countWhere(t, pool, "token", "kind = 'code'") != 0 {
		t.Errorf("a client narrowed before the consent button: %d %v", w.Code, w.Header())
	}

	exec(t, pool, `UPDATE oauth_clients SET allowed_scopes = 'openid notes:read' WHERE client_id = $1`, c.id)
	bs := liveSession(t, m, uid)
	cl, _, err := m.client(appCtx(m), pool, c.id)
	if err != nil {
		t.Fatal(err)
	}
	if err := askAgain(func() error { return m.writeGrant(appCtx(m), bs, cl, []string{"notes:read"}, []string{apiRes}) }); err != nil {
		t.Fatal(err)
	}
	req := func(mfa bool) string {
		id, err := m.storeRequest(appCtx(m), areq{client: c.id, redirect: cb, scopes: []string{"notes:read", "openid"}, audience: []string{apiRes}, mfa: mfa}, nil)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	if _, err := m.issueCode(appCtx(m), req(true), bs); !errors.Is(err, errReauth) {
		t.Errorf("a code of a grant without openid, acrMFA asked of a password login: %v, want errReauth", err)
	}
	if _, err := m.issueCode(appCtx(m), req(false), bs); err != nil {
		t.Errorf("the same request without acr_values: %v", err)
	}
}
