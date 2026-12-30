// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/identity/internal/jose"
)

// Each test names the requirements it checks by section (OIDC-Core-<section>-<n>, OIDC-Disc-…, RFC8725-…).

// oidcClient is a client that may ask for openid and email.
func oidcClient(t *testing.T, pool *pgxpool.Pool, edit func(*cOpts)) cfx {
	return newClient(t, pool, func(o *cOpts) {
		o.scopes = "openid email notes:read offline_access"
		if edit != nil {
			edit(o)
		}
	})
}

// claimsOf decodes the payload of a compact JWS without checking anything.
func claimsOf(t *testing.T, jws string) (header, claims map[string]any) {
	t.Helper()
	parts := strings.Split(jws, ".")
	if len(parts) != 3 {
		t.Fatalf("not a JWS: %q", jws)
	}
	for i, dst := range []*map[string]any{&header, &claims} {
		b, err := base64.RawURLEncoding.DecodeString(parts[i])
		if err != nil || json.Unmarshal(b, dst) != nil {
			t.Fatalf("part %d of the JWS: %v", i, err)
		}
	}
	return header, claims
}

// verifiedBy checks the signature of jws against the keys of the JWKS the module serves (what an RP does with jwks_uri).
func verifiedBy(t *testing.T, m *Identity, jws string, algs ...string) bool {
	t.Helper()
	w := get(m, "/.well-known/jwks.json")
	set, err := jose.ParseJWKS(w.Body.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = set.Verify(jws, algs...)
	return err == nil
}

// oidcFlow runs the code flow with scope "openid email" and returns the token answer and the browser (which holds the session).
func oidcFlow(t *testing.T, m *Identity, c cfx, email string, extra ...string) (map[string]any, *agent) {
	t.Helper()
	a := newAgent(t, m)
	v, chal := pkce()
	code, w := a.code(c, email, chal, append([]string{"scope", "openid email"}, extra...)...)
	if code == "" {
		t.Fatalf("no code: %d %v", w.Code, w.Header())
	}
	st, out, _ := a.token(exchange(code, v, c))
	if st != 200 {
		t.Fatalf("token %d %v", st, out)
	}
	return out, a
}

// Rows OIDC-Core-2-1 to 2-10, 3.1.3.3-2, 3.1.3.6-1, 5.7-1, RFC7519-12-1, RFC8725-3.9-1: the ID token of a code redemption.
func TestTheIDTokenOfTheCodeFlow_Spec_OIDC_Core_2_3_1_3(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	uid := signed(t, m, "ann@example.com", goodPassword, true)
	c := oidcClient(t, pool, nil)
	before := time.Now().Add(-2 * time.Second)
	out, _ := oidcFlow(t, m, c, "ann@example.com", "nonce", "n-0S6")
	idt, _ := out["id_token"].(string)
	if idt == "" {
		t.Fatalf("no id_token: %v", out)
	}
	h, cl := claimsOf(t, idt)
	if len(h) != 3 || h["alg"] != "RS256" || h["kid"] == "" || h["typ"] != "JWT" { // OIDC-Core-2-10: no jku, jwk, x5c, x5u
		t.Errorf("header %v", h)
	}
	if !verifiedBy(t, m, idt, "RS256") { // OIDC-Core-3.1.3.3-2: verifies with the JWKS
		t.Error("the ID token does not verify with the JWKS")
	}
	if cl["iss"] != "https://id.example.com" || cl["sub"] != uid || cl["aud"] != c.id || cl["nonce"] != "n-0S6" {
		t.Errorf("claims %v", cl)
	}
	iat, exp, at := int64(cl["iat"].(float64)), int64(cl["exp"].(float64)), int64(cl["auth_time"].(float64))
	if exp-iat != 600 || iat < before.Unix() || iat > time.Now().Unix()+1 || at > iat || at < before.Unix() { // OIDC-Core-2-4, 2-5
		t.Errorf("iat %d exp %d auth_time %d", iat, exp, at)
	}
	sum := sha256.Sum256([]byte(out["access_token"].(string)))
	if cl["at_hash"] != base64.RawURLEncoding.EncodeToString(sum[:16]) { // OIDC-Core-3.1.3.6-1
		t.Errorf("at_hash %v", cl["at_hash"])
	}
	if am, _ := cl["amr"].([]any); len(am) != 1 || am[0] != "pwd" {
		t.Errorf("amr %v", cl["amr"])
	}
	for _, k := range []string{"email", "email_verified", "azp", "acr", "name"} { // RFC7519-12-1, OIDC-Core-2-8: nothing but what is true and needed
		if _, ok := cl[k]; ok {
			t.Errorf("the ID token holds %s", k)
		}
	}
	if len(cl) != 10 {
		t.Errorf("claims %v", cl)
	}
	// OIDC-Core-2-2, 5.7-1: the sub is the same after another login, and 255 ASCII characters at most
	_, cl2 := claimsOf(t, mustID(t, m, c, "ann@example.com"))
	if cl2["sub"] != uid || len(uid) > 255 {
		t.Errorf("sub %v %v", cl2["sub"], uid)
	}
}

func mustID(t *testing.T, m *Identity, c cfx, email string, extra ...string) string {
	t.Helper()
	out, _ := oidcFlow(t, m, c, email, extra...)
	return out["id_token"].(string)
}

// Row OIDC-Core-2-6: the nonce is the one of the authorization request; the token request cannot change it. No nonce, none in the token.
// Row OIDC-Core-3.1.3.2-4: a request without openid gets no ID token.
func TestTheNonceIsTheRequestsAndNoIDTokenComesWithoutOpenID_Spec_OIDC_Core_2_6(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	signed(t, m, "ann@example.com", goodPassword, true)
	c := oidcClient(t, pool, nil)
	a := newAgent(t, m)
	v, chal := pkce()
	code, _ := a.code(c, "ann@example.com", chal, "scope", "openid", "nonce", "n-1")
	f := exchange(code, v, c)
	f.Set("nonce", "n-2")
	_, out, _ := a.token(f)
	if _, cl := claimsOf(t, out["id_token"].(string)); cl["nonce"] != "n-1" {
		t.Errorf("the nonce %v", cl["nonce"])
	}
	if _, cl := claimsOf(t, mustID(t, m, c, "ann@example.com")); cl["nonce"] != nil {
		t.Errorf("a nonce came from nowhere: %v", cl["nonce"])
	}
	b := newAgent(t, m)
	v, chal = pkce()
	code, _ = b.code(c, "ann@example.com", chal, "scope", "notes:read")
	if _, out, _ = b.token(exchange(code, v, c)); out["id_token"] != nil || out["access_token"] == nil {
		t.Errorf("an OAuth request got an ID token: %v", out)
	}
	// an error of the request: an error at the registered address of a static client for the signed-in user, after the login
	// page for a visitor
	long := authz(c, chal, "scope", "openid", "nonce", strings.Repeat("n", 513))
	if got := get(m, long); got.Code != http.StatusSeeOther || !strings.HasPrefix(got.Header().Get("Location"), loginPath+"?request=") {
		t.Errorf("a nonce of 513 bytes, a visitor: %d %v", got.Code, got.Header())
	}
	if got := a.do("GET", long, nil); got.Code != http.StatusSeeOther || errorOf(got) != "invalid_request" {
		t.Errorf("a nonce of 513 bytes, signed in: %d %v", got.Code, got.Header())
	}
}

// Rows OIDC-Core-10.1-1, OIDC-Core-2-9, OIDC-Reg-2-6, RFC8725-3.1, 3.2 and RFC7519-8-1: the algorithm of the client; none and HMAC never.
func TestTheAlgorithmOfAClientAndNeverNoneOrHMAC_Spec_OIDC_Reg_2_6_RFC8725_3_2(t *testing.T) {
	t.Parallel()
	pool := newDB(t, nil)
	m := provider(t, pool, "https://id.example.com", WithSigningAlgorithms("ES256", "RS256"))
	m.grantsBy(&asker{kinds: map[z0.Kind]bool{z0.KindPerson: true}})
	signed(t, m, "ann@example.com", goodPassword, true)
	plain := oidcClient(t, pool, nil) // registered no algorithm: RS256, although ES256 is the module's first
	es := oidcClient(t, pool, nil)
	exec(t, pool, `UPDATE oauth_clients SET id_token_alg = 'ES256' WHERE client_id = $1`, es.id)
	if h, _ := claimsOf(t, mustID(t, m, plain, "ann@example.com")); h["alg"] != "RS256" {
		t.Errorf("a client with no alg: %v", h)
	}
	idt := mustID(t, m, es, "ann@example.com")
	if h, _ := claimsOf(t, idt); h["alg"] != "ES256" || !verifiedBy(t, m, idt, "ES256") || verifiedBy(t, m, idt, "RS256") {
		t.Errorf("the ES256 client: %v", h)
	}
	// the registration refuses what is not signed: none, HS256, an unknown one, a number, and a document names RS256 only
	for _, v := range []any{"none", "HS256", "PS256", "ES512", 5, true, []string{"RS256"}} {
		if _, err := m.checkMeta(map[string]any{"redirect_uris": []any{cb}, "id_token_signed_response_alg": v}, false); err == nil || err.code != "invalid_client_metadata" {
			t.Errorf("id_token_signed_response_alg %v: %v", v, err)
		}
	}
	if rm, err := m.checkMeta(map[string]any{"redirect_uris": []any{cb}, "id_token_signed_response_alg": "ES256"}, false); err != nil || rm.idAlg != "ES256" {
		t.Errorf("ES256 is supported here: %+v %v", rm, err)
	}
	if _, err := m.checkMeta(map[string]any{"redirect_uris": []any{cb}, "client_name": "x", "id_token_signed_response_alg": "ES256"}, true); err == nil {
		t.Error("a document that asks for ES256 is refused: its client has no column for it")
	}
	// the Hook of the client refuses the same (an API write), the module without ES256 refuses ES256
	hook := OAuthClient{algs: []string{"RS256"}}.Hook()
	rec := map[string]any{"redirect_uris": []any{cb}, "allowed_scopes": "", "token_endpoint_auth_method": authNone, "id_token_alg": "ES256", "pkce_required": true, "signup_mode": signupModeClosed}
	if err := hook(context.Background(), z0.Request{Op: z0.OpCreate, Kind: z0.KindPerson, Actor: "x"}, rec); err == nil {
		t.Error("the Hook let a client name an algorithm the module does not sign with")
	}
	// a JSON null is a member that is not there (RFC 7591 2); the Hook judges a value only when it names one, and only when it knows the algorithms
	if rm, err := m.checkMeta(map[string]any{"redirect_uris": []any{cb}, "id_token_signed_response_alg": nil}, false); err != nil || rm.idAlg != "" {
		t.Errorf("null: %+v %v", rm, err)
	}
	ctx := context.Background()
	for _, tc := range []struct {
		algs  []string
		alg   string
		wants bool // the write is let through
	}{{[]string{"RS256"}, "", true}, {[]string{"RS256"}, "RS256", true}, {nil, "ES256", true}, {[]string{"RS256", "ES256"}, "ES256", true}, {[]string{"RS256"}, "none", false}} {
		rec := map[string]any{"redirect_uris": []any{cb}, "allowed_scopes": "", "token_endpoint_auth_method": authNone, "id_token_alg": tc.alg, "pkce_required": true, "signup_mode": signupModeClosed}
		if err := (OAuthClient{algs: tc.algs}).Hook()(ctx, z0.Request{Op: z0.OpCreate, Kind: z0.KindPerson, Actor: "x"}, rec); (err == nil) != tc.wants {
			t.Errorf("Hook with %v and %q: %v", tc.algs, tc.alg, err)
		}
	}
	// a configuration without RS256 does not start (Discovery 3: RS256 MUST be included)
	if _, err := New(context.Background(), pool, Config{Prefix: "/auth", Resource: "https://api.example.com", Issuer: "https://id.example.com"}, WithSigningAlgorithms("ES256")); err == nil || !strings.Contains(err.Error(), "RS256") {
		t.Errorf("an ES256-only configuration: %v", err)
	}
}

// Rows OIDC-Core-3.1.2.1-6 to -11, OIDC-Core-15.1-2, OIDC-Core-15.1-4, RFC 9700 4.11.2: prompt and max_age.
func TestPromptAndMaxAge_Spec_OIDC_Core_3_1_2_1(t *testing.T) {
	t.Parallel()
	m, pool, ask := pm(t)
	signed(t, m, "ann@example.com", goodPassword, true)
	c := oidcClient(t, pool, nil)
	trusted := oidcClient(t, pool, func(o *cOpts) { o.trusted = true })
	_, chal := pkce()
	scope := []string{"scope", "openid"}
	redirectError := func(w *httptest.ResponseRecorder) (string, url.Values) {
		u, _ := url.Parse(w.Header().Get("Location"))
		if u == nil || w.Code != http.StatusSeeOther || !strings.HasPrefix(w.Header().Get("Location"), cb) {
			return "", nil
		}
		return u.Query().Get("error"), u.Query()
	}
	// prompt=none, nobody signed in: a client the operator made (static) or trusts gets login_required (with state and iss); an api, dynamic or
	// trusted-by-nobody client an error page and no redirect (the OpenID conformance client must be one of the first kind)
	a := newAgent(t, m)
	for name, cl := range map[string]cfx{"static": c, "trusted": trusted, "trusted and dynamic": oidcClient(t, pool, func(o *cOpts) { o.source, o.trusted = sourceDynamic, true })} {
		if e, q := redirectError(a.do("GET", authz(cl, chal, append(scope, "prompt", "none")...), nil)); e != "login_required" || q.Get("state") != "st-1" || q.Get("iss") != "https://id.example.com" {
			t.Errorf("%s client, no session: %q %v", name, e, q)
		}
	}
	for _, src := range []string{sourceAPI, sourceDynamic} {
		other := oidcClient(t, pool, func(o *cOpts) { o.source = src })
		w := a.do("GET", authz(other, chal, append(scope, "prompt", "none")...), nil)
		if w.Code != 400 || w.Header().Get("Location") != "" || !strings.Contains(w.Body.String(), "login_required") {
			t.Errorf("a %s client, no session: %d %v (a visitor is never redirected to an address a registrant chose)", src, w.Code, w.Header())
		}
	}
	// prompt=none with a session and no consent: consent_required at the address (the user is signed in); the question is asked of nobody and no page shown
	b := signedInFor(t, m, trusted, "ann@example.com") // a session, and the trusted client's consent
	if e, _ := redirectError(b.do("GET", authz(c, chal, append(scope, "prompt", "none")...), nil)); e != "consent_required" {
		t.Errorf("session, no consent: %q", e)
	}
	n := ask.n.Load()
	// the same client after the user consented: a code, with no page
	b.consent(reqID(b.do("GET", authz(c, chal, scope...), nil)), "approve")
	w := b.do("GET", authz(c, chal, append(scope, "prompt", "none")...), nil)
	if u, _ := url.Parse(w.Header().Get("Location")); u == nil || u.Query().Get("code") == "" || w.Body.Len() != 0 {
		t.Errorf("session and consent: %d %v", w.Code, w.Header())
	}
	_ = n
	// the values: none with another, an unknown one, twice: refused as invalid requests, at the address of a static client for a signed-in user;
	// for a visitor a page when a copy holds none (no login page for prompt=none), the login page first otherwise
	for _, p := range []string{"none login", "none consent", "none select_account", "bogus", "login none"} {
		if e, q := redirectError(b.do("GET", authz(c, chal, append(scope, "prompt", p)...), nil)); e != "invalid_request" || q.Get("state") != "st-1" {
			t.Errorf("prompt %q, signed in: %q %v", p, e, q)
		}
		w := a.do("GET", authz(c, chal, append(scope, "prompt", p)...), nil)
		if strings.Contains(p, "none") && (w.Code != 400 || w.Header().Get("Location") != "") {
			t.Errorf("prompt %q, a visitor: %d %v", p, w.Code, w.Header())
		} else if !strings.Contains(p, "none") && !strings.HasPrefix(w.Header().Get("Location"), loginPath+"?request=") {
			t.Errorf("prompt %q, a visitor: want the login page: %d %v", p, w.Code, w.Header())
		}
	}
	if e, _ := redirectError(b.do("GET", authz(c, chal, append(scope, "prompt", "login", "max_age", "5")...)+"&prompt=none", nil)); e != "invalid_request" {
		t.Errorf("prompt twice: %q", e)
	}
	// prompt=login and select_account: a signed-in user is asked to sign in again, and the consent route cannot be used to skip it
	for _, p := range []string{"login", "select_account", "login consent"} {
		w := b.do("GET", authz(c, chal, append(scope, "prompt", p)...), nil)
		id := reqID(w)
		if !strings.HasPrefix(w.Header().Get("Location"), "/login") {
			t.Fatalf("prompt %s: %v", p, w.Header())
		}
		if skip := b.do("GET", "/consent?request="+url.QueryEscape(id), nil); !strings.HasPrefix(skip.Header().Get("Location"), "/login") {
			t.Errorf("prompt %s: the consent page was reached without the login: %d %v", p, skip.Code, skip.Header())
		}
		if skip := b.do("POST", "/consent", url.Values{"request": {id}, "csrf": {b.cookies[cookieCSRF]}, "decision": {"approve"}}); !strings.HasPrefix(skip.Header().Get("Location"), "/login") {
			t.Errorf("prompt %s: a code without the login: %d %v", p, skip.Code, skip.Header())
		}
		if login := b.login(id, "ann@example.com", goodPassword); login.Code != 303 {
			t.Fatalf("the login: %d", login.Code)
		}
	}
	// prompt=consent: the page again although a grant covers it, a trusted client's too; the code after the click
	for _, cl := range []cfx{c, trusted} {
		w := b.do("GET", authz(cl, chal, append(scope, "prompt", "consent")...), nil)
		id := reqID(w)
		if page := b.do("GET", w.Header().Get("Location"), nil); page.Code != 200 || !strings.Contains(page.Body.String(), "deny_button") {
			t.Errorf("prompt=consent: no page: %d %v", page.Code, page.Header())
		}
		if final := b.do("POST", "/consent", b.consentForm(id, "approve")); !strings.Contains(final.Header().Get("Location"), "code=") {
			t.Errorf("prompt=consent after the click: %v", final.Header())
		}
	}
	// max_age: a login older than it is asked again (the session is made old), a younger one is not; 0 is prompt=login; no number is a request error
	exec(t, pool, `UPDATE token SET auth_time = now() - interval '100 seconds' WHERE kind = 'browser'`)
	for _, tc := range []struct {
		age   string
		login bool
	}{{"50", true}, {"500", false}, {"0", true}, {"4294967296", false}} {
		w := b.do("GET", authz(trusted, chal, append(scope, "max_age", tc.age)...), nil)
		if got := strings.HasPrefix(w.Header().Get("Location"), "/login"); got != tc.login {
			t.Errorf("max_age %s: login %v, %v", tc.age, got, w.Header())
		}
	}
	for _, bad := range []string{"-1", "x", "1.5", "99999999999", "1e3", " 5"} {
		if e, _ := redirectError(b.do("GET", authz(c, chal, append(scope, "max_age", bad)...), nil)); e != "invalid_request" {
			t.Errorf("max_age %q: %q", bad, e)
		}
	}
	// response_mode other than query
	for _, rm := range []string{"fragment", "form_post"} {
		if e, _ := redirectError(b.do("GET", authz(c, chal, append(scope, "response_mode", rm)...), nil)); e != "invalid_request" {
			t.Errorf("response_mode %s: %q", rm, e)
		}
	}
	// parameters that are ignored (OIDC-Core-3.1.2.1-5, -12, -14, -15, 5.5-1, 3.1.2.2-3): the flow is the same
	for _, kv := range [][]string{{"display", "popup"}, {"ui_locales", "fr-CA fr en"}, {"claims_locales", "fr"}, {"login_hint", "a@b.example"}, {"claims", `{"id_token":{"sub":{"value":"someone-else"}}}`}, {"foo", "bar"}} {
		w := b.do("GET", authz(trusted, chal, append(scope, kv...)...), nil)
		if !strings.Contains(w.Header().Get("Location"), "code=") {
			t.Errorf("%s is not ignored: %d %v", kv[0], w.Code, w.Header())
		}
	}
}

// The consume of a request is rolled back and refused when the session is not the one the request allows: the last guard, under proceed and
// consentSubmit. The session is read again inside the transaction: what the caller holds (here a lie) is not used for the judgement.
func TestACodeIsNeverIssuedToAStaleLoginOrAnotherUser(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	uid := signed(t, m, "ann@example.com", goodPassword, true)
	c := oidcClient(t, pool, func(o *cOpts) { o.trusted = true })
	b := signedInFor(t, m, c, "ann@example.com")
	_, chal := pkce()
	zero := 0.0
	ctx := appCtx(m)                                                                                                                                // the issue asks the rows of session: the context of the app, as the module's code has it
	lie := bsession{actor: "someone-else", kind: z0.KindPerson, authTime: time.Now().Add(time.Hour), digest: z0.DigestOf(b.cookies[cookieSession])} // a fresh login of another user
	id, err := m.storeRequest(ctx, areq{client: c.id, redirect: cb, scopes: []string{"openid"}, audience: []string{apiRes}, challenge: chal}, &zero)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.issueCode(ctx, id, lie); !errors.Is(err, errReauth) { // the row's login is older than the instant the request was made
		t.Errorf("a login older than the request allows: %v", err)
	}
	if _, found, _ := m.peekRequest(ctx, id); !found {
		t.Error("the refusal consumed the request")
	}
	id, _ = m.storeRequest(ctx, areq{client: c.id, redirect: cb, scopes: []string{"openid"}, audience: []string{apiRes}, challenge: chal, hintSub: "someone-else"}, nil)
	if _, err := m.issueCode(ctx, id, lie); !errors.Is(err, errReauth) { // the row's user is ann, whatever the caller says
		t.Errorf("another user than the hint: %v", err)
	}
	id, _ = m.storeRequest(ctx, areq{client: c.id, redirect: cb, scopes: []string{"openid"}, audience: []string{apiRes}, challenge: chal, hintSub: uid}, nil)
	if _, err := m.issueCode(ctx, id, lie); err != nil { // the control: the row's user is the hint's and nothing else is asked
		t.Errorf("the hint's own user: %v", err)
	}
}

// A module that is not a provider has no /userinfo: the path is the application's.
func TestWithoutTheProviderThereIsNoUserinfo(t *testing.T) {
	t.Parallel()
	pool := newDB(t, nil)
	m := newModule(t, pool, nil)
	uid := signed(t, m, "ann@example.com", goodPassword, true)
	login, err := m.loginPair(appCtx(m), uid, storedHash(t, m.pool, uid), "pwd")
	if err != nil {
		t.Fatal(err)
	}
	if w := callUserinfo(userinfoApp(t, m, pool), "GET", login.access, ""); w.Code != 404 {
		t.Errorf("/userinfo without the provider: %d %s", w.Code, w.Body)
	}
}

// A login's token that holds the scope openid (an application that declares it) is still not an OpenID access token: only a client's is.
func TestAnAccessTokenOfALoginIsNotForUserinfo_Spec_OIDC_Core_5_3_5(t *testing.T) {
	t.Parallel()
	pool := newDB(t, nil)
	m := provider(t, pool, "https://id.example.com", WithScopes("openid", "email"))
	uid := signed(t, m, "ann@example.com", goodPassword, true)
	h := userinfoApp(t, m, pool)
	login, err := m.loginPair(appCtx(m), uid, storedHash(t, m.pool, uid), "pwd")
	if err != nil {
		t.Fatal(err)
	}
	// the premise: the login's row holds openid (the mint's ceiling); the Principal of a login names no scope
	var n int
	if err := pool.QueryRow(context.Background(), `SELECT count(*) FROM token WHERE actor_id = $1 AND 'openid' = ANY(string_to_array(scopes, ' '))`, uid).Scan(&n); err != nil || n == 0 {
		t.Fatalf("the premise: %d %v", n, err)
	}
	if p, err := m.Verify(context.Background(), login.access); err != nil || len(p.Scopes) != 0 {
		t.Fatalf("the premise: %+v %v", p, err)
	}
	if w := callUserinfo(h, "GET", login.access, ""); w.Code != 403 {
		t.Errorf("a login's token with openid: %d %s", w.Code, w.Body)
	}
}

// signedInFor signs ann in through the flow of client c (so the client's grant exists when it is trusted) and returns the browser.
func signedInFor(t *testing.T, m *Identity, c cfx, email string) *agent {
	t.Helper()
	a := newAgent(t, m)
	_, chal := pkce()
	if code, w := a.code(c, email, chal, "scope", "openid"); code == "" {
		t.Fatalf("no session: %d %v", w.Code, w.Header())
	}
	return a
}

// Rows OIDC-Core-3.1.2.1-13, 3.1.2.2-2, RFC8725-3.1, 3.8, 3.9, RFC7519-4-1: id_token_hint is validated; another user is an error, never a code.
func TestTheIDTokenHint_Spec_OIDC_Core_3_1_2_1_RFC8725(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	annID := signed(t, m, "ann@example.com", goodPassword, true)
	signed(t, m, "bob@example.com", goodPassword, true)
	c := oidcClient(t, pool, func(o *cOpts) { o.trusted = true })
	other := oidcClient(t, pool, func(o *cOpts) { o.trusted = true })
	hint, ann := oidcFlow(t, m, c, "ann@example.com")
	idt := hint["id_token"].(string)
	_, chal := pkce()
	try := func(a *agent, token string, extra ...string) *httptest.ResponseRecorder {
		return a.do("GET", authz(c, chal, append([]string{"scope", "openid", "id_token_hint", token}, extra...)...), nil)
	}
	hasCode := func(w *httptest.ResponseRecorder) bool { return strings.Contains(w.Header().Get("Location"), "code=") }
	// the hint of the user who is signed in: a code
	if w := try(ann, idt); !hasCode(w) {
		t.Errorf("the right user: %d %v", w.Code, w.Header())
	}
	// an expired hint of the current session is accepted (Core 3.1.2.2: expiry may be ignored)
	_, cl := claimsOf(t, idt)
	cl["exp"] = float64(time.Now().Add(-48 * time.Hour).Unix())
	old, _ := json.Marshal(cl)
	expired, err := m.signWith(context.Background(), rs256, old, jwtTyp)
	if err != nil {
		t.Fatal(err)
	}
	if w := try(ann, expired); !hasCode(w) {
		t.Errorf("an expired hint: %d %v", w.Code, w.Header())
	}
	// every way to forge or misuse one is a request error: a page, no redirect, nothing stored
	foreign, _ := jose.Generate(jose.RS256)
	forged := func(claims map[string]any, key *jose.Private) string {
		claims["at_hash"], claims["auth_time"] = "h", 1 // what every ID token has: only the one fault of the case is left
		b, _ := json.Marshal(claims)
		s, _ := key.Sign(b, jwtTyp)
		return s
	}
	good := map[string]any{"iss": "https://id.example.com", "sub": annID, "aud": c.id}
	b64 := func(s string) string { return base64.RawURLEncoding.EncodeToString([]byte(s)) }
	parts := strings.Split(idt, ".")
	kid := ""
	if h, _ := claimsOf(t, idt); h != nil {
		kid, _ = h["kid"].(string)
	}
	hmacJWT := func(header string, secret []byte) string { // HS256 with the public key as the secret: the algorithm confusion
		in := b64(header) + "." + b64(`{"iss":"https://id.example.com","sub":"`+annID+`","aud":"`+c.id+`","at_hash":"h","auth_time":1}`)
		mac := hmac.New(sha256.New, secret)
		mac.Write([]byte(in))
		return in + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	}
	jwks := get(m, "/.well-known/jwks.json").Body.Bytes()
	for name, token := range map[string]string{
		"garbage":                 "not.a.jwt",
		"empty parts":             "..",
		"foreign key":             forged(good, foreign),
		"alg none":                b64(`{"alg":"none","kid":"`+kid+`","typ":"JWT"}`) + "." + parts[1] + ".",
		"alg none with signature": b64(`{"alg":"none","kid":"`+kid+`","typ":"JWT"}`) + "." + parts[1] + "." + parts[2],
		"HS256 with the key":      hmacJWT(`{"alg":"HS256","kid":"`+kid+`","typ":"JWT"}`, jwks),
		"tampered payload":        parts[0] + "." + b64(`{"iss":"https://id.example.com","sub":"`+annID+`x","aud":"`+c.id+`","at_hash":"h","auth_time":1}`) + "." + parts[2],
		"header with jku":         b64(`{"alg":"RS256","kid":"`+kid+`","typ":"JWT","jku":"https://evil.example/k"}`) + "." + parts[1] + "." + parts[2],
		"another client's hint":   mustID(t, m, other, "ann@example.com"),
	} {
		if w := try(ann, token); !invalidRequestAt(w) { // an error of the request, for a signed-in user of a static client: at its address
			t.Errorf("%s: %d %v", name, w.Code, w.Header())
		}
	}
	// the wrong issuer and the wrong audience, signed by our own key
	key, _ := m.signingKeyForTest(t)
	for name, claims := range map[string]map[string]any{
		"wrong iss": {"iss": "https://evil.example", "sub": annID, "aud": c.id},
		"wrong aud": {"iss": "https://id.example.com", "sub": annID, "aud": "someone-else"},
		"no sub":    {"iss": "https://id.example.com", "aud": c.id},
		"aud list":  {"iss": "https://id.example.com", "sub": annID, "aud": []string{"x", c.id}},
	} {
		w := try(ann, forged(claims, key))
		if name == "aud list" && hasCode(w) {
			continue // a list that holds the client is fine
		}
		if !invalidRequestAt(w) {
			t.Errorf("%s: %d %v", name, w.Code, w.Header())
		}
	}
	// another user's session: never a code. prompt=none: login_required at the address; otherwise the login page; signing in as bob: login_required
	bob := newAgent(t, m)
	_, chalB := pkce()
	if code, _ := bob.code(c, "bob@example.com", chalB); code == "" {
		t.Fatal("bob has no session")
	}
	if w := try(bob, idt); hasCode(w) || !strings.HasPrefix(w.Header().Get("Location"), "/login") {
		t.Errorf("the hint of ann with bob's session: %v", w.Header())
	}
	w := try(bob, idt, "prompt", "none")
	if u, _ := url.Parse(w.Header().Get("Location")); u == nil || u.Query().Get("error") != "login_required" || u.Query().Get("code") != "" {
		t.Errorf("prompt=none, the hint of ann, bob's session: %v", w.Header())
	}
	w = try(bob, idt)
	if login := bob.login(reqID(w), "bob@example.com", goodPassword); login.Code != 303 || !strings.Contains(login.Header().Get("Location"), "error=login_required") || strings.Contains(login.Header().Get("Location"), "code=") {
		t.Errorf("signing in as bob after a hint of ann: %d %v", login.Code, login.Header())
	}
	w = try(bob, idt)
	if login := bob.login(reqID(w), "ann@example.com", goodPassword); login.Code != 303 || !strings.Contains(login.Header().Get("Location"), "/consent") {
		t.Errorf("signing in as ann: %d %v", login.Code, login.Header())
	}
	// a hint signed by a retired key past its window is refused; within it, accepted
	exec(t, pool, `UPDATE signing_keys SET status = 'retired', published_until = now() + interval '1 hour' WHERE status = 'active'`)
	if w := try(ann, idt); !hasCode(w) {
		t.Errorf("a hint of a key retired within its window: %d %v", w.Code, w.Header())
	}
	// the test moves the instant itself, past the trigger that keeps it
	exec(t, pool, `ALTER TABLE signing_keys DISABLE TRIGGER USER`)
	exec(t, pool, `UPDATE signing_keys SET published_until = now() - interval '1 hour' WHERE status = 'retired'`)
	exec(t, pool, `ALTER TABLE signing_keys ENABLE TRIGGER USER`)
	if w := try(ann, idt); !invalidRequestAt(w) {
		t.Errorf("a hint of a key retired past its window: %d %v", w.Code, w.Header())
	}
	// the hint is read only for an OpenID request
	if w := ann.do("GET", authz(c, chal, "id_token_hint", "garbage"), nil); !hasCode(w) {
		t.Errorf("an OAuth request with a hint: %d %v", w.Code, w.Header())
	}
}

// signingKeyForTest returns the active private key of the module, for a test that forges what it signs.
func (m *Identity) signingKeyForTest(t *testing.T) (*jose.Private, string) {
	t.Helper()
	var id, kid, sealed, alg string
	if err := m.pool.QueryRow(context.Background(), `SELECT id::text, kid, alg, private_enc FROM signing_keys WHERE status = 'active' AND alg = 'RS256'`).Scan(&id, &kid, &alg, &sealed); err != nil {
		t.Fatal(err)
	}
	enc, err := OpenAsCore("signing_key", "private_enc", id, sealed)
	if err != nil {
		t.Fatal(err)
	}
	der, err := base64.StdEncoding.DecodeString(enc.(string))
	if err != nil {
		t.Fatal(err)
	}
	p, err := jose.ParsePrivate(der, alg, kid)
	if err != nil {
		t.Fatal(err)
	}
	return p, kid
}

// userinfoApp is a z0 app with the module's options and verifier: /userinfo goes through the real pipeline (token, audience).
func userinfoApp(t *testing.T, m *Identity, pool *pgxpool.Pool) http.Handler {
	t.Helper()
	app, err := NewApp(m.Resources(), m.Plugin(), z0.WithPool(pool), z0.WithAuth("https://api.example.com", m.Verify, m.Issuer()), rigFor(m, nil))
	if err != nil {
		t.Fatal(err)
	}
	AtEnd(t, app.Close)
	return app
}

func callUserinfo(h http.Handler, method, token, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "/userinfo", strings.NewReader(body))
	req.Host = "localhost" // z0 accepts an IP address, localhost or a name of Z0_ALLOWED_HOSTS
	if body != "" {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

// Rows OIDC-Core-5.3-2, 5.3-3, 5.3.2-1, 5.3.2-2, 5.3.3-1, 5.4-1, 5.3-5, OIDC-Core-16.8-1: /userinfo.
func TestUserinfo_Spec_OIDC_Core_5_3(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	uid := signed(t, m, "ann@example.com", goodPassword, true)
	h := userinfoApp(t, m, pool)
	c := oidcClient(t, pool, nil)
	out, _ := oidcFlow(t, m, c, "ann@example.com")
	tok := out["access_token"].(string)
	_, cl := claimsOf(t, out["id_token"].(string))
	for _, method := range []string{"GET", "POST"} { // 5.3-2
		w := callUserinfo(h, method, tok, "")
		var got map[string]any
		if w.Code != 200 || !strings.HasPrefix(w.Header().Get("Content-Type"), "application/json") || json.Unmarshal(w.Body.Bytes(), &got) != nil || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s: %d %v %s", method, w.Code, w.Header(), w.Body)
		}
		if got["sub"] != cl["sub"] || got["sub"] != uid || got["email"] != "ann@example.com" || got["email_verified"] != true || len(got) != 3 { // 5.3.2-1: sub equals the ID token's
			t.Errorf("%s: %v", method, got)
		}
	}
	// scope: without email, nothing but sub (5.3.2-2: omitted, not null); profile is no scope of the provider (it keeps no profile claim), so it
	// is not granted (a scope granted asks its claims at /userinfo, OpenID Core 5.4)
	b := newAgent(t, m)
	v, chal := pkce()
	code, _ := b.code(c, "ann@example.com", chal, "scope", "openid profile")
	_, o2, _ := b.token(exchange(code, v, c))
	if o2["scope"] != "openid" {
		t.Errorf("scope openid profile is granted %v, want openid", o2["scope"])
	}
	w := callUserinfo(h, "GET", o2["access_token"].(string), "")
	if w.Body.String() != `{"sub":"`+uid+`"}`+"\n" {
		t.Errorf("scope openid profile: %s", w.Body)
	}
	// 5.3-3: a token in the body is not read (the header is the one method; z0 reads no other): 401 with the challenge
	if w := callUserinfo(h, "POST", "", "access_token="+tok); w.Code != 401 || !strings.HasPrefix(w.Header().Get("WWW-Authenticate"), "Bearer") {
		t.Errorf("body token: %d %v", w.Code, w.Header())
	}
	// 5.3.3-1: no token, a bad one, a revoked one: 401 and a Bearer challenge (z0 writes it, with the error code for a bad token)
	for name, token := range map[string]string{"none": "", "garbage": "z0at_" + strings.Repeat("x", 43), "other scheme": ""} {
		w := callUserinfo(h, "GET", token, "")
		if w.Code != 401 || !strings.HasPrefix(w.Header().Get("WWW-Authenticate"), "Bearer") || (name == "garbage" && !strings.Contains(w.Header().Get("WWW-Authenticate"), "invalid_token")) {
			t.Errorf("%s: %d %v", name, w.Code, w.Header())
		}
	}
	exec(t, pool, `UPDATE token SET deleted_at = now() WHERE digest = $1`, z0.DigestOf(tok))
	if w := callUserinfo(h, "GET", tok, ""); w.Code != 401 {
		t.Errorf("a revoked token: %d", w.Code)
	}
	// token substitution: a login's token (no client), a token for /mcp, and a refresh token are not OpenID access tokens
	login, err := m.loginPair(appCtx(m), uid, storedHash(t, m.pool, uid), "pwd")
	if err != nil {
		t.Fatal(err)
	}
	if w := callUserinfo(h, "GET", login.access, ""); w.Code != 403 || !strings.Contains(w.Header().Get("WWW-Authenticate"), "insufficient_scope") {
		t.Errorf("a login's token: %d %v", w.Code, w.Header())
	}
	b2 := newAgent(t, m)
	v, chal = pkce()
	code, _ = b2.code(c, "ann@example.com", chal, "scope", "openid email", "resource", "https://api.example.com/mcp")
	_, o3, _ := b2.token(exchange(code, v, c))
	if w := callUserinfo(h, "GET", o3["access_token"].(string), ""); w.Code != 401 { // OIDC-Core-5.3-5 and 16.8-1: for /mcp only
		t.Errorf("a token for /mcp: %d", w.Code)
	}
	if o3["refresh_token"] != nil {
		if w := callUserinfo(h, "GET", o3["refresh_token"].(string), ""); w.Code != 401 {
			t.Errorf("a refresh token: %d", w.Code)
		}
	}
	// the ID token is no access token: it is not a token of the module
	if w := callUserinfo(h, "GET", out["id_token"].(string), ""); w.Code != 401 {
		t.Errorf("the ID token as a bearer: %d", w.Code)
	}
	// a token without the scope openid (an OAuth client of notes) is refused with the scope named; an unverified address says so
	c2 := oidcClient(t, pool, nil)
	b3 := newAgent(t, m)
	v, chal = pkce()
	code, _ = b3.code(c2, "ann@example.com", chal, "scope", "notes:read")
	_, o4, _ := b3.token(exchange(code, v, c2))
	if w := callUserinfo(h, "GET", o4["access_token"].(string), ""); w.Code != 403 || !strings.Contains(w.Header().Get("WWW-Authenticate"), `scope="routes:userinfo"`) { // the route's scope, which Verify gives to a token that holds openid
		t.Errorf("a token with no openid: %d %v", w.Code, w.Header())
	}
	o5, _ := oidcFlow(t, m, c, "ann@example.com")
	if w := callUserinfo(h, "PUT", o5["access_token"].(string), ""); w.Code != 405 || w.Header().Get("Allow") != "GET, POST, HEAD" {
		t.Errorf("PUT: %d %v", w.Code, w.Header())
	}
	exec(t, pool, `UPDATE users SET email_verified_at = NULL WHERE id = $1::uuid`, uid)
	var got map[string]any
	w = callUserinfo(h, "GET", o5["access_token"].(string), "")
	if json.Unmarshal(w.Body.Bytes(), &got) != nil || got["email_verified"] != false {
		t.Errorf("an unverified address: %v", w.Body)
	}
	exec(t, pool, `UPDATE users SET disabled_at = now() WHERE id = $1::uuid`, uid)
	if w := callUserinfo(h, "GET", o5["access_token"].(string), ""); w.Code != 401 {
		t.Errorf("a disabled user: %d", w.Code)
	}
}

// Rows OIDC-Disc-3-x, OIDC-Core-16.15-1: an RP that knows only the issuer verifies an ID token with what the document says.
func TestTheDocumentIsEnoughToVerifyAnIDToken_Spec_OIDC_Disc_3(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	signed(t, m, "ann@example.com", goodPassword, true)
	c := oidcClient(t, pool, nil)
	idt := mustID(t, m, c, "ann@example.com", "nonce", "abc")
	var doc map[string]any
	if w := get(m, "/.well-known/openid-configuration"); w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &doc) != nil {
		t.Fatalf("%d", w.Code)
	}
	for _, f := range []string{"issuer", "authorization_endpoint", "token_endpoint", "jwks_uri", "response_types_supported", "subject_types_supported", "id_token_signing_alg_values_supported"} {
		if doc[f] == nil { // Discovery 3: the REQUIRED members
			t.Errorf("%s is missing", f)
		}
	}
	if algs, _ := doc["id_token_signing_alg_values_supported"].([]any); len(algs) == 0 || algs[0] != "RS256" {
		t.Errorf("algs %v", algs)
	}
	_, cl := claimsOf(t, idt)
	if cl["iss"] != doc["issuer"] { // OIDC-Core-16.15-1
		t.Errorf("iss %v issuer %v", cl["iss"], doc["issuer"])
	}
	u, _ := url.Parse(doc["jwks_uri"].(string))
	if !verifiedBy(t, m, idt, "RS256") || get(m, u.Path).Code != 200 {
		t.Error("the ID token does not verify with the document's jwks_uri")
	}
}

// Row RFC 8725 3.1 for the hint, as a fuzz target: whatever the bytes, the reader never panics and accepts only what our key signed.
func FuzzReadHint(f *testing.F) {
	p, err := jose.Generate(jose.RS256)
	if err != nil {
		f.Fatal(err)
	}
	set, err := jose.NewSet(p.Public())
	if err != nil {
		f.Fatal(err)
	}
	good, _ := p.Sign([]byte(`{"iss":"https://id.example.com","sub":"u","aud":["c"],"at_hash":"h","auth_time":1}`), jwtTyp)
	for _, s := range []string{good, "", "..", "a.b.c", good + "x", strings.Replace(good, ".", ".e30.", 1)} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, token string) {
		if sub, ok := readHint(set, token, "https://id.example.com", "c", []string{"RS256"}); ok && (token != good || sub != "u") {
			t.Fatalf("accepted %q as %q", token, sub)
		}
	})
}

// toCode follows the relative redirects of a browser (login, then consent) and returns the code of the redirect to the client, "" when none.
func toCode(a *agent, w *httptest.ResponseRecorder) string {
	for i := 0; i < 4 && strings.HasPrefix(w.Header().Get("Location"), "/"); i++ {
		w = a.do("GET", w.Header().Get("Location"), nil)
	}
	u, _ := url.Parse(w.Header().Get("Location"))
	if u == nil {
		return ""
	}
	return u.Query().Get("code")
}

// hintFor is an ID-token-shaped JWT of the module's own key, with the typ the test chooses.
func hintFor(t *testing.T, m *Identity, sub, client, typ string) string {
	t.Helper()
	return hintWith(t, m, map[string]any{"iss": "https://id.example.com", "sub": sub, "aud": client, "at_hash": "h", "auth_time": 1}, typ)
}

// hintWith signs claims with the module's key and the typ, as only the module itself can (Sign refuses the typ JWT).
func hintWith(t *testing.T, m *Identity, claims map[string]any, typ string) string {
	t.Helper()
	b, _ := json.Marshal(claims)
	tok, err := m.signWith(context.Background(), rs256, b, typ)
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

// waitUntil polls the wall clock to an instant: the test needs a time to have passed, not a number of sleeping seconds.
func waitUntil(instant time.Time) {
	for time.Now().Before(instant) {
		time.Sleep(20 * time.Millisecond)
	}
}

// Row OIDC-Core-3.1.2.1-11 (max_age: the OP MUST re-authenticate when the elapsed time is greater): the age is judged when the code is made, not
// only when the request starts. A user who reads the consent page past max_age gets the login page, never a code with an old auth_time.
func TestMaxAgeIsJudgedWhenTheCodeIsIssued_Spec_OIDC_Core_3_1_2_1(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	signed(t, m, "ann@example.com", goodPassword, true)
	c := oidcClient(t, pool, nil) // the consent page is shown
	b := signedInFor(t, m, oidcClient(t, pool, func(o *cOpts) { o.trusted = true }), "ann@example.com")
	v, chal := pkce()
	w := b.do("GET", authz(c, chal, "scope", "openid", "max_age", "2"), nil)
	if !strings.HasPrefix(w.Header().Get("Location"), "/consent") {
		t.Fatalf("expected the consent page: %v", w.Header())
	}
	id := reqID(w)
	start := time.Now().Add(-time.Second)
	waitUntil(time.Now().Add(2100 * time.Millisecond)) // the user reads the page for longer than max_age: the login is older than the request that followed it
	fin := b.consent(id, "approve")
	if loc := fin.Header().Get("Location"); strings.Contains(loc, "code=") || !strings.HasPrefix(loc, "/login") {
		t.Fatalf("a login older than max_age got a code or no login page: %d %v", fin.Code, fin.Header())
	}
	// The expired login rolled back the grant along with code issuance. The
	// new session must review the request before it can receive a code.
	login := b.login(id, "ann@example.com", goodPassword)
	if !strings.HasPrefix(login.Header().Get("Location"), "/consent") {
		t.Fatal("the expired review must not leave a grant")
	}
	code := toCode(b, b.consent(id, "approve"))
	if code == "" {
		t.Fatal("no code after the new login")
	}
	_, out, _ := b.token(exchange(code, v, c))
	if _, cl := claimsOf(t, out["id_token"].(string)); int64(cl["auth_time"].(float64)) < start.Add(2*time.Second).Unix() {
		t.Errorf("auth_time %v is the old login's", cl["auth_time"])
	}
}

// Rows OIDC-Core-3.1.2.1-8, -10, -11, 3.1.2.3: after a forced login the flow ends in a code whose auth_time is the NEW login's: prompt=login,
// select_account, max_age=0 (the same as prompt=login) and a max_age the old login is past.
func TestAForcedLoginEndsInACodeWithTheNewAuthTime_Spec_OIDC_Core_3_1_2_1(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	signed(t, m, "ann@example.com", goodPassword, true)
	c := oidcClient(t, pool, func(o *cOpts) { o.trusted = true })
	for _, extra := range [][]string{{"prompt", "login"}, {"max_age", "0"}, {"max_age", "50"}, {"prompt", "select_account"}} {
		b := signedInFor(t, m, c, "ann@example.com")
		exec(t, pool, `UPDATE token SET auth_time = now() - interval '100 seconds' WHERE kind = 'browser'`)
		start := time.Now().Add(-5 * time.Second).Unix()
		v, chal := pkce()
		w := b.do("GET", authz(c, chal, append([]string{"scope", "openid"}, extra...)...), nil)
		if !strings.HasPrefix(w.Header().Get("Location"), "/login") {
			t.Fatalf("%v: no login: %v", extra, w.Header())
		}
		code := toCode(b, b.login(reqID(w), "ann@example.com", goodPassword))
		if code == "" {
			t.Fatalf("%v: no code after the new login", extra)
		}
		_, out, _ := b.token(exchange(code, v, c))
		if _, cl := claimsOf(t, out["id_token"].(string)); int64(cl["auth_time"].(float64)) < start {
			t.Errorf("%v: auth_time %v is the old login's", extra, cl["auth_time"])
		}
	}
}

// Row OIDC-Core-3.1.2.1-6 and -8 for a client whose registration does not allow openid: the scope is dropped from what is granted, but prompt,
// max_age and id_token_hint of a request that ASKED it are still read: no sign-in page for prompt=none, a new login for prompt=login and max_age,
// and no code for a user other than the hint names.
func TestOpenIDParametersOfAClientWithoutTheScopeAreStillRead_Spec_OIDC_Core_3_1_2_1(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	signed(t, m, "ann@example.com", goodPassword, true)
	bobID := signed(t, m, "bob@example.com", goodPassword, true)
	c := newClient(t, pool, nil) // static, allowed notes:read only: no openid
	_, chal := pkce()
	scope := []string{"scope", "openid notes:read"}
	redirected := func(w *httptest.ResponseRecorder) string {
		u, _ := url.Parse(w.Header().Get("Location"))
		if u == nil || !strings.HasPrefix(w.Header().Get("Location"), cb) {
			return ""
		}
		return u.Query().Get("error")
	}
	if e := redirected(newAgent(t, m).do("GET", authz(c, chal, append(scope, "prompt", "none")...), nil)); e != "login_required" {
		t.Errorf("prompt=none, no session: %q", e)
	}
	if w := newAgent(t, m).do("GET", authz(c, chal, "scope", "openid"), nil); !strings.HasPrefix(w.Header().Get("Location"), loginPath+"?request=") { // invalid_scope, after the login
		t.Errorf("openid alone is not grantable to it: %d %v", w.Code, w.Header())
	}
	b := signedInFor(t, m, oidcClient(t, pool, func(o *cOpts) { o.trusted = true }), "ann@example.com")
	if w := b.do("GET", authz(c, chal, append(scope, "prompt", "login")...), nil); !strings.HasPrefix(w.Header().Get("Location"), "/login") {
		t.Errorf("prompt=login: %d %v", w.Code, w.Header())
	}
	exec(t, pool, `UPDATE token SET auth_time = now() - interval '100 seconds' WHERE kind = 'browser'`)
	if w := b.do("GET", authz(c, chal, append(scope, "max_age", "10")...), nil); !strings.HasPrefix(w.Header().Get("Location"), "/login") {
		t.Errorf("max_age: %d %v", w.Code, w.Header())
	}
	exec(t, pool, `UPDATE token SET auth_time = now() WHERE kind = 'browser'`)
	if w := b.do("GET", authz(c, chal, append(scope, "id_token_hint", hintFor(t, m, bobID, c.id, jwtTyp))...), nil); !strings.HasPrefix(w.Header().Get("Location"), "/login") {
		t.Errorf("the hint of another user: %d %v", w.Code, w.Header())
	}
}

// Row RFC8725-3.12 (an issuer of several kinds of JWT keeps their validation rules apart) and Core 3.1.2.1: an id_token_hint is an ID token, never
// another JWT the module's keys signed. The ID token has the typ JWT (what relying parties expect) and the claims at_hash and auth_time; Sign, the
// public way to sign an application token, refuses the typ JWT and no typ, so no token it makes has the typ of an ID token.
func TestTheIDTokenHintIsOnlyAnIDToken_Spec_RFC8725_3_12(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	annID := signed(t, m, "ann@example.com", goodPassword, true)
	c := oidcClient(t, pool, func(o *cOpts) { o.trusted = true })
	ann := signedInFor(t, m, c, "ann@example.com")
	_, chal := pkce()
	gotCode := func(hint string) bool {
		w := ann.do("GET", authz(c, chal, "scope", "openid", "id_token_hint", hint), nil)
		return strings.Contains(w.Header().Get("Location"), "code=")
	}
	if !gotCode(hintFor(t, m, annID, c.id, jwtTyp)) {
		t.Fatal("the control: a token with an ID token's typ and claims is a hint")
	}
	full := map[string]any{"iss": "https://id.example.com", "sub": annID, "aud": c.id, "at_hash": "h", "auth_time": 1}
	claims, _ := json.Marshal(full) // an application that copies every claim of an ID token on purpose
	for _, typ := range []string{"app+jwt", "at+jwt", "id_token+jwt", "jwt+x"} {
		app, err := m.Sign(context.Background(), claims, typ)
		if err != nil {
			t.Fatal(err)
		}
		if gotCode(app) {
			t.Errorf("a JWT of typ %q made by Sign was taken as an id_token_hint", typ)
		}
	}
	for _, typ := range []string{"JWT", "jwt", "Jwt", "application/jwt", "Application/JWT", ""} {
		if _, err := m.Sign(context.Background(), claims, typ); err == nil {
			t.Errorf("Sign made a JWT with the typ %q", typ)
		}
	}
	for _, drop := range []string{"at_hash", "auth_time"} { // the typ of an ID token without what every ID token has
		bare := maps.Clone(full)
		delete(bare, drop)
		if gotCode(hintWith(t, m, bare, jwtTyp)) {
			t.Errorf("a JWT without %s was taken as an id_token_hint", drop)
		}
	}
}

// After a login as another user than the id_token_hint names, the error goes to the redirect address only while the client still registers it.
func TestTheHintMismatchErrorChecksTheRedirectAddressAgain_Spec_RFC9700_4_11_2(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	annID := signed(t, m, "ann@example.com", goodPassword, true)
	signed(t, m, "bob@example.com", goodPassword, true)
	c := oidcClient(t, pool, nil)
	_, chal := pkce()
	for _, change := range []bool{false, true} {
		a := newAgent(t, m)
		w := a.do("GET", authz(c, chal, "scope", "openid", "id_token_hint", hintFor(t, m, annID, c.id, jwtTyp)), nil)
		id := reqID(w)
		if change {
			exec(t, pool, `UPDATE oauth_clients SET redirect_uris = '["https://app.example.com/new"]'::jsonb WHERE client_id = $1`, c.id)
		}
		l := a.login(id, "bob@example.com", goodPassword)
		if loc := l.Header().Get("Location"); change && (l.Code != 400 || loc != "") || !change && !strings.HasPrefix(loc, cb+"?error=login_required") {
			t.Errorf("redirect address changed %v: %d %v", change, l.Code, l.Header())
		}
	}
}

// A consent POST under a request the session cannot answer (prompt=login) writes no grant: the user is sent to sign in first.
func TestAConsentIsNotWrittenForALoginTheRequestRefuses(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	signed(t, m, "ann@example.com", goodPassword, true)
	c := oidcClient(t, pool, nil) // untrusted: no grant of its own yet
	b := signedInFor(t, m, oidcClient(t, pool, func(o *cOpts) { o.trusted = true }), "ann@example.com")
	_, chal := pkce()
	id := reqID(b.do("GET", authz(c, chal, "scope", "openid", "prompt", "login"), nil))
	post := url.Values{"request": {id}, "csrf": {b.cookies[cookieCSRF]}, "decision": {"approve"}} // the page itself would not open: the POST is sent as it is
	if w := b.do("POST", "/consent", post); !strings.HasPrefix(w.Header().Get("Location"), "/login") {
		t.Errorf("consent under prompt=login: %d %v", w.Code, w.Header())
	}
	if n := countWhere(t, pool, "oauth_grants", "client_id = $1", c.id); n != 0 {
		t.Errorf("%d grants written for a login the request refuses", n)
	}
	// the control: the same click without the prompt writes the grant
	id = reqID(b.do("GET", authz(c, chal, "scope", "openid"), nil))
	b.consent(id, "approve")
	if n := countWhere(t, pool, "oauth_grants", "client_id = $1", c.id); n != 1 {
		t.Errorf("the control: %d grants", n)
	}
}

// Row OIDC-Core-2-5 (auth_time is when the user authenticated, never when the token is made): the claim is the code row's.
func TestAuthTimeIsTheLoginsNotTheRedemptions_Spec_OIDC_Core_2(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	signed(t, m, "ann@example.com", goodPassword, true)
	c := oidcClient(t, pool, nil)
	a := newAgent(t, m)
	v, chal := pkce()
	code, _ := a.code(c, "ann@example.com", chal, "scope", "openid")
	if code == "" {
		t.Fatal("no code")
	}
	exec(t, pool, `UPDATE token SET auth_time = auth_time - interval '1 hour' WHERE kind = 'code'`)
	var want int64
	if err := pool.QueryRow(context.Background(), `SELECT floor(extract(epoch FROM auth_time))::bigint FROM token WHERE kind = 'code'`).Scan(&want); err != nil {
		t.Fatal(err)
	}
	st, out, _ := a.token(exchange(code, v, c))
	if st != 200 {
		t.Fatalf("token %d %v", st, out)
	}
	if _, cl := claimsOf(t, out["id_token"].(string)); int64(cl["auth_time"].(float64)) != want {
		t.Errorf("auth_time %v, the code row's %d (iat %v)", cl["auth_time"], want, cl["iat"])
	}
}

// An ID token that cannot be signed after the code was redeemed (the signing key is gone) answers 503 and revokes the tokens of the family: the
// client holds no access token it was never told of.
func TestASigningFailureAfterTheCommitRevokesTheFamily(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	signed(t, m, "ann@example.com", goodPassword, true)
	c := oidcClient(t, pool, func(o *cOpts) { o.trusted = true })
	a := newAgent(t, m)
	v, chal := pkce()
	code, w := a.code(c, "ann@example.com", chal, "scope", "openid offline_access")
	if code == "" {
		t.Fatalf("no code %v", w.Header())
	}
	exec(t, pool, `ALTER TABLE signing_keys DISABLE TRIGGER USER; UPDATE signing_keys SET deleted_at = now() WHERE alg = 'RS256' AND status = 'active'; ALTER TABLE signing_keys ENABLE TRIGGER USER`)
	st, out, _ := a.token(exchange(code, v, c))
	if live := countWhere(t, pool, "token", "kind <> 'browser' AND kind <> 'code' AND deleted_at IS NULL"); st != 503 || live != 0 {
		t.Errorf("status %d %v, %d live tokens of the family", st, out, live)
	}
}

// /userinfo keeps the API's audience (the same as the API: a documented choice): a token for /mcp, and a login's token, are refused; a client's
// token of the API with openid is taken.
func TestUserinfoKeepsTheAPIAudience_Spec_OIDC_Core_5_3_5(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	uid := signed(t, m, "ann@example.com", goodPassword, true)
	h := userinfoApp(t, m, pool)
	c := oidcClient(t, pool, func(o *cOpts) { o.trusted = true })
	a := newAgent(t, m)
	v, chal := pkce()
	code, _ := a.code(c, "ann@example.com", chal, "scope", "openid", "resource", "https://api.example.com/mcp")
	_, mcp, _ := a.token(exchange(code, v, c))
	if w := callUserinfo(h, "GET", mcp["access_token"].(string), ""); w.Code != 401 {
		t.Errorf("a token for /mcp: %d", w.Code)
	}
	login, err := m.loginPair(appCtx(m), uid, storedHash(t, m.pool, uid), "pwd")
	if err != nil {
		t.Fatal(err)
	}
	if w := callUserinfo(h, "GET", login.access, ""); w.Code != 401 && w.Code != 403 {
		t.Errorf("a login's token: %d", w.Code)
	}
	out, _ := oidcFlow(t, m, c, "ann@example.com")
	if w := callUserinfo(h, "GET", out["access_token"].(string), ""); w.Code != 200 {
		t.Errorf("a client's token of the API with openid: %d", w.Code)
	}
}

// Row OIDC-Core-3.1.2.1-6 (prompt=none: the OP MUST NOT display any authentication or consent page): wherever the session turns out to be too old,
// at the consent page, at the consent button and inside the transaction that issues the code (a login that crosses max_age after /authorize looked
// at it), the answer is login_required at the address, never the login page.
func TestPromptNoneNeverGetsTheLoginPage_Spec_OIDC_Core_3_1_2_1(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	signed(t, m, "ann@example.com", goodPassword, true)
	c := oidcClient(t, pool, func(o *cOpts) { o.trusted = true })
	b := signedInFor(t, m, c, "ann@example.com") // a session and the grant
	exec(t, pool, `UPDATE token SET auth_time = now() - interval '20 seconds' WHERE kind = 'browser'`)
	_, chal := pkce()
	ten, wide, zero := int64(10), 1000.0, 0.0
	store := func(maxAge *int64, window *float64) string {
		id, err := m.storeRequest(context.Background(), areq{client: c.id, redirect: cb, scopes: []string{"openid"}, audience: []string{apiRes}, challenge: chal,
			state: "st-1", none: true, maxAge: maxAge}, window)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	loginRequired := func(what string, w *httptest.ResponseRecorder) {
		t.Helper()
		if u, _ := url.Parse(w.Header().Get("Location")); u == nil || w.Code != http.StatusSeeOther || !strings.HasPrefix(w.Header().Get("Location"), cb) ||
			u.Query().Get("error") != "login_required" || u.Query().Get("state") != "st-1" || u.Query().Get("code") != "" {
			t.Errorf("%s: %d %v", what, w.Code, w.Header())
		}
	}
	// the code transaction: not_before passes (a wide window), max_age does not
	id := store(&ten, &wide)
	loginRequired("the consent route, the age judged in the code transaction", b.do("GET", "/consent?request="+url.QueryEscape(id), nil))
	// the consent button of a session the request refuses
	id = store(nil, &zero)
	loginRequired("the consent button", b.do("POST", "/consent", url.Values{"request": {id}, "csrf": {b.cookies[cookieCSRF]}, "decision": {"approve"}}))
	// the control: without prompt=none the same age is the login page
	id, _ = m.storeRequest(context.Background(), areq{client: c.id, redirect: cb, scopes: []string{"openid"}, audience: []string{apiRes}, challenge: chal, maxAge: &ten}, &wide)
	if w := b.do("GET", "/consent?request="+url.QueryEscape(id), nil); !strings.HasPrefix(w.Header().Get("Location"), "/login") {
		t.Errorf("the control: %d %v", w.Code, w.Header())
	}
}
