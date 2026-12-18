// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package oidc

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/identity/internal/jose"
)

func TestValidTokenGivesThePrincipal(t *testing.T) {
	t.Parallel()
	for _, alg := range []string{"RS256", "ES256", "EdDSA"} {
		k := newKey(t, "k-"+alg, alg)
		p := newProvider(t, k)
		v, _ := verifierOf(t, p)
		got := accept(t, v, k.sign(t, p.claims("aud", []string{"https://api.example.com", "https://api.example.com/mcp"}, "groups", []string{"ops"})))
		if got.Actor != "user-1" || !slices.Equal(got.Scopes, []string{"read", "write"}) ||
			!slices.Equal(got.Audience, []string{"https://api.example.com", "https://api.example.com/mcp"}) {
			t.Errorf("%s: %+v", alg, got)
		}
		if g, _ := got.Claims["groups"].([]any); len(g) != 1 || g[0] != "ops" || got.Claims["iss"] != p.srv.URL {
			t.Errorf("%s: claims %v", alg, got.Claims)
		}
	}
}

func TestAudienceAndScopeShapes(t *testing.T) {
	t.Parallel()
	k := newKey(t, "k", "RS256")
	p := newProvider(t, k)
	v, _ := verifierOf(t, p)
	for _, c := range []struct {
		name   string
		kv     []any
		aud    []string
		scopes []string
	}{
		{"aud is a string", []any{"aud", "https://api.example.com"}, []string{"https://api.example.com"}, []string{"read", "write"}},
		{"scp is an array", []any{"scope", nil, "scp", []string{"a", "b"}}, []string{"https://api.example.com"}, []string{"a", "b"}},
		{"scp is a string", []any{"scope", nil, "scp", "a  b"}, []string{"https://api.example.com"}, []string{"a", "b"}},
		{"scope wins over scp", []any{"scp", []string{"x"}}, []string{"https://api.example.com"}, []string{"read", "write"}},
		{"no scope", []any{"scope", nil}, []string{"https://api.example.com"}, nil},
		{"no aud", []any{"aud", nil}, nil, []string{"read", "write"}},
	} {
		got := accept(t, v, k.sign(t, p.claims(c.kv...)))
		if !slices.Equal(got.Audience, c.aud) || !slices.Equal(got.Scopes, c.scopes) {
			t.Errorf("%s: %+v", c.name, got)
		}
	}
	for _, kv := range [][]any{{"aud", 7}, {"aud", []any{"a", 1}}, {"scope", 7}, {"scope", nil, "scp", map[string]any{}}, {"sub", 7}, {"sub", ""}, {"sub", "a\x00b"}, {"sub", strings.Repeat("a", 256)}, {"sub", nil}} {
		refuse(t, v, k.sign(t, p.claims(kv...)))
	}
}

func TestTime(t *testing.T) {
	t.Parallel()
	k := newKey(t, "k", "ES256")
	p := newProvider(t, k)
	v, c := verifierOf(t, p)
	exp := func(late time.Duration) string { return k.sign(t, p.claims("exp", t0.Add(-late).Unix())) }
	accept(t, v, exp(29*time.Second))
	refuse(t, v, exp(31*time.Second))
	refuse(t, v, k.sign(t, p.claims("exp", nil)))
	refuse(t, v, k.sign(t, p.claims("exp", "soon")))
	nbf := func(early time.Duration) string { return k.sign(t, p.claims("nbf", t0.Add(early).Unix())) }
	accept(t, v, nbf(29*time.Second))
	refuse(t, v, nbf(31*time.Second))
	refuse(t, v, k.sign(t, p.claims("nbf", "later")))
	c.advance(2 * time.Hour) // the token of t0 expires with the clock
	refuse(t, v, k.sign(t, p.claims()))

	v, _ = verifierOf(t, p, WithClockSkew(0))
	accept(t, v, exp(0))
	refuse(t, v, exp(time.Second))
	v, _ = verifierOf(t, p, WithClockSkew(5*time.Minute))
	accept(t, v, exp(299*time.Second))
	for _, d := range []time.Duration{-1, 5*time.Minute + 1} {
		if _, err := New(context.Background(), p.srv.URL, WithClockSkew(d)); err == nil {
			t.Errorf("WithClockSkew(%v) was accepted", d)
		}
	}
}

func TestIssuerIsExact(t *testing.T) {
	t.Parallel()
	k := newKey(t, "k", "RS256")
	p := newProvider(t, k)
	v, _ := verifierOf(t, p)
	accept(t, v, k.sign(t, p.claims()))
	for _, iss := range []any{p.srv.URL + "/", "https://evil.example.com", strings.ToUpper(p.srv.URL), "", nil, 7} {
		refuse(t, v, k.sign(t, p.claims("iss", iss)))
	}
}

func b64(s string) string { return base64.RawURLEncoding.EncodeToString([]byte(s)) }

func TestOnlyTheAllowedAlgorithms(t *testing.T) {
	t.Parallel()
	k := newKey(t, "k", "RS256")
	p := newProvider(t, k)
	v, _ := verifierOf(t, p)
	body, _ := json.Marshal(p.claims())
	for _, hdr := range []string{`{"alg":"none"}`, `{"alg":"none","kid":"k"}`, `{"alg":"None","kid":"k"}`, `{"alg":"","kid":"k"}`, `{"kid":"k"}`} {
		refuse(t, v, b64(hdr)+"."+b64(string(body))+".")
		refuse(t, v, b64(hdr)+"."+b64(string(body))+"."+b64("x"))
	}
	// the classic confusion: HS256 with the public key, which everybody has, as the secret
	pub, err := x509.MarshalPKIXPublicKey(k.priv.(*rsa.PrivateKey).Public())
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range [][]byte{pub, pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pub})} {
		refuse(t, v, sign(t, "HS256", "k", secret, p.claims()))
		refuse(t, v, sign(t, "HS512", "k", secret, p.claims()))
	}
	// a key the provider does not publish, under the kid of one it does, and under another
	stranger := newKey(t, "k", "ES256")
	refuse(t, v, stranger.sign(t, p.claims()))
	refuse(t, v, sign(t, "ES256", "other", stranger.priv, p.claims()))
	// the right algorithm for the key is not enough: RS384 is not on the list
	k384 := newKey(t, "k", "RS384")
	refuse(t, v, k384.sign(t, p.claims()))
	// a key with an alg takes that alg only (RFC 7517 section 4.4): the same RSA key is published for RS384 as well
	v, _ = verifierOf(t, p, WithAlgorithms("RS384"))
	outage(t, v, k384.sign(t, p.claims())) // the set holds no key for the list
	p.publish(k384)
	v, _ = verifierOf(t, p, WithAlgorithms("RS384"))
	accept(t, v, k384.sign(t, p.claims()))
	refuse(t, v, k.sign(t, p.claims()))
	for _, algs := range [][]string{{"none"}, {"HS256"}, {"RS256", "HS256"}, {"rs256"}, {}} {
		if _, err := New(context.Background(), p.srv.URL, WithAlgorithms(algs...)); err == nil {
			t.Errorf("WithAlgorithms(%v) was accepted", algs)
		}
	}
}

func TestUnknownKeyRefreshIsLimited(t *testing.T) {
	t.Parallel()
	a, b, stranger := newKey(t, "a", "RS256"), newKey(t, "b", "ES256"), newKey(t, "x", "ES256")
	p := newProvider(t, a)
	v, c := verifierOf(t, p)
	hits := func(want int32) {
		t.Helper()
		if got := p.jwksHits.Load(); got != want {
			t.Fatalf("%d requests for the key set, want %d", got, want)
		}
	}
	accept(t, v, a.sign(t, p.claims()))
	hits(1)
	accept(t, v, a.sign(t, p.claims()))
	hits(1) // a known key is in the cache

	p.publish(b) // b rotates in just after the fetch: it is found after the interval, not before
	refuse(t, v, b.sign(t, p.claims()))
	for i := range 100 { // a client that sends a random kid on every request
		refuse(t, v, sign(t, "ES256", "r"+strconv.Itoa(i), stranger.priv, p.claims()))
	}
	refuse(t, v, sign(t, "ES256", "a", stranger.priv, p.claims())) // a known kid with a bad signature asks for keys as well
	hits(1)

	c.advance(11 * time.Second)
	accept(t, v, b.sign(t, p.claims()))
	hits(2)
	refuse(t, v, stranger.sign(t, p.claims()))
	hits(2)
	c.advance(11 * time.Second)
	refuse(t, v, stranger.sign(t, p.claims()))
	hits(3) // one request per interval, not none

	v, _ = verifierOf(t, p, WithKeyRefresh(0))
	for range 3 {
		refuse(t, v, stranger.sign(t, p.claims()))
	}
	hits(6)
}

func TestColdStartAsksOnce(t *testing.T) {
	t.Parallel()
	k := newKey(t, "k", "ES256")
	p := newProvider(t, k)
	v, _ := verifierOf(t, p)
	tok := k.sign(t, p.claims())
	var wg sync.WaitGroup
	for range 50 {
		wg.Go(func() {
			if _, err := v(context.Background(), tok); err != nil {
				t.Errorf("refused: %v", err)
			}
		})
	}
	wg.Wait()
	if n := p.jwksHits.Load(); n != 1 {
		t.Errorf("%d requests for the key set, want 1", n)
	}
}

func TestAnOutageIsNotAnInvalidToken(t *testing.T) {
	t.Parallel()
	a, b := newKey(t, "a", "RS256"), newKey(t, "b", "ES256")
	p := newProvider(t, a)
	v, c := verifierOf(t, p)
	accept(t, v, a.sign(t, p.claims()))

	p.jwksStatus.Store(503)
	p.publish(b)
	c.advance(11 * time.Second)
	outage(t, v, b.sign(t, p.claims()))
	outage(t, v, b.sign(t, p.claims())) // the same failure until the interval is over, with no request
	if n := p.jwksHits.Load(); n != 2 {
		t.Errorf("%d requests for the key set, want 2", n)
	}
	accept(t, v, a.sign(t, p.claims())) // the cache still serves a key it holds

	p.jwksStatus.Store(0)
	c.advance(11 * time.Second)
	accept(t, v, b.sign(t, p.claims()))

	// it never had the keys: a cold start in an outage
	p.jwksStatus.Store(500)
	v, _ = verifierOf(t, p)
	outage(t, v, a.sign(t, p.claims()))
	p.jwksStatus.Store(0)
	v, _ = verifierOf(t, p)
	p.srv.Close()
	outage(t, v, a.sign(t, p.claims())) // refused connection
}

func TestAKeySetThatDoesNotAnswerInTimeOrIsTooBig(t *testing.T) {
	t.Parallel()
	k := newKey(t, "k", "RS256")
	p := newProvider(t, k)
	// the timeout covers the discovery too: one second, so a loaded machine still discovers; the key set waits ten times longer
	v, _ := verifierOf(t, p, WithHTTPClient(&http.Client{Timeout: time.Second}))
	p.jwksDelay.Store(int64(10 * time.Second))
	outage(t, v, k.sign(t, p.claims()))

	p.jwksDelay.Store(0)
	p.jwksPad.Store(2 << 20)
	v, _ = verifierOf(t, p, WithJWKS(p.srv.URL+"/jwks"))
	outage(t, v, k.sign(t, p.claims()))
	if _, err := New(context.Background(), p.srv.URL); err == nil {
		t.Error("a discovery document of 2 MiB was accepted")
	}
}

// status answers with another status and the body of the 200 answer.
type status int

func (s status) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := http.DefaultTransport.RoundTrip(r)
	if err == nil {
		resp.StatusCode = int(s)
	}
	return resp, err
}

// OpenID Connect Discovery section 4: only a 200 answer is read, however good the body of another is.
func TestOnlyA200AnswerIsRead(t *testing.T) {
	t.Parallel()
	k := newKey(t, "k", "RS256")
	p := newProvider(t, k)
	for _, s := range []status{203, 404, 500} {
		hc := WithHTTPClient(&http.Client{Transport: s})
		if _, err := New(context.Background(), p.srv.URL, hc); err == nil {
			t.Errorf("a discovery document with status %d was accepted", s)
		}
		v, _ := verifierOf(t, p, hc, WithJWKS(p.srv.URL+"/jwks"))
		outage(t, v, k.sign(t, p.claims()))
	}
}

func TestCancelledRequestsAreNotAVerdict(t *testing.T) {
	t.Parallel()
	k := newKey(t, "k", "RS256")
	p := newProvider(t, k)
	v, _ := verifierOf(t, p)
	p.jwksDelay.Store(int64(200 * time.Millisecond))
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, err := v(ctx, k.sign(t, p.claims())); err == nil || errors.Is(err, z0.ErrInvalidToken) || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("got %v, want the deadline", err)
	}
	time.Sleep(300 * time.Millisecond) // the fetch of the first request ends in its own time
	accept(t, v, k.sign(t, p.claims()))
}

func TestDiscovery(t *testing.T) {
	t.Parallel()
	k := newKey(t, "k", "RS256")
	for _, issuer := range []string{"https://other.example.com", "SELF/", "SELF/x"} {
		p := newProvider(t, k)
		p.issuer = strings.Replace(issuer, "SELF", p.srv.URL, 1)
		if _, err := New(context.Background(), p.srv.URL); err == nil {
			t.Errorf("a discovery document of issuer %s for %s was accepted", p.issuer, p.srv.URL)
		}
	}
	empty := httptest.NewServer(http.NotFoundHandler())
	defer empty.Close()
	if _, err := New(context.Background(), empty.URL); err == nil {
		t.Error("a provider with no discovery document was accepted")
	}

	p := newProvider(t, k)
	v, _ := verifierOf(t, p, WithJWKS(p.srv.URL+"/jwks"))
	accept(t, v, k.sign(t, p.claims()))
	if n := p.discHits.Load(); n != 0 {
		t.Errorf("WithJWKS made %d discovery requests", n)
	}
	for _, c := range []struct{ issuer, jwks string }{
		{"http://idp.example.com", p.srv.URL + "/jwks"}, {"ftp://idp.example.com", ""}, {"idp.example.com", ""}, {"https://u:p@idp.example.com", ""},
		{p.srv.URL, "http://idp.example.com/jwks"},
	} {
		if _, err := New(context.Background(), c.issuer, WithJWKS(c.jwks)); err == nil {
			t.Errorf("issuer %q and key set %q were accepted", c.issuer, c.jwks)
		}
	}
	p.jwksURI = "http://idp.example.com/jwks"
	if _, err := New(context.Background(), p.srv.URL); err == nil {
		t.Error("a discovery document with an http key set was accepted")
	}
}

func TestWhatIsNotAJWT(t *testing.T) {
	t.Parallel()
	k := newKey(t, "k", "RS256")
	p := newProvider(t, k)
	v, _ := verifierOf(t, p)
	good := k.sign(t, p.claims())
	for _, tok := range []string{
		"", " ", "garbage", "a.b.c", "!!!.@@@.###", "...", "a.b.", ".b.c", "a.b.c.d.e", b64("{}") + "." + b64("{}") + "." + b64("x"),
		"0123456789abcdef0123456789abcdef01234567", // an opaque access token
		strings.Repeat("a", 1<<20), strings.Repeat("a.", 1<<19), good + good, good + "x", "x" + good, good[:len(good)-4], good + "\x00",
		strings.Repeat("a", 16<<10) + "." + b64("{}") + "." + b64("x"),
	} {
		refuse(t, v, tok)
	}
	// the payload is not a JSON object
	for _, payload := range []string{"null", "[]", "7", `"s"`, "{", ""} {
		tok := signPayload(t, "-", "RS256", "k", k.priv, []byte(payload))
		refuse(t, v, tok)
	}
}

func TestErrorsNeverHoldTheClaims(t *testing.T) {
	t.Parallel()
	k := newKey(t, "k", "RS256")
	p := newProvider(t, k)
	v, c := verifierOf(t, p)
	for _, tok := range []string{
		k.sign(t, p.claims("iss", "https://SECRET.example.com")), k.sign(t, p.claims("sub", nil, "aud", "SECRET")),
		k.sign(t, p.claims("exp", t0.Add(-time.Hour).Unix(), "sub", "SECRET")), k.sign(t, p.claims("nbf", "SECRET")),
	} {
		refuse(t, v, tok) // refuse fails on a SECRET in the error
	}
	c.advance(0)
}

func TestTheMappersAndOptions(t *testing.T) {
	t.Parallel()
	k := newKey(t, "k", "RS256")
	p := newProvider(t, k)
	tok := k.sign(t, p.claims("realm_access", map[string]any{"roles": []any{"admin", "dev"}}))

	v, _ := verifierOf(t, p) // the Actor is the bare sub: there is no prefix, identity's Linked maps the pair to an account
	if got := accept(t, v, tok); got.Actor != "user-1" || got.Claims["iss"] != p.srv.URL {
		t.Errorf("actor %q iss %v", got.Actor, got.Claims["iss"])
	}

	v, _ = verifierOf(t, p, WithClaims(func(cl map[string]any, pr z0.Principal) (z0.Principal, error) {
		ra, _ := cl["realm_access"].(map[string]any)
		for _, r := range ra["roles"].([]any) {
			pr.Scopes = append(pr.Scopes, "role:"+r.(string))
		}
		return pr, nil
	}))
	if got := accept(t, v, tok); !slices.Equal(got.Scopes, []string{"read", "write", "role:admin", "role:dev"}) {
		t.Errorf("scopes %v", got.Scopes)
	}

	v, _ = verifierOf(t, p, WithClaims(func(map[string]any, z0.Principal) (z0.Principal, error) { return z0.Principal{}, errors.New("SECRET") }))
	refuse(t, v, tok)

	v, _ = verifierOf(t, p, WithAudience("https://api.example.com"))
	accept(t, v, tok)
	v, _ = verifierOf(t, p, WithAudience("https://other.example.com"))
	refuse(t, v, tok)
}

// A redirect is not followed, whatever the refresh time: the keys of the other address are not trusted, and it is an outage.
func TestRedirectsAreNotFollowed(t *testing.T) {
	t.Parallel()
	k := newKey(t, "k", "RS256")
	for _, refresh := range []time.Duration{0, 10 * time.Second} {
		other := newProvider(t, k) // it has the keys of the token
		p := newProvider(t)
		p.jwksURI, p.jwksTo = p.srv.URL+"/redirect", other.srv.URL+"/jwks"
		v, _ := verifierOf(t, p, WithKeyRefresh(refresh))
		outage(t, v, k.sign(t, p.claims()))
		if n := other.jwksHits.Load(); n != 0 {
			t.Errorf("refresh %v: the redirect was followed (%d requests)", refresh, n)
		}
	}
	// the discovery document of another issuer that says the issuer asked for
	p := newProvider(t, k)
	other := newProvider(t, k)
	other.issuer = p.srv.URL
	p.discTo = other.srv.URL + "/.well-known/openid-configuration"
	if _, err := New(context.Background(), p.srv.URL); err == nil || errors.Is(err, z0.ErrInvalidToken) {
		t.Errorf("a redirecting discovery: %v", err)
	}
	if n := other.discHits.Load(); n != 0 {
		t.Errorf("the discovery redirect was followed (%d requests)", n)
	}
}

func TestTheTokenCap(t *testing.T) {
	t.Parallel()
	k := newKey(t, "k", "ES256")
	p := newProvider(t, k)
	v, _ := verifierOf(t, p)
	accept(t, v, k.sign(t, p.claims("pad", strings.Repeat("x", 8<<10))))
	refuse(t, v, k.sign(t, p.claims("pad", strings.Repeat("x", 16<<10))))
}

// The keys arrive between the miss in the cache and the request for a fetch, which is then throttled: the cache is looked at again.
// The clock is read at just that point, so it is where the test puts the keys.
func TestAThrottledFetchLooksInTheCacheAgain(t *testing.T) {
	t.Parallel()
	k := newKey(t, "k", "ES256")
	p := newProvider(t, k)
	set, err := json.Marshal(map[string]any{"keys": p.published})
	if err != nil {
		t.Fatal(err)
	}
	keys, err := jose.ParseForeignJWKS(set, []string{"ES256"})
	if err != nil {
		t.Fatal(err)
	}
	r := &remote{algs: []string{"ES256"}, every: time.Minute, last: t0}
	r.now = func() time.Time { r.keys = keys; return t0 } // under the lock of refresh
	v := &verifier{c: config{algs: []string{"ES256"}, now: newClock().now, skew: time.Minute}, issuer: p.srv.URL, keys: r}
	if _, err := v.verify(context.Background(), k.sign(t, p.claims())); err != nil {
		t.Errorf("refused: %v", err)
	}
	if n := p.jwksHits.Load(); n != 0 {
		t.Errorf("%d requests for the key set", n)
	}
}

// The fetch of a request that has gone away fails on its own time: the failure is kept, so that the next tokens within the
// interval are an outage and not "no key".
func TestTheGateKeepsTheFailureOfAFetchNobodyWaitsFor(t *testing.T) {
	t.Parallel()
	k := newKey(t, "k", "RS256")
	p := newProvider(t, k)
	v, _ := verifierOf(t, p)
	p.jwksStatus.Store(503)
	p.jwksDelay.Store(int64(150 * time.Millisecond))
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, err := v(ctx, k.sign(t, p.claims())); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("got %v, want the deadline", err)
	}
	time.Sleep(400 * time.Millisecond)
	outage(t, v, k.sign(t, p.claims()))
}

// A Google ID token has the client id as aud: WithAudience asks for it and WithClaims names the audience z0 compares.
func TestAnIDTokenWithTheClientIDAsAudience(t *testing.T) {
	t.Parallel()
	k := newKey(t, "k", "RS256")
	p := newProvider(t, k)
	const client = "1234987819200.apps.googleusercontent.com"
	v, _ := verifierOf(t, p, WithAudience(client), WithClaims(func(_ map[string]any, pr z0.Principal) (z0.Principal, error) {
		pr.Audience = []string{"https://api.example.com"}
		return pr, nil
	}))
	refuse(t, v, k.sign(t, p.claims("aud", client, "scope", nil, "nonce", "n"))) // as an ID token it is refused ...
	v, _ = verifierOf(t, p, WithIDTokens(), WithAudience(client), WithLoginClient(client), WithClaims(func(_ map[string]any, pr z0.Principal) (z0.Principal, error) {
		pr.Audience = []string{"https://api.example.com"}
		return pr, nil
	}))
	accept(t, v, k.sign(t, p.claims("aud", client, "scope", nil, "nonce", "n"))) // ... unless it is what the IdP sends
	got := accept(t, v, k.sign(t, p.claims("aud", client)))
	if !slices.Equal(got.Audience, []string{"https://api.example.com"}) || got.Claims["aud"] != client {
		t.Errorf("%+v", got)
	}
	refuse(t, v, k.sign(t, p.claims("aud", "another-client")))
}

// S1 (G5): the aud of an ID token is the client it was issued to, so WithIDTokens without WithAudience would pass the token of ANY client of the
// provider, once a mapper has set Audience to this API's. New refuses it; with WithAudience the check runs on the token's own aud, before the mapper.
func TestIDTokensNeedTheAudienceOfTheClient(t *testing.T) {
	t.Parallel()
	k := newKey(t, "k", "RS256")
	p := newProvider(t, k)
	if _, err := New(context.Background(), p.srv.URL, WithIDTokens(), WithLoginClient("mine")); err == nil {
		t.Fatal("WithIDTokens without WithAudience was accepted")
	}
	v, _ := verifierOf(t, p, WithIDTokens(), WithAudience("mine"), WithLoginClient("mine"), WithClaims(func(_ map[string]any, pr z0.Principal) (z0.Principal, error) {
		pr.Audience = []string{"https://api.example.com"}
		return pr, nil
	}))
	accept(t, v, k.sign(t, p.claims("aud", "mine", "scope", nil, "nonce", "n")))
	refuse(t, v, k.sign(t, p.claims("aud", "another-client", "scope", nil, "nonce", "n"))) // the mapper never widens aud
}

// RFC 9068 section 4: an access token is at+jwt; most providers send JWT or nothing, so those pass, and a token of another kind does not.
func TestTheTokenType(t *testing.T) {
	t.Parallel()
	k := newKey(t, "k", "RS256")
	p := newProvider(t, k)
	v, _ := verifierOf(t, p)
	for _, typ := range []string{"JWT", "jwt", "-", "at+jwt", "AT+JWT", "application/at+jwt", "Application/AT+JWT"} {
		accept(t, v, k.signTyp(t, typ, p.claims()))
	}
	for _, typ := range []string{"logout+jwt", "Logout+JWT", "application/logout+jwt", "secevent+jwt", "refresh+jwt", "dpop+jwt", "id_token+jwt"} {
		refuse(t, v, k.signTyp(t, typ, p.claims()))
	}
	// a typ that is not a string
	hdr := b64(`{"alg":"RS256","kid":"k","typ":7}`)
	refuse(t, v, hdr+"."+b64(`{}`)+"."+b64("x"))

	strict, _ := verifierOf(t, p, WithRequireTokenType("at+jwt"))
	for _, typ := range []string{"at+jwt", "AT+JWT", "application/at+jwt"} {
		accept(t, strict, k.signTyp(t, typ, p.claims()))
	}
	for _, typ := range []string{"JWT", "-", "logout+jwt", "id_token+jwt"} {
		refuse(t, strict, k.signTyp(t, typ, p.claims()))
	}
}

// An ID token that says JWT in its header is told by its claims: an access token never has a nonce, an at_hash or a c_hash.
func TestAnIDTokenIsToldByItsClaims(t *testing.T) {
	t.Parallel()
	k := newKey(t, "k", "RS256")
	p := newProvider(t, k)
	v, _ := verifierOf(t, p)
	for _, m := range []string{"nonce", "at_hash", "c_hash"} {
		refuse(t, v, k.sign(t, p.claims("scope", nil, m, "SECRET")))
		refuse(t, v, k.sign(t, p.claims("scope", "", m, "x")))
		accept(t, v, k.sign(t, p.claims(m, "x")))                                     // with a scope it is an access token that has a claim of that name
		accept(t, v, k.sign(t, p.claims("scope", nil, "scp", []string{"a"}, m, "x"))) // Entra's scp too
	}
	accept(t, v, k.sign(t, p.claims("scope", nil))) // no scope and no marker: still an access token

	ids, _ := verifierOf(t, p, WithIDTokens(), WithAudience("https://api.example.com"), WithLoginClient("https://api.example.com"))
	accept(t, ids, k.sign(t, p.claims("scope", nil, "nonce", "x")))
	accept(t, ids, k.signTyp(t, "id_token+jwt", p.claims()))
	refuse(t, ids, k.signTyp(t, "logout+jwt", p.claims())) // the others stay refused
}

func TestTheSubject(t *testing.T) {
	t.Parallel()
	k := newKey(t, "k", "RS256")
	p := newProvider(t, k)
	v, _ := verifierOf(t, p)
	for _, sub := range []any{" ", "   ", "\t", " ", " ", "a\nb", "a\tb", "a\x7fb", "a\u0085b", "a\u001bb", "a\x00b", "�", "a�b", "\x00", "a\u202eb", "a\u200bb", "\ufeffa", "a\u2028b", "a\u2029b", 1.5, true, []string{"a"}, map[string]any{}, nil, "", strings.Repeat("a", 256)} {
		refuse(t, v, k.sign(t, p.claims("sub", sub)))
	}
	if got := accept(t, v, k.sign(t, p.claims("sub", strings.Repeat("a", 255)))); len(got.Actor) != 255 {
		t.Errorf("%d", len(got.Actor))
	}
	for _, sub := range []string{"auth0|123", "a b", "ü-é", "名前", " a "} {
		if got := accept(t, v, k.sign(t, p.claims("sub", sub))); got.Actor != sub {
			t.Errorf("%q became %q", sub, got.Actor)
		}
	}
	// bytes that are not UTF-8, and an escape for half a pair: the decoder would turn them into U+FFFD
	for _, body := range []string{"{\"iss\":\"" + p.srv.URL + "\",\"exp\":1800003600,\"sub\":\"a\xffb\"}", "{\"iss\":\"" + p.srv.URL + "\",\"exp\":1800003600,\"sub\":\"a\\ud800b\"}"} {
		refuse(t, v, signPayload(t, "JWT", k.alg, k.kid, k.priv, []byte(body)))
	}
	refuse(t, v, signPayload(t, "JWT", k.alg, k.kid, k.priv, []byte("{\"iss\":\""+p.srv.URL+"\",\"exp\":1800003600,\"sub\":\"ab\",\"groups\":\"a\xffb\"}"))) // any claim
	good := "{\"iss\":\"" + p.srv.URL + "\",\"exp\":1800003600,\"sub\":\"ab\"}"
	accept(t, v, signPayload(t, "JWT", k.alg, k.kid, k.priv, []byte(good))) // the forged form is otherwise good
}

// An empty key set, one with no key of the allowed kind and one that is not a key set are the provider's fault (503); an unknown kid in a
// key set that has keys is the token's (401).
func TestAKeySetWithNoUsableKeyIsAnOutage(t *testing.T) {
	t.Parallel()
	k := newKey(t, "k", "RS256")
	other := newKey(t, "other", "RS256")
	enc := k
	enc.pub.Use = "enc"
	ec := newKey(t, "ec", "ES256")
	ed := newKey(t, "ed", "EdDSA")
	k384, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	p384 := key{"p384", "ES256", k384, jwkOf("p384", "", &k384.PublicKey)}
	k1024, err := rsa.GenerateKey(rand.Reader, 1024)
	if err != nil {
		t.Fatal(err)
	}
	small := key{"k", "RS256", k1024, jwkOf("k", "RS256", &k1024.PublicKey)}
	for _, c := range []struct {
		name    string
		publish []key
		raw     string
	}{
		{"empty", nil, `{"keys":[]}`},
		{"no keys member", nil, `{}`},
		{"garbage", nil, `<html>not json</html>`},
		{"only keys for encryption", []key{enc}, ""},
		{"only EC and EdDSA keys under an RS256-only list", []key{ec, ed}, ""},
		{"only a P-384 key under ES256", []key{p384}, ""},
		{"only a 1024-bit RSA key", []key{small}, ""},
	} {
		p := newProvider(t)
		p.publish(c.publish...)
		if c.raw != "" {
			p.jwksRaw.Store(&c.raw)
		}
		opts := []Option{}
		if c.name == "only EC and EdDSA keys under an RS256-only list" {
			opts = append(opts, WithAlgorithms("RS256"))
		}
		if c.name == "only a P-384 key under ES256" {
			opts = append(opts, WithAlgorithms("ES256"))
		}
		v, clk := verifierOf(t, p, opts...)
		tk := k
		if c.name == "only a P-384 key under ES256" {
			tk = ec // a token the allowed algorithm accepts
		}
		_, err := v(context.Background(), tk.sign(t, p.claims()))
		if c.raw == "" && (err == nil || !strings.Contains(err.Error(), "no usable key")) {
			t.Errorf("%s: %v", c.name, err)
		}
		outage(t, v, tk.sign(t, p.claims()))
		outage(t, v, tk.sign(t, p.claims())) // the same failure until the interval is over
		if n := p.jwksHits.Load(); n != 1 {
			t.Errorf("%s: %d requests for the key set, want 1", c.name, n)
		}
		// the provider repairs it
		p.jwksRaw.Store(nil)
		p.published = nil
		p.publish(tk)
		clk.advance(11 * time.Second)
		accept(t, v, tk.sign(t, p.claims()))
	}
	// a key set that has keys: the unknown kid is a refused token
	p := newProvider(t, k)
	v, _ := verifierOf(t, p)
	refuse(t, v, other.sign(t, p.claims()))
	accept(t, v, k.sign(t, p.claims()))
	// a short key beside a good one is skipped: its token is refused, the good key still verifies
	small.pub.Kid, small.kid = "small", "small"
	p = newProvider(t, k, small)
	v, _ = verifierOf(t, p)
	accept(t, v, k.sign(t, p.claims()))
	refuse(t, v, small.sign(t, p.claims()))
}

// What the provider answered must not make a long error; the 503 text of a key set that is not JSON holds a part of it only.
func TestTheErrorTextOfABadKeySetIsShort(t *testing.T) {
	t.Parallel()
	k := newKey(t, "k", "RS256")
	p := newProvider(t)
	raw := "SECRET" + strings.Repeat("x", 500<<10)
	p.jwksRaw.Store(&raw)
	v, _ := verifierOf(t, p)
	_, err := v(context.Background(), k.sign(t, p.claims()))
	if err == nil || errors.Is(err, z0.ErrInvalidToken) || len(err.Error()) > 400 {
		t.Errorf("%v", err)
	}
}

// With no limit on the requests for the keys every token may start a fetch: an empty key set is an outage for all of them, none is told
// that its key is unknown. Run with -race -count=5.
func TestAnEmptyKeySetIsAnOutageForConcurrentTokens(t *testing.T) {
	t.Parallel()
	k := newKey(t, "k", "RS256")
	p := newProvider(t)
	raw := `{"keys":[]}`
	p.jwksRaw.Store(&raw)
	v, _ := verifierOf(t, p, WithKeyRefresh(0))
	tok := k.sign(t, p.claims())
	var wg sync.WaitGroup
	var wrong atomic.Int32
	for range 200 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := v(context.Background(), tok); err == nil || errors.Is(err, z0.ErrInvalidToken) {
				wrong.Add(1)
			}
		}()
	}
	wg.Wait()
	if n := wrong.Load(); n != 0 {
		t.Errorf("%d of 200 tokens were not an outage", n)
	}
}

func TestRequireTokenTypeNeedsAType(t *testing.T) {
	t.Parallel()
	p := newProvider(t)
	for _, typ := range []string{"", " "} {
		if _, err := New(context.Background(), p.srv.URL, WithRequireTokenType(typ)); err == nil {
			t.Errorf("WithRequireTokenType(%q) was accepted", typ)
		}
	}
}
