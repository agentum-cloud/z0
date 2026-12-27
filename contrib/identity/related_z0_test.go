// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/contrib/identity"
	"github.com/agentum-cloud/z0/contrib/identity/internal/webauthn/webauthntest"
)

// An application that moved: its passkeys are of the old address, and it has named the new one, which is of another site (WebAuthn Level 3 §5.11).
const (
	oldHost   = "lan-shop.example.app"
	oldOrigin = "https://" + oldHost
	newOrigin = "https://lanshop.com"
)

// registerAt registers key, and signInAt signs in with it, on a page of the origin.
func (r *tokRig) registerAt(t *testing.T, id, token, origin string, key *webauthntest.Authenticator, hdr ...string) (int, map[string]any) {
	t.Helper()
	_, opts := r.beginPasskey(t, id, token)
	c, out, _ := r.do(t, "POST", "/users/"+id+"/add_passkey", token, jsonAny(key.RegistrationJSON(s(opts, "challenge"), origin, oldHost)), hdr...)
	return c, out
}

func (r *tokRig) signInAt(t *testing.T, origin string, key *webauthntest.Authenticator, hdr ...string) (code int, body map[string]any) {
	t.Helper()
	r.sql(t, `DELETE FROM attempt`)
	_, opts := r.passkeyOptions(t, "")
	body = key.AuthenticationJSON(s(opts, "challenge"), origin, oldHost)
	c, _, _ := r.do(t, "POST", "/auth/login/passkey", "", jsonAny(body), hdr...)
	return c, body
}

// Bob's passkey of the old address signs in at the new one, one made at the new address signs in at the old, and both are of one RP ID. A page of an origin that
// is not named registers nothing and signs nobody in, whatever the headers of the request say of where it is from, and its challenge is spent. The names are the application's word at its start: the same passkeys work under another list, but at an origin that is no longer in it.
// Law: Passkey.named_only
// Law: Passkey.naming_moves_nothing_else
// The control, an origin read from the request: Passkey.request_origin_admits_any.
func TestAPasskeySignsInAtEveryOriginThatIsNamed(t *testing.T) {
	t.Parallel()
	r := newTokRig(t, identity.WithPasskeys(oldHost, newOrigin, oldOrigin))
	bob, tk := r.user(t, "bob@example.com")
	old := webauthntest.New(webauthntest.ES256, handleOf(t, bob))
	if c, out := r.registerAt(t, bob, s(tk, "access_token"), oldOrigin, old); c != 201 {
		t.Fatalf("a passkey of the old address: %d %v", c, out)
	}
	for _, origin := range []string{newOrigin, oldOrigin} {
		if c, _ := r.signInAt(t, origin, old); c != 200 {
			t.Errorf("the passkey of the old address at %s: %d", origin, c)
		}
	}
	_, opts := r.passkeyOptions(t, "")
	c, out := r.postAssertion(t, old.AuthenticationJSON(s(opts, "challenge"), newOrigin, oldHost))
	if c != 200 || opts["rpId"] != oldHost {
		t.Fatalf("the sign-in at the new address: %d %v, with the options %v", c, out, opts)
	}
	mfa := s(out, "access_token")
	made := webauthntest.New(webauthntest.EdDSA, handleOf(t, bob))
	if c, out := r.registerAt(t, bob, mfa, newOrigin, made); c != 201 {
		t.Fatalf("a passkey made at the new address: %d %v", c, out)
	}
	if c, _ := r.signInAt(t, oldOrigin, made); c != 200 {
		t.Errorf("the passkey made at the new address, at the old one: %d", c)
	}

	before := r.count(t, `SELECT count(*) FROM passkeys`)
	for what, origin := range map[string]string{"another site": "https://evil.example", "below the new address": "https://www.lanshop.com", "the new address on http": "http://lanshop.com",
		"the new address on another port": newOrigin + ":8443", "the default port written out": newOrigin + ":443", "a last dot": newOrigin + ".", "upper case": "https://Lanshop.com", "the RP ID's site, not named": "https://www." + oldHost, "none": ""} {
		host := strings.TrimPrefix(origin, "https://")
		lie := []string{"X-Forwarded-Host", host, "X-Forwarded-Proto", "https", "Forwarded", "host=" + host + ";proto=https", "Referer", origin + "/"}
		c, body := r.signInAt(t, origin, old, lie...)
		if c != 401 {
			t.Errorf("%s signs in: %d", what, c)
		}
		if c, _ := r.postAssertion(t, body); c != 401 || r.count(t, `SELECT count(*) FROM passkey_challenge WHERE purpose = 'authentication'`) != 0 {
			t.Errorf("%s: the challenge is not spent: %d", what, c)
		}
		if c, out := r.registerAt(t, bob, mfa, origin, webauthntest.New(webauthntest.ES256, handleOf(t, bob)), lie...); c != 400 || s(out, "code") != "invalid_passkey" {
			t.Errorf("%s registers: %d %v", what, c, out)
		}
	}
	if c, _ := r.signInAt(t, "https://evil.example", old, "Origin", "https://evil.example", "Sec-Fetch-Site", "same-origin"); c/100 == 2 {
		t.Errorf("another site signs in with an Origin of its own: %d", c)
	}
	r.sql(t, `DELETE FROM passkey_challenge`) // (core has refused that request before it was read)
	if n := r.count(t, `SELECT count(*) FROM passkeys`); n != before || r.count(t, `SELECT count(*) FROM passkey_challenge`) != 0 {
		t.Errorf("the origins that are not named left %d passkeys, want %d, or a challenge", n, before)
	}
}

// The document the browsers read at the RP ID holds the origins of other sites that are named, those alone, at every host the application takes requests for
// (Z0_ALLOWED_HOSTS; here localhost and the addresses) and with no provider too; its bytes do not follow the request. With no such origin there is no document.
// Law: Passkey.two_lists
func TestTheDocumentOfTheOriginsIsWhatIsNamed(t *testing.T) {
	t.Parallel()
	get := func(r *tokRig, host string, hdr ...string) (int, string, http.Header) {
		t.Helper()
		req, err := http.NewRequest("GET", r.srv.URL+"/.well-known/webauthn", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Host = host
		for i := 0; i+1 < len(hdr); i += 2 {
			req.Header.Set(hdr[i], hdr[i+1])
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = res.Body.Close() }()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, strings.TrimSpace(string(b)), res.Header
	}
	named := identity.WithPasskeys(oldHost, newOrigin, oldOrigin, "https://lanshop.co.uk")
	for what, r := range map[string]*tokRig{"no provider": newTokRig(t, named), "a provider": buildRig(t, rigSpec{edit: func(c *identity.Config) { c.Issuer = resource }, opts: []identity.Option{named}})} {
		for _, host := range []string{"localhost", "127.0.0.1", "[::1]:8443", "203.0.113.7"} {
			c, body, h := get(r, host, "Origin", "https://evil.example", "X-Forwarded-Host", "evil.example", "Forwarded", "host=evil.example")
			if c != 200 || body != `{"origins":["https://lanshop.com","https://lanshop.co.uk"]}` || h.Get("Content-Type") != "application/json" || len(h.Values("Set-Cookie")) != 0 {
				t.Errorf("%s, asked as %s: %d %s %v", what, host, c, body, h)
			}
		}
	}
	for what, opts := range map[string][]identity.Option{"no option": nil, "every origin on the RP ID": {identity.WithPasskeys("example.com", "https://app.example.com", "https://example.com")}} {
		if c, body, _ := get(newTokRig(t, opts...), "localhost"); c != 404 || strings.Contains(body, "origins") || !strings.Contains(body, "no_such_path") {
			t.Errorf("%s: %d %s", what, c, body)
		}
	}
}
