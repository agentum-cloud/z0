// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package oidc

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	_ "crypto/sha256" // the hashes of the algorithms
	_ "crypto/sha512"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"strings"
	"sync"
	"testing"
)

// The signer of the tests is written on the standard library; testdata of internal/jose holds tokens another library made.

// jwk is one key as a provider publishes it.
type jwk struct {
	Kty string `json:"kty"`
	Kid string `json:"kid,omitempty"`
	Alg string `json:"alg,omitempty"`
	Use string `json:"use,omitempty"`
	Crv string `json:"crv,omitempty"`
	N   string `json:"n,omitempty"`
	E   string `json:"e,omitempty"`
	X   string `json:"x,omitempty"`
	Y   string `json:"y,omitempty"`
}

func enc(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

// jwkOf is the signature key of a public key.
func jwkOf(kid, alg string, pub any) jwk {
	k := jwk{Kid: kid, Alg: alg, Use: "sig"}
	switch pub := pub.(type) {
	case *rsa.PublicKey:
		k.Kty, k.N, k.E = "RSA", enc(pub.N.Bytes()), enc(big.NewInt(int64(pub.E)).Bytes())
	case *ecdsa.PublicKey:
		b, err := pub.Bytes() // 4, x, y
		if err != nil {
			panic(err)
		}
		n := (len(b) - 1) / 2
		k.Kty, k.Crv, k.X, k.Y = "EC", pub.Curve.Params().Name, enc(b[1:1+n]), enc(b[1+n:])
	case ed25519.PublicKey:
		k.Kty, k.Crv, k.X = "OKP", "Ed25519", enc(pub)
	}
	return k
}

// key is a signing key of a test: its private half signs, its public half may be published by a provider.
type key struct {
	kid, alg string
	priv     any
	pub      jwk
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
	return key{kid, alg, priv, jwkOf(kid, alg, pub)}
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
	header := map[string]any{"alg": alg}
	if kid != "" {
		header["kid"] = kid
	}
	if typ != "-" {
		header["typ"] = typ
	}
	return signHeader(t, header, priv, payload)
}

// signHeader signs with the header given, whose alg says how.
func signHeader(t *testing.T, header map[string]any, priv any, payload []byte) string {
	t.Helper()
	h, err := json.Marshal(header)
	if err != nil {
		t.Fatal(err)
	}
	input := enc(h) + "." + enc(payload)
	alg, _ := header["alg"].(string)
	hash := map[string]crypto.Hash{"256": crypto.SHA256, "384": crypto.SHA384, "512": crypto.SHA512}[strings.TrimLeft(alg, "RSPEH")]
	var digest, sig []byte
	if hash != 0 {
		d := hash.New()
		d.Write([]byte(input))
		digest = d.Sum(nil)
	}
	switch k := priv.(type) {
	case []byte: // HS*
		m := hmac.New(hash.New, k)
		m.Write([]byte(input))
		sig = m.Sum(nil)
	case *rsa.PrivateKey:
		if strings.HasPrefix(alg, "PS") {
			sig, err = rsa.SignPSS(rand.Reader, k, hash, digest, &rsa.PSSOptions{SaltLength: rsa.PSSSaltLengthEqualsHash})
		} else {
			sig, err = rsa.SignPKCS1v15(rand.Reader, k, hash, digest)
		}
	case *ecdsa.PrivateKey:
		r, s, e := ecdsa.Sign(rand.Reader, k, digest)
		if e != nil {
			t.Fatal(e)
		}
		n := (k.Curve.Params().BitSize + 7) / 8
		sig = append(r.FillBytes(make([]byte, n)), s.FillBytes(make([]byte, n))...)
	case ed25519.PrivateKey:
		sig = ed25519.Sign(k, []byte(input))
	default:
		t.Fatalf("no signer for %T", priv)
	}
	if err != nil {
		t.Fatal(err)
	}
	return input + "." + enc(sig)
}

func (k key) signTyp(t *testing.T, typ string, claims map[string]any) string {
	return signTyp(t, typ, k.alg, k.kid, k.priv, claims)
}

func (k key) sign(t *testing.T, claims map[string]any) string {
	return sign(t, k.alg, k.kid, k.priv, claims)
}
