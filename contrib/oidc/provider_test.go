// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package oidc

import (
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentum-cloud/z0"
	jose "github.com/go-jose/go-jose/v4"
)

var t0 = time.Unix(1_800_000_000, 0) // the clock of the tests

// clock is a time the test moves.
type clock struct{ ns atomic.Int64 }

func newClock() *clock                   { c := &clock{}; c.ns.Store(t0.UnixNano()); return c }
func (c *clock) now() time.Time          { return time.Unix(0, c.ns.Load()) }
func (c *clock) advance(d time.Duration) { c.ns.Add(int64(d)) }

func withClock(c *clock) Option { return func(cf *config) { cf.now = c.now } }

// key is a signing key of a test: its private half signs, its public half may be published by a provider.
type key struct {
	kid, alg string
	priv     any
	pub      jose.JSONWebKey
}

var rsaKey = sync.OnceValue(func() *rsa.PrivateKey {
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic(err)
	}
	return k
})

func newKey(t *testing.T, kid, alg string) key {
	t.Helper()
	var priv, pub any
	switch {
	case strings.HasPrefix(alg, "RS"), strings.HasPrefix(alg, "PS"):
		k := rsaKey()
		priv, pub = k, &k.PublicKey
	case alg == "ES256":
		k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		priv, pub = k, &k.PublicKey
	case alg == "EdDSA":
		p, k, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		priv, pub = k, p
	default:
		t.Fatalf("no key for %s", alg)
	}
	return key{kid, alg, priv, jose.JSONWebKey{Key: pub, KeyID: kid, Algorithm: alg, Use: "sig"}}
}

// sign makes a compact JWT of claims with the algorithm and key id given (they may differ from the key's own).
func sign(t *testing.T, alg, kid string, priv any, claims map[string]any) string {
	t.Helper()
	return signTyp(t, "JWT", alg, kid, priv, claims)
}

// signTyp is sign with the typ of the JWS header given ("-" leaves it out).
func signTyp(t *testing.T, typ, alg, kid string, priv any, claims map[string]any) string {
	t.Helper()
	payload, err := json.Marshal(claims)
	if err != nil {
		t.Fatal(err)
	}
	return signPayload(t, typ, alg, kid, priv, payload)
}

// signPayload signs the bytes given, which need not be JSON.
func signPayload(t *testing.T, typ, alg, kid string, priv any, payload []byte) string {
	t.Helper()
	so := &jose.SignerOptions{}
	if typ != "-" {
		so = so.WithType(jose.ContentType(typ))
	}
	s, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.SignatureAlgorithm(alg), Key: jose.JSONWebKey{Key: priv, KeyID: kid}}, so)
	if err != nil {
		t.Fatal(err)
	}
	jws, err := s.Sign(payload)
	if err != nil {
		t.Fatal(err)
	}
	tok, err := jws.CompactSerialize()
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

func (k key) signTyp(t *testing.T, typ string, claims map[string]any) string {
	return signTyp(t, typ, k.alg, k.kid, k.priv, claims)
}

func (k key) sign(t *testing.T, claims map[string]any) string {
	return sign(t, k.alg, k.kid, k.priv, claims)
}

// provider is a fake OpenID Connect provider: a discovery document and a key set, with counters and switches.
type provider struct {
	srv                *httptest.Server
	issuer             string // what the discovery document says
	jwksURI            string // what it says of the key set, when not empty
	discTo, jwksTo     string // where /.well-known/openid-configuration and /redirect redirect to, when not empty
	discHits, jwksHits atomic.Int32
	jwksStatus         atomic.Int32           // 0 is 200
	jwksDelay          atomic.Int64           // ns
	jwksPad            atomic.Int64           // bytes of padding in the key set
	jwksRaw            atomic.Pointer[string] // the body of the key set, instead of the published keys, when set
	mu                 sync.Mutex
	published          []jose.JSONWebKey
}

func newProvider(t *testing.T, keys ...key) *provider {
	t.Helper()
	p := &provider{}
	p.srv = httptest.NewServer(http.HandlerFunc(p.serve))
	t.Cleanup(p.srv.Close)
	p.issuer = p.srv.URL
	p.publish(keys...)
	return p
}

func (p *provider) publish(keys ...key) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, k := range keys {
		p.published = append(p.published, k.pub)
	}
}

func (p *provider) serve(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/redirect":
		http.Redirect(w, r, p.jwksTo, http.StatusFound)
	case "/.well-known/openid-configuration":
		p.discHits.Add(1)
		if p.discTo != "" {
			http.Redirect(w, r, p.discTo, http.StatusFound)
			return
		}
		uri := p.srv.URL + "/jwks"
		if p.jwksURI != "" {
			uri = p.jwksURI
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer": p.issuer, "jwks_uri": uri,
			"authorization_endpoint": p.srv.URL + "/auth", "token_endpoint": p.srv.URL + "/token",
			"padding": strings.Repeat("x", int(p.jwksPad.Load())), // the same padding bloats the discovery document
		})
	case "/jwks":
		p.jwksHits.Add(1)
		time.Sleep(time.Duration(p.jwksDelay.Load()))
		if s := p.jwksStatus.Load(); s != 0 {
			http.Error(w, "down", int(s))
			return
		}
		if raw := p.jwksRaw.Load(); raw != nil {
			_, _ = w.Write([]byte(*raw))
			return
		}
		p.mu.Lock()
		set := map[string]any{"keys": p.published, "padding": strings.Repeat("x", int(p.jwksPad.Load()))}
		p.mu.Unlock()
		_ = json.NewEncoder(w).Encode(set)
	default:
		http.NotFound(w, r)
	}
}

// claims is a good claim set of the provider; kv pairs set (or, with nil, delete) claims.
func (p *provider) claims(kv ...any) map[string]any {
	c := map[string]any{
		"iss": p.srv.URL, "sub": "user-1", "aud": []string{"https://api.example.com"},
		"iat": t0.Unix(), "exp": t0.Add(time.Hour).Unix(), "scope": "read write",
	}
	for i := 0; i+1 < len(kv); i += 2 {
		if kv[i+1] == nil {
			delete(c, kv[i].(string))
		} else {
			c[kv[i].(string)] = kv[i+1]
		}
	}
	return c
}

// verifier is New against p with the clock fixed at t0.
func verifierOf(t *testing.T, p *provider, opts ...Option) (z0.Verifier, *clock) {
	t.Helper()
	c := newClock()
	v, err := New(context.Background(), p.srv.URL, append([]Option{withClock(c)}, opts...)...)
	if err != nil {
		t.Fatal(err)
	}
	return v, c
}

func accept(t *testing.T, v z0.Verifier, tok string) z0.Principal {
	t.Helper()
	p, err := v(context.Background(), tok)
	if err != nil {
		t.Fatalf("refused: %v", err)
	}
	return p
}

// refuse wants ErrInvalidToken and an error text with neither the token nor a marker claim value in it.
func refuse(t *testing.T, v z0.Verifier, tok string) {
	t.Helper()
	_, err := v(context.Background(), tok)
	if !errors.Is(err, z0.ErrInvalidToken) {
		t.Fatalf("got %v, want ErrInvalidToken", err)
	}
	leaks(t, err, tok)
}

// outage wants an error that is not ErrInvalidToken: z0 answers 503 for it.
func outage(t *testing.T, v z0.Verifier, tok string) {
	t.Helper()
	_, err := v(context.Background(), tok)
	if err == nil || errors.Is(err, z0.ErrInvalidToken) {
		t.Fatalf("got %v, want an error that is not ErrInvalidToken", err)
	}
	leaks(t, err, tok)
}

func leaks(t *testing.T, err error, tok string) {
	t.Helper()
	if (len(tok) > 8 && strings.Contains(err.Error(), tok)) || strings.Contains(err.Error(), "SECRET") {
		t.Errorf("the error holds the token or a claim: %q", err)
	}
}
