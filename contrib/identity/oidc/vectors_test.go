// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The cases of this file are those of the tests of go-oidc, written anew on the signer of this package:
// Copyright 2014 CoreOS, Inc; Apache-2.0; https://github.com/coreos/go-oidc

package oidc

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentum-cloud/z0"
)

// go-oidc: TestVerify (issuer, expiry, nbf) and TestVerifyAudience. RFC 7519 sections 4.1.1 to 4.1.5.
func TestVectorsClaims(t *testing.T) {
	t.Parallel()
	k := newKey(t, "k", "RS256")
	p := newProvider(t, k)
	v, _ := verifierOf(t, p)
	hour := t0.Add(time.Hour).Unix()
	for _, c := range []struct {
		name string
		kv   []any
		ok   bool
	}{
		{"unexpired", nil, true},
		{"expiry as a float", []any{"exp", float64(hour) + 0.5}, true},
		{"expired", []any{"exp", t0.Add(-time.Hour).Unix()}, false},
		{"nbf in the past", []any{"nbf", t0.Add(-time.Hour).Unix()}, true},
		{"nbf in the future", []any{"nbf", hour}, false},
		{"nbf in the future within the skew", []any{"nbf", t0.Add(30 * time.Second).Unix()}, true},
	} {
		if _, err := v(context.Background(), k.sign(t, p.claims(c.kv...))); (err == nil) != c.ok {
			t.Errorf("%s: %v", c.name, err)
		}
	}
	// the exponent form of a NumericDate
	body := `{"iss":"` + p.srv.URL + `","sub":"a","exp":` + strconv.FormatFloat(float64(hour), 'E', -1, 64) + `}`
	accept(t, v, signPayload(t, "JWT", k.alg, k.kid, k.priv, []byte(body)))

	aud, _ := verifierOf(t, p, WithAudience("client1"))
	accept(t, aud, k.sign(t, p.claims("aud", "client1")))
	accept(t, aud, k.sign(t, p.claims("aud", []string{"client2", "client1"})))
	refuse(t, aud, k.sign(t, p.claims("aud", "client2")))
	refuse(t, aud, k.sign(t, p.claims("aud", []string{"client2", "client3"})))
}

// go-oidc: "google accounts without scheme". Here iss is exact: the form without a scheme is refused.
func TestVectorsGoogleIssuerWithoutScheme(t *testing.T) {
	t.Parallel()
	k := newKey(t, "k", "RS256")
	p := newProvider(t, k)
	v, err := New(context.Background(), "https://accounts.google.com", WithJWKS(p.srv.URL+"/jwks"), withClock(newClock()))
	if err != nil {
		t.Fatal(err)
	}
	accept(t, v, k.sign(t, p.claims("iss", "https://accounts.google.com")))
	refuse(t, v, k.sign(t, p.claims("iss", "accounts.google.com")))
}

// go-oidc: TestVerifySigningAlg, TestVerifierAlg.
func TestVectorsAlgorithms(t *testing.T) {
	t.Parallel()
	rs, es, ed, ps := newKey(t, "rs", "RS256"), newKey(t, "es", "ES256"), newKey(t, "ed", "EdDSA"), newKey(t, "ps", "PS256")
	p := newProvider(t, rs, es, ed, ps)
	for _, c := range []struct {
		name   string
		opts   []Option
		tok    key
		accept bool
	}{
		{"the default", nil, rs, true},
		{"ECDSA by default", nil, es, true},
		{"EdDSA by default", nil, ed, true},
		{"PS256 is not a default", nil, ps, false},
		{"another alg only", []Option{WithAlgorithms("RS256")}, es, false},
		{"one of many", []Option{WithAlgorithms("RS256", "ES256")}, es, true},
		{"not in the list", []Option{WithAlgorithms("RS256", "ES256")}, ed, false},
		{"asked for", []Option{WithAlgorithms("PS256")}, ps, true},
	} {
		v, _ := verifierOf(t, p, c.opts...)
		if _, err := v(context.Background(), c.tok.sign(t, p.claims())); (err == nil) != c.accept || (err != nil && !errors.Is(err, z0.ErrInvalidToken)) {
			t.Errorf("%s: %v", c.name, err)
		}
	}
}

// go-oidc: TestJWKParseWithIgnoredKeys and the unsupported keys: keys of another kind beside a good one are skipped (RFC 7517 section 5).
func TestVectorsIgnoredKeys(t *testing.T) {
	t.Parallel()
	k := newKey(t, "k", "RS256")
	p := newProvider(t)
	good := `{"kty":"RSA","kid":"k","use":"sig","n":"` + k.pub.N + `","e":"` + k.pub.E + `"}`
	raw := `{"keys":[{"kty":"EC","crv":"secp256k1","kid":"k","x":"AA","y":"AA"},{"kty":"OKP","crv":"Ed448","kid":"k","x":"AA"},` +
		`{"kty":"OKP","crv":"X448","kid":"k","x":"AA"},{"kty":"oct","kid":"k","k":"AA"},` + good + `]}`
	p.jwksRaw.Store(&raw)
	v, _ := verifierOf(t, p)
	accept(t, v, k.sign(t, p.claims()))
}

// go-oidc: TestMultipleKeysVerify and TestMismatchedKeyID (RFC 7517 section 4.5).
func TestVectorsKeyIDs(t *testing.T) {
	t.Parallel()
	a, b := newKey(t, "same", "ES256"), newKey(t, "same", "ES256")
	p := newProvider(t, a, b)
	v, _ := verifierOf(t, p)
	accept(t, v, a.sign(t, p.claims()))
	accept(t, v, b.sign(t, p.claims()))
	accept(t, v, sign(t, "ES256", "", b.priv, p.claims())) // no kid: every key is tried
	refuse(t, v, sign(t, "ES256", "Same", b.priv, p.claims()))
	if n := p.jwksHits.Load(); n != 1 {
		t.Errorf("%d requests for the key set, want 1", n)
	}
	// an unknown kid asks once more after the interval and is then refused
	v, c := verifierOf(t, p)
	accept(t, v, a.sign(t, p.claims()))
	c.advance(11 * time.Second)
	refuse(t, v, sign(t, "ES256", "other", b.priv, p.claims()))
	if n := p.jwksHits.Load(); n != 3 {
		t.Errorf("%d requests for the key set, want 3", n)
	}
}

// go-oidc: TestRotation (OpenID Connect Core section 10.1.1): the key of the new kid is found with one request and replaces the old one.
func TestVectorsRotation(t *testing.T) {
	t.Parallel()
	old, next := newKey(t, "1", "ES256"), newKey(t, "2", "ES256")
	p := newProvider(t, old)
	v, c := verifierOf(t, p)
	accept(t, v, old.sign(t, p.claims()))
	p.mu.Lock()
	p.published = []jwk{next.pub}
	p.mu.Unlock()
	c.advance(11 * time.Second)
	accept(t, v, next.sign(t, p.claims()))
	refuse(t, v, old.sign(t, p.claims()))
	if n := p.jwksHits.Load(); n != 2 {
		t.Errorf("%d requests for the key set, want 2", n)
	}
	// the provider takes every key away: the cache goes with it
	empty := `{"keys":[]}`
	p.jwksRaw.Store(&empty)
	c.advance(11 * time.Second)
	outage(t, v, old.sign(t, p.claims()))
	outage(t, v, next.sign(t, p.claims()))
}

// go-oidc: TestKeyVerifyContextCanceled and TestCanceledContext: a request that is gone is its context's error and leaves nothing behind.
func TestVectorsCanceledContext(t *testing.T) {
	t.Parallel()
	k := newKey(t, "k", "RS256")
	p := newProvider(t, k)
	v, _ := verifierOf(t, p)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	p.jwksDelay.Store(int64(100 * time.Millisecond))
	for range 2 { // starting the request for the key set, and joining it
		if _, err := v(ctx, k.sign(t, p.claims())); !errors.Is(err, context.Canceled) || errors.Is(err, z0.ErrInvalidToken) {
			t.Fatalf("got %v, want the cancellation", err)
		}
	}
	accept(t, v, k.sign(t, p.claims()))
}

// go-oidc: TestNewProvider (basic, trailing slash, mismatched issuer). Discovery sections 3 and 4.
func TestVectorsDiscovery(t *testing.T) {
	t.Parallel()
	var path, doc string
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		path = r.URL.Path
		_, _ = w.Write([]byte(doc))
	}))
	defer srv.Close()
	for _, c := range []struct {
		name, issuer, doc, path string
		ok                      bool
	}{
		{"basic", srv.URL, `{"issuer":"SELF","jwks_uri":"SELF/keys"}`, "/.well-known/openid-configuration", true},
		{"a path", srv.URL + "/realms/a", `{"issuer":"SELF/realms/a","jwks_uri":"SELF/keys"}`, "/realms/a/.well-known/openid-configuration", true},
		{"a trailing slash", srv.URL + "/", `{"issuer":"SELF/","jwks_uri":"SELF/keys"}`, "/.well-known/openid-configuration", true},
		{"mismatched issuer", srv.URL, `{"issuer":"SELF/","jwks_uri":"SELF/keys"}`, "/.well-known/openid-configuration", false},
		{"no issuer", srv.URL, `{"jwks_uri":"SELF/keys"}`, "/.well-known/openid-configuration", false},
		{"no jwks_uri", srv.URL, `{"issuer":"SELF"}`, "/.well-known/openid-configuration", false},
		{"not JSON", srv.URL, `<html>`, "/.well-known/openid-configuration", false},
	} {
		doc = strings.ReplaceAll(c.doc, "SELF", srv.URL)
		hits.Store(0)
		_, err := New(context.Background(), c.issuer)
		if (err == nil) != c.ok || path != c.path || hits.Load() != 1 {
			t.Errorf("%s: %v, %d requests, the last for %s", c.name, err, hits.Load(), path)
		}
	}
}

// RFC 7515 section 4.1 and RFC 8725 section 3.8: a key comes from the key set of the issuer and from nowhere the token says.
func TestKeysNeverComeFromTheToken(t *testing.T) {
	t.Parallel()
	good, mine := newKey(t, "k", "ES256"), newKey(t, "k", "ES256")
	p := newProvider(t, good)
	attacker := newProvider(t, mine)
	v, _ := verifierOf(t, p)
	body := []byte(`{"iss":"` + p.srv.URL + `","sub":"a","exp":` + strconv.FormatInt(t0.Add(time.Hour).Unix(), 10) + `}`)
	for _, name := range []string{"jwk", "jku", "x5u", "x5c"} {
		var value any = attacker.srv.URL + "/jwks"
		switch name {
		case "jwk":
			value = mine.pub
		case "x5c":
			value = []string{"MIIB"}
		}
		refuse(t, v, signHeader(t, map[string]any{"alg": "ES256", "kid": "k", name: value}, mine.priv, body))
	}
	if n := attacker.jwksHits.Load(); n != 0 {
		t.Errorf("%d requests to the address of the token", n)
	}
}

// RFC 7519 section 7.2 and RFC 7515 section 7.1: a nested token, a JWE, the JSON serialization and other shapes are refused before any
// request for a key.
func TestWhatIsRefusedAsksForNoKey(t *testing.T) {
	t.Parallel()
	k := newKey(t, "k", "RS256")
	p := newProvider(t, k)
	v, _ := verifierOf(t, p)
	good := k.sign(t, p.claims())
	parts := strings.Split(good, ".")
	claims := []byte(`{"iss":"` + p.srv.URL + `","sub":"a","exp":` + strconv.FormatInt(t0.Add(time.Hour).Unix(), 10) + `}`)
	nest := func(cty any) string {
		return signHeader(t, map[string]any{"alg": "RS256", "kid": "k", "cty": cty}, k.priv, claims)
	}
	for _, tok := range []string{
		nest("JWT"), nest("jwt"), nest("application/jwt"), nest(7),
		`{"payload":"` + parts[1] + `","protected":"` + parts[0] + `","signature":"` + parts[2] + `"}`,
		good + ".a.b", parts[0] + "." + parts[1], good + "=", good + "\n", k.signTyp(t, "logout+jwt", p.claims()),
		signHeader(t, map[string]any{"alg": "RS256", "kid": "k", "crit": []string{"exp"}}, k.priv, claims),
	} {
		refuse(t, v, tok)
	}
	if n := p.jwksHits.Load(); n != 0 {
		t.Errorf("%d requests for the key set", n)
	}
	accept(t, v, nest("example")) // another content type says nothing of nesting
}

// The algorithms of the caller are copied: changing the slice afterwards changes nothing.
func TestTheAlgorithmsAreCopied(t *testing.T) {
	t.Parallel()
	k := newKey(t, "k", "RS256")
	p := newProvider(t, k)
	algs := []string{"RS256"}
	v, _ := verifierOf(t, p, WithAlgorithms(algs...))
	algs[0] = "ES256"
	if got := accept(t, v, k.sign(t, p.claims())); !slices.Equal(got.Scopes, []string{"read", "write"}) {
		t.Errorf("%+v", got)
	}
}
