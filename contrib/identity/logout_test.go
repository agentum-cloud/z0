// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

// OpenID Connect RP-Initiated Logout 1.0. Each test names its rows (OIDC-RPI-<section>-<n>).

const out = "https://app.example.com/out"

// logoutRig is a client with the address out registered, a user signed in at the agent, and the ID token of that login.
func logoutRig(t *testing.T, edit func(*cOpts)) (*Identity, *pgxpool.Pool, cfx, *agent, string) {
	t.Helper()
	m, pool, _ := pm(t)
	signed(t, m, "ann@example.com", goodPassword, true)
	c := oidcClient(t, pool, edit)
	exec(t, pool, `UPDATE oauth_clients SET post_logout_redirect_uris = $2::jsonb WHERE client_id = $1`, c.id, `["`+out+`","`+out+`?a=1","http://127.0.0.1:1/out"]`)
	tokens, a := oidcFlow(t, m, c, "ann@example.com")
	idt, _ := tokens["id_token"].(string)
	return m, pool, c, a, idt
}

func sessions(t *testing.T, pool *pgxpool.Pool) int {
	t.Helper()
	return countWhere(t, pool, "token", "kind = 'browser' AND deleted_at IS NULL")
}

func end(a *agent, kv ...string) *httptest.ResponseRecorder {
	q := url.Values{}
	for i := 0; i+1 < len(kv); i += 2 {
		q.Add(kv[i], kv[i+1])
	}
	return a.do("GET", endSessionPath+"?"+q.Encode(), nil)
}

// answer posts the question page's form as the browser would: every hidden field of it and the decision.
func answer(a *agent, decision string, kv ...string) *httptest.ResponseRecorder {
	f := url.Values{"csrf": {a.cookies[cookieCSRF]}, "decision": {decision}}
	for i := 0; i+1 < len(kv); i += 2 {
		f.Set(kv[i], kv[i+1])
	}
	return a.do("POST", logoutPath, f)
}

func asks(w *httptest.ResponseRecorder) bool {
	return w.Code == 200 && w.Header().Get("Location") == "" && strings.Contains(w.Body.String(), "Sign out?")
}

func signedOut(w *httptest.ResponseRecorder) bool {
	return w.Code == 200 && w.Header().Get("Location") == "" && strings.Contains(w.Body.String(), "You are signed out")
}

// Rows OIDC-RPI-2-1 (GET), 2-2, 2-5, 3-3, 3-4, 4-1 (twice is no error).
func TestALogoutWithTheHintOfThisSessionEndsItAtOnce_Spec_OIDC_RPI_2_4_3_3(t *testing.T) {
	t.Parallel()
	m, pool, c, a, idt := logoutRig(t, nil)
	w := end(a, "id_token_hint", idt, "post_logout_redirect_uri", out, "state", "x y&z=1", "client_id", c.id, "ui_locales", "fr-CA fr", "logout_hint", "ann")
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != out+"?state=x+y%26z%3D1" || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("%d %v", w.Code, w.Header())
	}
	if sessions(t, pool) != 0 || a.cookies[cookieSession] != "" {
		t.Fatal("the session is still there")
	}
	// again, signed out: the same answer for the operator's client; a registered address with a query keeps it; no state, none added
	if w := end(a, "id_token_hint", idt, "post_logout_redirect_uri", out+"?a=1"); w.Header().Get("Location") != out+"?a=1" {
		t.Errorf("%d %v", w.Code, w.Header())
	}
	if w := end(a, "id_token_hint", idt, "post_logout_redirect_uri", out+"?a=1", "state", "s"); w.Header().Get("Location") != out+"?a=1&state=s" {
		t.Errorf("%d %v", w.Code, w.Header())
	}
	for _, w := range []*httptest.ResponseRecorder{end(a, "id_token_hint", idt), end(a, "state", "s"), end(a)} {
		if !signedOut(w) {
			t.Errorf("%d %s", w.Code, w.Body)
		}
	}
	// a visitor who is nobody and a client anybody may register: the module's page, never a redirect
	exec(t, pool, `UPDATE oauth_clients SET source = 'dynamic' WHERE client_id = $1`, c.id)
	if w := end(newAgent(t, m), "id_token_hint", idt, "post_logout_redirect_uri", out); !signedOut(w) {
		t.Errorf("an open redirect: %d %v", w.Code, w.Header())
	}
	exec(t, pool, `UPDATE oauth_clients SET trusted = true, source = 'api' WHERE client_id = $1`, c.id)
	if w := end(newAgent(t, m), "id_token_hint", idt, "post_logout_redirect_uri", out); w.Header().Get("Location") != out {
		t.Errorf("trusted: %d %v", w.Code, w.Header())
	}
}

// Rows OIDC-RPI-2-4 and 3-1: the question, its CSRF token, yes and no.
func TestALogoutWithoutTheHintAsksFirst_Spec_OIDC_RPI_2_4_3_1(t *testing.T) {
	t.Parallel()
	_, pool, c, a, _ := logoutRig(t, nil)
	w := end(a, "post_logout_redirect_uri", out, "client_id", c.id, "state", "s")
	if !asks(w) || strings.Contains(w.Body.String(), `id="redirect_host"`) || sessions(t, pool) != 1 {
		t.Fatalf("%d %v %s", w.Code, w.Header(), w.Body)
	}
	for _, id := range []string{`id="submit_button"`, `id="deny_button"`, `name="post_logout_redirect_uri"`} {
		if !strings.Contains(w.Body.String(), id) {
			t.Errorf("the page lacks %s", id)
		}
	}
	if w := a.do("POST", logoutPath, url.Values{"decision": {"yes"}, "csrf": {strings.Repeat("a", 43)}}); w.Code != 400 || sessions(t, pool) != 1 {
		t.Errorf("a wrong csrf token: %d", w.Code)
	}
	if w := a.do("POST", logoutPath, url.Values{"decision": {"yes"}, "csrf": {a.cookies[cookieCSRF]}}, "Sec-Fetch-Site", "cross-site"); w.Code != 403 || sessions(t, pool) != 1 {
		t.Errorf("another site: %d", w.Code)
	}
	if w := answer(a, "no"); w.Code != 200 || !strings.Contains(w.Body.String(), "still signed in") || sessions(t, pool) != 1 {
		t.Errorf("no: %d %s", w.Code, w.Body)
	}
	if w := answer(a, "yes", "post_logout_redirect_uri", out, "client_id", c.id, "state", "s"); !signedOut(w) || sessions(t, pool) != 0 || a.cookies[cookieSession] != "" {
		t.Errorf("yes without a hint never redirects: %d %v", w.Code, w.Header())
	}
}

// Rows OIDC-RPI-2-2 and 2-4: a hint that is not of THIS session asks, and the page says where yes goes.
func TestAHintOfAnotherSessionOrUserAsks_Spec_OIDC_RPI_2_4(t *testing.T) {
	t.Parallel()
	m, pool, c, a, idt := logoutRig(t, nil)
	other := signed(t, m, "bob@example.com", goodPassword, true)
	_, claims := claimsOf(t, idt)
	for name, change := range map[string]map[string]any{"another session": {"sid": "x"}, "no sid": {"sid": nil}, "another user": {"sub": other}} {
		cl := map[string]any{}
		for k, v := range claims {
			cl[k] = v
		}
		for k, v := range change {
			cl[k] = v
		}
		hint := hintWith(t, m, cl, jwtTyp)
		w := end(a, "id_token_hint", hint, "post_logout_redirect_uri", out, "state", "s")
		if !asks(w) || !strings.Contains(w.Body.String(), "app.example.com") || sessions(t, pool) != 1 {
			t.Fatalf("%s: %d %v %s", name, w.Code, w.Header(), w.Body)
		}
	}
	// the answer carries the request again, and it is checked again: a field changed on the way ends nothing
	hint := hintFor(t, m, other, c.id, jwtTyp)
	if w := answer(a, "yes", "id_token_hint", hint, "post_logout_redirect_uri", "https://evil.example.com/"); w.Code != 400 || w.Header().Get("Location") != "" || sessions(t, pool) != 1 {
		t.Errorf("a changed field: %d %v", w.Code, w.Header())
	}
	if w := answer(a, "yes", "id_token_hint", hint, "post_logout_redirect_uri", out, "state", "s"); w.Code != 303 || w.Header().Get("Location") != out+"?state=s" || sessions(t, pool) != 0 {
		t.Errorf("yes: %d %v", w.Code, w.Header())
	}
	// an expired hint of this session is accepted (RP-Initiated Logout 2)
	tokens, a2 := oidcFlow(t, m, c, "ann@example.com")
	_, cl := claimsOf(t, s2(tokens["id_token"]))
	cl["exp"] = 1
	if w := end(a2, "id_token_hint", hintWith(t, m, cl, jwtTyp)); !signedOut(w) {
		t.Errorf("expired: %d %s", w.Code, w.Body)
	}
}

// Row OIDC-RPI-2-4: "this session" is one login, not one user and second: the hint of another browser session of the same user, signed in
// within the same second, asks.
func TestAHintOfAnotherSessionOfTheSameSecondAsks_Spec_OIDC_RPI_2_4(t *testing.T) {
	t.Parallel()
	m, pool, c, a, idt := logoutRig(t, nil)
	a2 := signedInFor(t, m, c, "ann@example.com")
	exec(t, pool, `UPDATE token t SET auth_time = date_trunc('second', f.auth_time)
		+ CASE WHEN f.auth_time - date_trunc('second', f.auth_time) < interval '0.5 second' THEN interval '0.9 second' ELSE interval '0.1 second' END
		FROM (SELECT id, auth_time FROM token WHERE kind = 'browser' ORDER BY created_at LIMIT 1) f WHERE t.kind = 'browser' AND t.id <> f.id`)
	if w := end(a2, "id_token_hint", idt); !asks(w) || sessions(t, pool) != 2 {
		t.Fatalf("the other session: %d sessions %d", w.Code, sessions(t, pool))
	}
	if w := end(a, "id_token_hint", idt); !signedOut(w) || sessions(t, pool) != 1 {
		t.Errorf("its own session: %d %s", w.Code, w.Body)
	}
}

// Rows OIDC-RPI-3-1 and RFC 9700 4.11.2: one rule for every redirect. A client anybody may register is followed only for the user its hint
// names, signed in here: not for a signed-in user a stranger sends the link to, not for a visitor, on the question page and on its answer.
func TestAClientAnybodyMayRegisterIsFollowedOnlyForItsOwnUser_Spec_RFC9700_4_11_2(t *testing.T) {
	t.Parallel()
	m, pool, c, a, idt := logoutRig(t, nil)
	stranger := hintFor(t, m, signed(t, m, "bob@example.com", goodPassword, true), c.id, jwtTyp)
	_, own := claimsOf(t, idt)
	own["sid"] = "an earlier login"
	earlier := hintWith(t, m, own, jwtTyp)
	exec(t, pool, `UPDATE oauth_clients SET source = 'dynamic', trusted = false WHERE client_id = $1`, c.id)
	kv := func(hint string) []string {
		return []string{"id_token_hint", hint, "post_logout_redirect_uri", out, "state", "s"}
	}
	named := func(w *httptest.ResponseRecorder) bool {
		return strings.Contains(w.Body.String(), `id="redirect_host"`)
	}
	// a signed-in user, a stranger's hint
	if w := end(a, kv(stranger)...); !asks(w) || named(w) {
		t.Errorf("the question names where it will not go: %d %s", w.Code, w.Body)
	}
	if w := answer(a, "yes", kv(stranger)...); !signedOut(w) || sessions(t, pool) != 0 {
		t.Errorf("a stranger's address: %d %v", w.Code, w.Header())
	}
	// the question, then the session ends elsewhere, then yes: a visitor who is nobody
	a2 := signedInFor(t, m, c, "ann@example.com")
	if w := end(a2, kv(earlier)...); !asks(w) || !named(w) {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	exec(t, pool, `UPDATE token SET deleted_at = now() WHERE kind = 'browser' AND deleted_at IS NULL`)
	if w := answer(a2, "yes", kv(earlier)...); !signedOut(w) {
		t.Errorf("a visitor on the answer: %d %v", w.Code, w.Header())
	}
	// the user the hint names
	a3 := signedInFor(t, m, c, "ann@example.com")
	if w := end(a3, kv(earlier)...); !asks(w) || !named(w) {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if w := answer(a3, "yes", kv(earlier)...); w.Header().Get("Location") != out+"?state=s" || sessions(t, pool) != 0 {
		t.Errorf("its own user: %d %v", w.Code, w.Header())
	}
}

// Rows OIDC-RPI-2-2, 2-3, 3-2, 4-1, RFC7519-7.2-1, RFC8725-3.8-1: every error is a page; nothing is ended and nobody is redirected.
func TestALogoutRequestThatFailsACheckEndsNothing_Spec_OIDC_RPI_3_2_4(t *testing.T) {
	t.Parallel()
	m, pool, c, a, idt := logoutRig(t, nil)
	other := oidcClient(t, pool, nil)
	parts := strings.Split(idt, ".")
	sig := []byte(parts[2])
	sig[10] ^= 1
	_, claims := claimsOf(t, idt)
	claims["iss"], claims["exp"] = "https://other.example.com", 1<<40
	wrongIssuer := hintWith(t, m, claims, jwtTyp)
	appToken, err := m.Sign(context.Background(), []byte(`{"iss":"https://id.example.com","sub":"x","aud":"`+c.id+`","at_hash":"h","auth_time":1}`), "at+jwt")
	if err != nil {
		t.Fatal(err)
	}
	for name, kv := range map[string][]string{
		"tampered":           {"id_token_hint", parts[0] + "." + parts[1] + "." + string(sig)},
		"not a token":        {"id_token_hint", "nonsense"},
		"wrong issuer":       {"id_token_hint", wrongIssuer},
		"an application jwt": {"id_token_hint", appToken},
		"two audiences":      {"id_token_hint", hintWith(t, m, map[string]any{"iss": "https://id.example.com", "sub": "x", "aud": []string{c.id, other.id}, "at_hash": "h", "auth_time": 1}, jwtTyp)},
		"another client_id":  {"id_token_hint", idt, "client_id", other.id},
		"unregistered":       {"id_token_hint", idt, "post_logout_redirect_uri", "https://evil.example.com/out"},
		"added query":        {"id_token_hint", idt, "post_logout_redirect_uri", out + "?b=2"},
		"another port":       {"id_token_hint", idt, "post_logout_redirect_uri", "http://127.0.0.1:2/out"},
		"a redirect_uri":     {"id_token_hint", idt, "post_logout_redirect_uri", cb},
		"unknown client":     {"id_token_hint", hintFor(t, m, "x", "gone", jwtTyp), "post_logout_redirect_uri", out},
		"another's address":  {"id_token_hint", hintFor(t, m, "x", other.id, jwtTyp), "post_logout_redirect_uri", out},
		"twice":              {"id_token_hint", idt, "state", "a", "state", "b"},
		"too long":           {"id_token_hint", idt, "state", strings.Repeat("s", maxAuthorizeQuery)},
	} {
		w := end(a, kv...)
		if w.Code != 400 || w.Header().Get("Location") != "" || len(w.Result().Cookies()) != 0 || sessions(t, pool) != 1 {
			t.Errorf("%s: %d %v sessions %d", name, w.Code, w.Header(), sessions(t, pool))
		}
	}
}

// Row OIDC-RPI-2-1: POST. A relying party posts from its own site, where the browser holds the Lax cookie back: the request goes on as a GET
// and nothing changes before that.
func TestAPostedLogoutGoesOnAsTheGet_Spec_OIDC_RPI_2_1(t *testing.T) {
	t.Parallel()
	_, pool, _, a, idt := logoutRig(t, nil)
	form := url.Values{"id_token_hint": {idt}, "post_logout_redirect_uri": {out}, "state": {"s"}}
	w := a.do("POST", endSessionPath, form, "Sec-Fetch-Site", "cross-site", "Origin", "https://app.example.com")
	loc := w.Header().Get("Location")
	if w.Code != 303 || !strings.HasPrefix(loc, endSessionPath+"?") || len(w.Result().Cookies()) != 0 || sessions(t, pool) != 1 {
		t.Fatalf("%d %v", w.Code, w.Header())
	}
	if w := a.do("GET", loc, nil); w.Header().Get("Location") != out+"?state=s" || sessions(t, pool) != 0 {
		t.Errorf("%d %v", w.Code, w.Header())
	}
}

// ownHost is the address of the application, its Issuer. The requests of the tests below reach it by another Host (example.com), as behind a proxy that
// changes it: what the browser sends as Origin is compared with the first and never with the second.
const ownHost = "https://id.example.com"

// Row OIDC-RPI-2-4: a POST that is not surely of a page of the application itself ends nothing and reads no cookie. It goes on as the GET, which asks.
func TestAPostedLogoutThatMayBeAnothersAsksFirst_Spec_OIDC_RPI_2_4(t *testing.T) {
	t.Parallel()
	_, pool, _, a, _ := logoutRig(t, nil)
	for name, hdr := range map[string][]string{
		"neither header":                      nil,
		"another site":                        {"Sec-Fetch-Site", "cross-site", "Origin", "https://app.example.com"},
		"another site with no Origin":         {"Sec-Fetch-Site", "cross-site"},
		"a sibling host":                      {"Sec-Fetch-Site", "same-site", "Origin", "https://shop.example.com"},
		"a sibling host with no Origin":       {"Sec-Fetch-Site", "same-site"},
		"no page at all":                      {"Sec-Fetch-Site", "none"},
		"a word no browser sends":             {"Sec-Fetch-Site", "Same-Origin"},
		"an old browser, a sibling host":      {"Origin", "https://shop.example.com"},
		"an old browser, the Host of the hop": {"Origin", "https://example.com"},
		"an old browser, no TLS":              {"Origin", "http://id.example.com"},
		"an old browser, another port":        {"Origin", ownHost + ":8443"},
		"a page of no origin":                 {"Origin", "null"},
		"same-origin of a page of no origin":  {"Sec-Fetch-Site", "same-origin", "Origin", "null"},
		"same-origin with another's Origin":   {"Sec-Fetch-Site", "same-origin", "Origin", "https://evil.example"},
		"another site with our Origin":        {"Sec-Fetch-Site", "cross-site", "Origin", ownHost},
	} {
		w := a.do("POST", endSessionPath, url.Values{"state": {"s"}}, hdr...)
		if w.Code != 303 || w.Header().Get("Location") != endSessionPath+"?state=s" || len(w.Result().Cookies()) != 0 || sessions(t, pool) != 1 {
			t.Fatalf("%s: %d %v, %d sessions", name, w.Code, w.Header(), sessions(t, pool))
		}
		if w = a.do("GET", w.Header().Get("Location"), nil); !asks(w) || sessions(t, pool) != 1 {
			t.Fatalf("%s, as the GET: %d %s", name, w.Code, w.Body)
		}
	}
	// a GET is never enough, whoever sends it: a link and an address typed look the same
	if w := a.do("GET", endSessionPath, nil, "Sec-Fetch-Site", "same-origin", "Origin", ownHost); !asks(w) || sessions(t, pool) != 1 {
		t.Errorf("a GET of the same origin: %d %s", w.Code, w.Body)
	}
}

// The button of the application's own page ends the session with no question. Where the browser goes then is judged as ever (dest), whatever the hint names.
func TestAPostOfTheApplicationItselfSignsOutAtOnce(t *testing.T) {
	t.Parallel()
	m, pool, c, a, idt := logoutRig(t, nil)
	bob := hintFor(t, m, signed(t, m, "bob@example.com", goodPassword, true), c.id, jwtTyp)
	same := []string{"Sec-Fetch-Site", "same-origin", "Origin", ownHost}
	form := func(hint string) url.Values {
		return url.Values{"id_token_hint": {hint}, "post_logout_redirect_uri": {out}, "state": {"s"}}
	}
	// a request that is not valid is an error of the page, as at the GET, and ends nothing
	if w := a.do("POST", endSessionPath, form("nonsense"), same...); w.Code != 400 || w.Header().Get("Location") != "" || sessions(t, pool) != 1 {
		t.Fatalf("a hint that is none: %d %v", w.Code, w.Header())
	}
	exec(t, pool, `UPDATE oauth_clients SET source = 'dynamic', trusted = false WHERE client_id = $1`, c.id) // followed only for the user its hint names
	for _, tc := range []struct {
		name string
		hdr  []string
		form url.Values
		to   string // "" for the module's own page
	}{
		{"both headers", same, url.Values{}, ""},
		{"an old browser", []string{"Origin", ownHost}, url.Values{}, ""},
		{"no Origin", same[:2], url.Values{}, ""},
		{"an address with no hint", same, url.Values{"post_logout_redirect_uri": {out}, "client_id": {c.id}}, ""},
		{"a hint of another user", same, form(bob), ""},
		{"a hint of another session of the user", same, form(idt), out + "?state=s"},
	} {
		b := a
		if tc.name != "both headers" {
			b = signedInFor(t, m, c, "ann@example.com")
		}
		w := b.do("POST", endSessionPath, tc.form, tc.hdr...)
		if sessions(t, pool) != 0 || b.cookies[cookieSession] != "" || w.Header().Get("Location") != tc.to || tc.to == "" && !signedOut(w) {
			t.Fatalf("%s: %d %v, %d sessions\n%s", tc.name, w.Code, w.Header(), sessions(t, pool), w.Body)
		}
	}
	if w := a.do("POST", endSessionPath, url.Values{}, same...); !signedOut(w) {
		t.Errorf("signing out twice: %d %s", w.Code, w.Body)
	}
}

// Rows OIDC-RPI-2.1-1 and OIDC-BCL-2.7: discovery names the endpoint; a logout keeps the refresh token a client holds with offline_access, and a
// client without that scope has none to revoke.
func TestALogoutKeepsOfflineTokens_Spec_OIDC_BCL_2_7(t *testing.T) {
	t.Parallel()
	m, _, c, _, _ := logoutRig(t, nil)
	var md map[string]any
	if err := json.Unmarshal(get(m, "/.well-known/openid-configuration").Body.Bytes(), &md); err != nil || md["end_session_endpoint"] != "https://id.example.com/end_session" {
		t.Fatalf("%v %v", err, md["end_session_endpoint"])
	}
	offline, a2 := oidcFlow(t, m, c, "ann@example.com", "scope", "openid offline_access")
	refresh, _ := offline["refresh_token"].(string)
	online, _ := oidcFlow(t, m, c, "ann@example.com")
	if refresh == "" || online["refresh_token"] != nil {
		t.Fatalf("%v %v", offline, online)
	}
	if w := end(a2, "id_token_hint", s2(offline["id_token"])); !signedOut(w) {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	st, body, _ := a2.token(url.Values{"grant_type": {"refresh_token"}, "refresh_token": {refresh}, "client_id": {c.id}})
	if st != 200 {
		t.Errorf("the offline refresh token after a logout: %d %v", st, body)
	}
}
