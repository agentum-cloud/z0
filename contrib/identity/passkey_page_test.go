// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"encoding/json"
	"html/template"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/identity/internal/webauthn"
	"github.com/agentum-cloud/z0/contrib/identity/internal/webauthn/webauthntest"
)

// passkeyOf registers key as a passkey of the user uid, its record and credential as add_passkey writes them.
func passkeyOf(t *testing.T, m *Identity, uid string, key *webauthntest.Authenticator) {
	t.Helper()
	pk := newUUID()
	exec(t, m.pool, `INSERT INTO passkeys (id, version, created_at, updated_at, name, user_id) VALUES ($1, 1, now(), now(), 'p', $2)`, pk, uid)
	exec(t, m.pool, insertCredential, pk, uid, credentialDigest(key.ID), webauthn.Text(key.ID), webauthn.Text(key.COSEKey()), webauthn.ES256, int64(0), true)
}

// A person whose only factor is a passkey completes an authorization code flow at the provider's pages,
// as the second step of the password and by the passkey alone. The pages carry the ceremony's form and the one script, allowed by its hash; the
// forms keep the CSRF token; the answer the page's script posts is the API's (the options of POST {Prefix}/login/passkey/options, no user named);
// a refused passkey shows the page again and makes no session.
func TestAPasskeyOnlyUserSignsInAtTheProvidersPages(t *testing.T) {
	t.Parallel()
	m, pool, _ := pm(t)
	servedWith(m)
	uid := signed(t, m, "ann@example.com", goodPassword, true)
	key := webauthntest.New(webauthntest.ES256, userHandle(uid))
	passkeyOf(t, m, uid, key)
	c := oidcClient(t, pool, nil)
	// answer is what the page's script posts as credential: the authenticator's answer to new options, of the second step of pending when not ""
	answer := func(pending string) string {
		t.Helper()
		body := map[string]any{}
		if pending != "" {
			body["challenge"] = pending
		}
		code, out, _ := post(m, m.cfg.Prefix+"/login/passkey/options", "192.0.2.9:1", body)
		var o struct{ Challenge string }
		if code != 200 || json.Unmarshal([]byte(out), &o) != nil {
			t.Fatalf("the options: %d %s", code, out)
		}
		b, _ := json.Marshal(key.AuthenticationJSON(o.Challenge, m.opt.origins[0], m.opt.rpID))
		return string(b)
	}
	page := func(w *httptest.ResponseRecorder, action, next string) {
		t.Helper()
		body := w.Body.String()
		// what a failure says, and the way that the script alone shows, after the first has found nothing
		if !strings.Contains(body, `<p id="passkey_error" class="error" role="alert" hidden>No passkey was used. `+next+`</p>`) ||
			!strings.Contains(body, `<button id="passkey_other" class="second" type="button" hidden>Use a phone or a security key</button>`) {
			t.Fatalf("the page of %s does not say what to do next: %s", action, body)
		}
		if !strings.Contains(body, `id="passkey_form" method="post" action="`+action+`" data-options="`+m.cfg.Prefix+`/login/passkey/options"`) ||
			!strings.Contains(body, "<script>"+passkeyScript+"</script>") || w.Header().Get("Content-Security-Policy") != pageCSP ||
			!strings.Contains(pageCSP, "script-src 'sha256-") || strings.Contains(pageCSP, "unsafe-inline") {
			t.Fatalf("the page of %s: %s %v", action, body, w.Header())
		}
	}
	// signIn follows a 303 of a page to the code and redeems it; it returns the ID token's amr
	signIn := func(a *agent, w *httptest.ResponseRecorder, id, verifier string) []any {
		t.Helper()
		if w.Code != 303 || a.cookies[cookieSession] == "" {
			t.Fatalf("the passkey at the page: %d %s", w.Code, w.Body)
		}
		if w = a.do("GET", w.Header().Get("Location"), nil); w.Code == 200 {
			w = a.do("POST", "/consent", a.consentForm(id, "approve"))
		}
		u, _ := url.Parse(w.Header().Get("Location"))
		st, out, _ := a.token(exchange(u.Query().Get("code"), verifier, c))
		if st != 200 {
			t.Fatalf("token: %d %v", st, out)
		}
		_, cl := claimsOf(t, out["id_token"].(string))
		got, _ := cl["amr"].([]any)
		return got
	}

	// the second step of a password: the page that asks it runs the ceremony too
	a := newAgent(t, m)
	v, chal := pkce()
	id := reqID(a.do("GET", authz(c, chal, "scope", "openid email"), nil))
	w := a.login(id, "ann@example.com", goodPassword)
	f := mfaPage.FindStringSubmatch(w.Body.String())
	if w.Code != 200 || f == nil || a.cookies[cookieSession] != "" {
		t.Fatalf("the password of a passkey-only user: %d %s", w.Code, w.Body)
	}
	page(w, "/mfa/passkey", "There may be none for this application on this device. Use the device or the security key that has it. If you have it no more, open “You have none of these any more?” below.")
	step := func(csrf, credential string) url.Values {
		return url.Values{"request": {id}, "csrf": {csrf}, "challenge": {f[2]}, "credential": {credential}}
	}
	if w = a.do("POST", "/mfa/passkey", step("x", answer(f[2]))); w.Code != 400 || a.cookies[cookieSession] != "" {
		t.Fatalf("without the CSRF token: %d", w.Code)
	}
	if w = a.do("POST", "/mfa/passkey", step(a.cookies[cookieCSRF], answer(""))); w.Code != 401 || !strings.Contains(w.Body.String(), `id="error"`) || a.cookies[cookieSession] != "" {
		t.Fatalf("an answer to a first factor's options as the second step: %d %s", w.Code, w.Body)
	}
	if amr := signIn(a, a.do("POST", "/mfa/passkey", step(a.cookies[cookieCSRF], answer(f[2]))), id, v); !slices.Equal(amr, []any{"pwd", "hwk", "mfa"}) {
		t.Errorf("the ID token of a password then a passkey: amr %v", amr)
	}

	// the passkey alone, at the login page: no user is named before the ceremony
	b := newAgent(t, m)
	v, chal = pkce()
	id = reqID(b.do("GET", authz(c, chal, "scope", "openid email"), nil))
	w = b.do("GET", "/login?request="+url.QueryEscape(id), nil)
	page(w, "/login/passkey", "Try again, or sign in with your password. There may be none for this application on this device: you add one under “Your account”.")
	first := func(credential string) url.Values {
		return url.Values{"request": {id}, "csrf": {b.cookies[cookieCSRF]}, "credential": {credential}}
	}
	spent := answer("")
	if w = b.do("POST", "/login/passkey", first("not json")); w.Code != 401 || !strings.Contains(w.Body.String(), `id="error"`) || b.cookies[cookieSession] != "" {
		t.Fatalf("a credential that is no answer: %d %s", w.Code, w.Body)
	}
	if amr := signIn(b, b.do("POST", "/login/passkey", first(spent)), id, v); !slices.Equal(amr, []any{"hwk", "mfa"}) {
		t.Errorf("the ID token of a passkey alone: amr %v", amr)
	}
	// the same answer again (its challenge is spent): the page again, no new session
	sessions := countWhere(t, pool, "token", `kind = 'browser' AND deleted_at IS NULL`)
	z := newAgent(t, m)
	_, chal = pkce()
	id = reqID(z.do("GET", authz(c, chal, "scope", "openid email"), nil))
	z.do("GET", "/login?request="+url.QueryEscape(id), nil)
	if w = z.do("POST", "/login/passkey", url.Values{"request": {id}, "csrf": {z.cookies[cookieCSRF]}, "credential": {spent}}); w.Code != 401 || z.cookies[cookieSession] != "" {
		t.Errorf("a spent answer: %d", w.Code)
	}
	if n := countWhere(t, pool, "token", `kind = 'browser' AND deleted_at IS NULL`); n != sessions {
		t.Errorf("a refused passkey made a session: %d, were %d", n, sessions)
	}

	// after a password reset: the passkey alone is refused, and the page says what to do; the new password leads to the second step, which it answers
	if err := resetTo(m, uid, "a brand new password"); err != nil {
		t.Fatal(err)
	}
	exec(t, pool, `SELECT pg_sleep_until(credentials_changed_at + interval '1 millisecond') FROM users WHERE id = $1`, uid) // a use is an instant of the database's clock
	d := newAgent(t, m)
	v, chal = pkce()
	id = reqID(d.do("GET", authz(c, chal, "scope", "openid email"), nil))
	d.do("GET", "/login?request="+url.QueryEscape(id), nil)
	w = d.do("POST", "/login/passkey", url.Values{"request": {id}, "csrf": {d.cookies[cookieCSRF]}, "credential": {answer("")}})
	if w.Code != 401 || !strings.Contains(w.Body.String(), "After a password reset or change, sign in with the new password first: your passkey is asked for after it.") || d.cookies[cookieSession] != "" {
		t.Fatalf("the passkey alone after a reset: %d %s", w.Code, w.Body)
	}
	w = d.login(id, "ann@example.com", "a brand new password")
	if f = mfaPage.FindStringSubmatch(w.Body.String()); w.Code != 200 || f == nil || d.cookies[cookieSession] != "" {
		t.Fatalf("the new password: %d %s", w.Code, w.Body)
	}
	if amr := signIn(d, d.do("POST", "/mfa/passkey", step(d.cookies[cookieCSRF], answer(f[2]))), id, v); !slices.Equal(amr, []any{"pwd", "hwk", "mfa"}) {
		t.Errorf("the ID token after a reset: amr %v", amr)
	}
}

// The page of the second step sends a person to what they have, whether no passkey was used or the authenticator is locked: never to a code there is none of.
func TestThePagesOfASecondStepNameWhatThePersonHas(t *testing.T) {
	t.Parallel()
	const lost = "“You have none of these any more?” below."
	for name, tc := range map[string]struct {
		has            Page
		passkey, error string // the ends of what a press with no passkey says ("" for no such words), and of what a locked authenticator says
	}{
		"an app and codes":                      {Page{Authenticator: true, CodesLeft: 3, Options: "/o"}, "Use a code of your authenticator app, or a recovery code, in its place.", ""},
		"an app":                                {Page{Authenticator: true, Options: "/o"}, "Use a code of your authenticator app in its place.", ""},
		"codes":                                 {Page{CodesLeft: 3, Options: "/o"}, "Use a recovery code in its place.", ""},
		"a passkey alone":                       {Page{Options: "/o"}, "Use the device or the security key that has it. If you have it no more, open " + lost, ""},
		"an app that is locked, and codes":      {Page{Authenticator: true, Locked: true, CodesLeft: 3, Options: "/o"}, "Use a recovery code in its place.", "Use a recovery code."},
		"an app that is locked":                 {Page{Authenticator: true, Locked: true, Options: "/o"}, "Use the device or the security key that has it. If you have it no more, open " + lost, "Use your passkey."},
		"an app that is locked, and no passkey": {Page{Authenticator: true, Locked: true}, "", "Open " + lost},
	} {
		var b strings.Builder
		if err := template.Must(pages.Clone()).ExecuteTemplate(&b, "mfa", tc.has); err != nil { // (a template that has run is cloned no more)
			t.Fatal(err)
		}
		body := b.String()
		if want := "No passkey was used. There may be none for this application on this device. " + tc.passkey + "</p>"; strings.Contains(body, "No passkey was used.") != (tc.passkey != "") || tc.passkey != "" && !strings.Contains(body, want) {
			t.Errorf("%s: no passkey was used: want %q in %s", name, want, body)
		}
		if want := "Too many codes of your authenticator were wrong. " + tc.error + "</p>"; tc.has.Locked && !strings.Contains(body, want) {
			t.Errorf("%s: locked: want %q in %s", name, want, body)
		}
		if tc.has.Locked && strings.Contains(body, "The six digits the app shows now") {
			t.Errorf("%s: a locked authenticator is asked for its code", name)
		}
	}
}

// A passkey's transports are at most 200 characters (the handler keeps only the names of §5.8.4, once each, so a
// browser's list never reaches it; the bound is the schema's, for any writer): 200 are taken, 201 refused.
func TestAPasskeysTransportsAreAtMost200Characters(t *testing.T) {
	t.Parallel()
	m, _, _ := pm(t)
	uid := signed(t, m, "ann@example.com", goodPassword, true)
	create := func(transports string) error {
		return z0.Do(appCtx(m), z0.AsHandler(m.self), func(tx z0.Tx) error {
			_, err := tx.Create("passkey", map[string]any{"name": "p", "transports": transports, "user_id": uid})
			return err
		})
	}
	if err := create(strings.Repeat("u", 200)); err != nil {
		t.Errorf("200 characters: %v", err)
	}
	if err := create(strings.Repeat("u", 201)); err == nil {
		t.Error("201 characters were taken")
	}
}
