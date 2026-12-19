// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package jose

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/asn1"
	"encoding/json"
	"errors"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

// every is the algorithms of a relying party.
var every = []string{"RS256", "RS384", "RS512", "PS256", "PS384", "PS512", "ES256", "ES384", "ES512", "EdDSA"}

var rsaKeys = [2]func() *rsa.PrivateKey{sync.OnceValue(newRSA), sync.OnceValue(newRSA)}

func newRSA() *rsa.PrivateKey {
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic(err)
	}
	return k
}

func newEC(t testing.TB, c elliptic.Curve) *ecdsa.PrivateKey {
	t.Helper()
	k, err := ecdsa.GenerateKey(c, rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func newEd(t testing.TB) ed25519.PrivateKey {
	t.Helper()
	_, k, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

// sign makes a compact JWS with header as written, signed as alg says by key (whatever the header says).
func sign(t testing.TB, key crypto.Signer, alg, header, payload string) string {
	t.Helper()
	in := b64.EncodeToString([]byte(header)) + "." + b64.EncodeToString([]byte(payload))
	h := crypto.SHA256
	switch {
	case strings.HasSuffix(alg, "384"):
		h = crypto.SHA384
	case strings.HasSuffix(alg, "512"):
		h = crypto.SHA512
	}
	sum := h.New()
	sum.Write([]byte(in))
	d := sum.Sum(nil)
	var sig []byte
	var err error
	switch k := key.(type) {
	case ed25519.PrivateKey:
		sig = ed25519.Sign(k, []byte(in))
	case *rsa.PrivateKey:
		if alg[0] == 'P' {
			sig, err = rsa.SignPSS(rand.Reader, k, h, d, &rsa.PSSOptions{SaltLength: rsa.PSSSaltLengthEqualsHash})
		} else {
			sig, err = rsa.SignPKCS1v15(rand.Reader, k, h, d)
		}
	case *ecdsa.PrivateKey:
		var r, s *big.Int
		r, s, err = ecdsa.Sign(rand.Reader, k, d)
		if err == nil {
			n := (k.Curve.Params().BitSize + 7) / 8
			sig = make([]byte, 2*n)
			r.FillBytes(sig[:n])
			s.FillBytes(sig[n:])
		}
	}
	if err != nil {
		t.Fatal(err)
	}
	return in + "." + b64.EncodeToString(sig)
}

// jwkOf is the public JWK of key, with the members of extra added or, when nil, removed.
func jwkOf(t testing.TB, key crypto.Signer, extra map[string]any) map[string]any {
	t.Helper()
	m := map[string]any{}
	switch k := key.Public().(type) {
	case *rsa.PublicKey:
		m["kty"], m["n"], m["e"] = "RSA", b64.EncodeToString(k.N.Bytes()), b64.EncodeToString(big.NewInt(int64(k.E)).Bytes())
	case *ecdsa.PublicKey:
		raw, err := k.Bytes()
		if err != nil {
			t.Fatal(err)
		}
		n := (len(raw) - 1) / 2
		m["kty"], m["crv"] = "EC", k.Curve.Params().Name
		m["x"], m["y"] = b64.EncodeToString(raw[1:1+n]), b64.EncodeToString(raw[1+n:])
	case ed25519.PublicKey:
		m["kty"], m["crv"], m["x"] = "OKP", "Ed25519", b64.EncodeToString(k)
	}
	for name, v := range extra {
		if v == nil {
			delete(m, name)
		} else {
			m[name] = v
		}
	}
	return m
}

func doc(t testing.TB, keys ...any) []byte {
	t.Helper()
	if keys == nil {
		keys = []any{}
	}
	b, err := json.Marshal(map[string]any{"keys": keys})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func parsed(t testing.TB, keys ...any) Keys {
	t.Helper()
	k, err := ParseForeignJWKS(doc(t, keys...), every)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func verifies(t *testing.T, k Keys, token string) {
	t.Helper()
	if _, _, err := k.Verify(token, every); err != nil {
		t.Errorf("%.80s: %v", token, err)
	}
}

func refuses(t *testing.T, k Keys, token string) {
	t.Helper()
	h, p, err := k.Verify(token, every)
	if !errors.Is(err, ErrInvalid) || h != nil || p != nil {
		t.Errorf("%.80s: not refused: %q %q %v", token, h, p, err)
	}
}

// unusable says that jwk is skipped: alone it is no key set, beside a good key the good key still verifies.
func unusable(t *testing.T, name string, jwk any) {
	t.Helper()
	if k, err := ParseForeignJWKS(doc(t, jwk), every); err == nil {
		t.Errorf("%s: alone it made a key set of %d", name, len(k.keys))
	}
	good := rsaKeys[0]()
	k, err := ParseForeignJWKS(doc(t, jwk, jwkOf(t, good, nil)), every)
	if err != nil || len(k.keys) != 1 {
		t.Errorf("%s: beside a good key: %d keys, %v", name, len(k.keys), err)
		return
	}
	verifies(t, k, sign(t, good, "RS256", `{"alg":"RS256"}`, `{}`))
}

type vector struct {
	Name, Alg, JWS string
	JWK            json.RawMessage
}

func vectors(t *testing.T) (verify, refuse []vector) {
	t.Helper()
	b, err := os.ReadFile("testdata/rfc7520.json")
	if err != nil {
		t.Fatal(err)
	}
	var d struct{ Verify, Refuse []vector }
	if err := json.Unmarshal(b, &d); err != nil || len(d.Verify) != 7 || len(d.Refuse) != 2 {
		t.Fatal("testdata/rfc7520.json", err)
	}
	return d.Verify, d.Refuse
}

// flip changes one bit of the decoded part i of a compact JWS.
func flip(t *testing.T, token string, i int) string {
	t.Helper()
	p := strings.Split(token, ".")
	b := dec(p[i])
	if len(b) == 0 {
		t.Fatalf("part %d of %s", i, token)
	}
	b[len(b)/2] ^= 1
	p[i] = b64.EncodeToString(b)
	return strings.Join(p, ".")
}

func vectorsVerify(t *testing.T, prefixes ...string) {
	t.Helper()
	all, _ := vectors(t)
	n := 0
	for _, v := range all {
		if !slices.ContainsFunc(prefixes, func(p string) bool { return strings.HasPrefix(v.Name, p) }) {
			continue
		}
		n++
		k := parsed(t, v.JWK)
		_, payload, err := k.Verify(v.JWS, []string{v.Alg})
		if err != nil || !bytes.Equal(payload, dec(strings.Split(v.JWS, ".")[1])) {
			t.Errorf("%s: %v", v.Name, err)
			continue
		}
		if h, err := ParseHeader(v.JWS, []string{v.Alg}); err != nil || h.Alg != v.Alg {
			t.Errorf("%s: header %v %v", v.Name, h, err)
		}
		refuses(t, k, flip(t, v.JWS, 1))
		refuses(t, k, flip(t, v.JWS, 2))
	}
	if n == 0 {
		t.Fatal("no vector")
	}
}

// J1: RFC 7515 appendix A.2 (RS256), A.3 (ES256), A.4 (ES512).
func TestForeignRFC7515AppendixTokensVerify(t *testing.T) {
	t.Parallel()
	vectorsVerify(t, "RFC7515-")
}

// J2: RFC 7520 sections 4.1 to 4.3 (RS256, PS384, ES512) and RFC 8037 appendix A.4 (EdDSA).
func TestForeignCookbookSignaturesVerify(t *testing.T) {
	t.Parallel()
	vectorsVerify(t, "RFC7520-", "RFC8037-")
}

// J3: HS256 keyed with the public key, none, an empty signature.
func TestForeignRefusesHMACNoneAndNoSignature(t *testing.T) {
	t.Parallel()
	_, rfc := vectors(t)
	k := rsaKeys[0]()
	set := parsed(t, jwkOf(t, k, nil))
	in := b64.EncodeToString([]byte(`{"alg":"HS256"}`)) + "." + b64.EncodeToString([]byte(`{}`))
	der, err := x509.MarshalPKIXPublicKey(&k.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	var tokens []string
	for _, secret := range [][]byte{der, k.N.Bytes()} {
		m := hmac.New(sha256.New, secret)
		m.Write([]byte(in))
		tokens = append(tokens, in+"."+b64.EncodeToString(m.Sum(nil)))
	}
	signed := sign(t, k, "RS256", `{"alg":"RS256"}`, `{}`)
	verifies(t, set, signed)
	tokens = append(tokens, signed[:strings.LastIndexByte(signed, '.')+1], rfc[0].JWS, rfc[1].JWS,
		sign(t, k, "RS256", `{"alg":"none"}`, `{}`), sign(t, k, "RS256", `{"alg":"HS256"}`, `{}`), sign(t, k, "RS256", `{}`, `{}`),
		sign(t, k, "RS256", `{"alg":null}`, `{}`), sign(t, k, "RS256", `{"ALG":"RS256"}`, `{}`))
	for _, tok := range tokens {
		refuses(t, set, tok)
		if _, err := ParseHeader(tok, every); !errors.Is(err, ErrInvalid) {
			t.Errorf("header of %.80s: %v", tok, err)
		}
		// a caller that names them still gets no verification
		if _, _, err := set.Verify(tok, []string{"HS256", "none"}); !errors.Is(err, ErrInvalid) {
			t.Errorf("%.80s: %v", tok, err)
		}
	}
}

// J4: no critical header is understood (RFC 7515 section 4.1.11), b64 of RFC 7797 among them.
func TestForeignRefusesCrit(t *testing.T) {
	t.Parallel()
	k := rsaKeys[0]()
	set := parsed(t, jwkOf(t, k, nil))
	for _, h := range []string{
		`{"alg":"RS256","crit":["exp"],"exp":1}`, `{"alg":"RS256","crit":["b64"],"b64":false}`, `{"alg":"RS256","crit":[]}`,
		`{"alg":"RS256","crit":null}`,
	} {
		tok := sign(t, k, "RS256", h, `{}`)
		refuses(t, set, tok)
		if _, err := ParseHeader(tok, every); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", h, err)
		}
	}
}

// J5: unknown members are ignored: the header of an Entra access token.
func TestForeignIgnoresUnknownHeaderMembers(t *testing.T) {
	t.Parallel()
	k := rsaKeys[0]()
	set := parsed(t, jwkOf(t, k, map[string]any{"kid": "k1", "x5t": "k1", "x5t#S256": "a", "x5c": []string{"MII="}, "issuer": "https://x"}))
	tok := sign(t, k, "RS256", `{"typ":"JWT","alg":"RS256","x5t":"k1","kid":"k1","x5t#S256":"a","nonce":"n","foo":{"a":1}}`, `{"a":1}`)
	header, payload, err := set.Verify(tok, every)
	if err != nil || string(payload) != `{"a":1}` || !strings.Contains(string(header), `"x5t"`) {
		t.Fatal(string(header), string(payload), err)
	}
	h, err := ParseHeader(tok, every)
	if err != nil || h.Alg != "RS256" || h.KID != "k1" || h.Typ != "JWT" {
		t.Fatal(h, err)
	}
	for header, typ := range map[string]any{`{"alg":"RS256"}`: nil, `{"alg":"RS256","typ":7}`: float64(7)} {
		if h, err := ParseHeader(sign(t, k, "RS256", header, `{}`), every); err != nil || h.Typ != typ || h.KID != "" {
			t.Errorf("%s: %#v %v", header, h, err)
		}
	}
	for _, header := range []string{`{"alg":"RS256","kid":7}`, `{"alg":["RS256"]}`, `[]`, `null`, `"RS256"`, `{`} {
		if _, err := ParseHeader(sign(t, k, "RS256", header, `{}`), every); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", header, err)
		}
	}
}

// J6, D3: a key the token brings (jwk), or points at (jku, x5u), is never used and never fetched.
func TestForeignNeverTakesAKeyFromTheToken(t *testing.T) {
	t.Parallel()
	var asked atomic.Int32
	attacker := rsaKeys[1]()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		asked.Add(1)
		_, _ = w.Write(doc(t, jwkOf(t, attacker, map[string]any{"kid": "k1"})))
	}))
	defer srv.Close()
	trusted := rsaKeys[0]()
	set := parsed(t, jwkOf(t, trusted, map[string]any{"kid": "k1"}))
	own, err := json.Marshal(jwkOf(t, attacker, map[string]any{"kid": "k1"}))
	if err != nil {
		t.Fatal(err)
	}
	for _, member := range []string{`"jwk":` + string(own), `"jku":"` + srv.URL + `"`, `"x5u":"` + srv.URL + `"`, `"x5c":["MII="]`} {
		for _, h := range []string{`{"alg":"RS256","kid":"k1",` + member + `}`, `{"alg":"RS256",` + member + `}`} {
			refuses(t, set, sign(t, attacker, "RS256", h, `{}`))
			verifies(t, set, sign(t, trusted, "RS256", h, `{}`))
		}
	}
	if n := asked.Load(); n != 0 {
		t.Errorf("the address of the token was asked %d times", n)
	}
}

// J7: nothing but a compact JWS of three canonical base64url parts.
func TestForeignRefusesOtherSerializations(t *testing.T) {
	t.Parallel()
	k := rsaKeys[0]()
	set := parsed(t, jwkOf(t, k, nil))
	tok := sign(t, k, "RS256", `{"alg":"RS256"}`, `{"a":1}`)
	p := strings.Split(tok, ".")
	verifies(t, set, tok)
	for name, bad := range map[string]string{
		"flattened JSON": `{"protected":"` + p[0] + `","payload":"` + p[1] + `","signature":"` + p[2] + `"}`,
		"general JSON":   `{"payload":"` + p[1] + `","signatures":[{"protected":"` + p[0] + `","signature":"` + p[2] + `"}]}`,
		"JWE":            b64.EncodeToString([]byte(`{"alg":"RS256","enc":"A256GCM"}`)) + ".a2V5.aXY.dGV4dA.dGFn",
		"padding":        tok + "==",
		"newline":        p[0] + "." + p[1][:2] + "\n" + p[1][2:] + "." + p[2],
		"trailing line":  tok + "\n",
		"two parts":      p[0] + "." + p[1],
		"four parts":     tok + ".x",
		"empty":          "",
		"header only":    p[0] + "..",
		"not base64":     p[0] + ".!!." + p[2],
		"over the size":  sign(t, k, "RS256", `{"alg":"RS256"}`, strings.Repeat("a", MaxForeignToken)),
	} {
		if _, err := ParseHeader(bad, every); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: header: %v", name, err)
		}
		if _, _, err := set.Verify(bad, every); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// a token of an IdP with many groups is larger than the 8 KiB the provider reads
	verifies(t, set, sign(t, k, "RS256", `{"alg":"RS256"}`, strings.Repeat("a", MaxToken)))
}

// J8: an ECDSA signature is R and S at the width of the curve of its algorithm; a key of another curve or off its curve verifies nothing.
func TestForeignECDSAIsBoundToItsCurve(t *testing.T) {
	t.Parallel()
	for alg, c := range map[string]elliptic.Curve{"ES256": elliptic.P256(), "ES384": elliptic.P384(), "ES512": elliptic.P521()} {
		k := newEC(t, c)
		set := parsed(t, jwkOf(t, k, nil))
		tok := sign(t, k, alg, `{"alg":"`+alg+`"}`, `{}`)
		verifies(t, set, tok)
		in := tok[:strings.LastIndexByte(tok, '.')]
		raw := dec(tok[len(in)+1:])
		der, err := asn1.Marshal(rs{new(big.Int).SetBytes(raw[:len(raw)/2]), new(big.Int).SetBytes(raw[len(raw)/2:])})
		if err != nil {
			t.Fatal(err)
		}
		half := len(raw) / 2
		padded := slices.Concat([]byte{0}, raw[:half], []byte{0}, raw[half:])
		wide := slices.Concat(raw[:half], []byte{0}, raw[half:]) // S with a leading zero: the same two integers, another length
		for _, sig := range [][]byte{der, raw[:len(raw)-1], append(slices.Clone(raw), 0), padded, wide} {
			refuses(t, set, in+"."+b64.EncodeToString(sig))
		}
		for _, other := range []string{"ES256", "ES384", "ES512"} {
			if other != alg { // signed by this key with the hash the header names: only the curve is wrong
				refuses(t, set, sign(t, k, other, `{"alg":"`+other+`"}`, `{}`))
			}
		}
		off := jwkOf(t, k, nil)
		y := dec(off["y"].(string))
		y[len(y)-1] ^= 1
		off["y"] = b64.EncodeToString(y)
		unusable(t, alg+" point off the curve", off)
		for _, name := range []string{"x", "y"} {
			v := dec(jwkOf(t, k, nil)[name].(string))
			unusable(t, alg+" short "+name, jwkOf(t, k, map[string]any{name: b64.EncodeToString(v[1:])}))
			unusable(t, alg+" long "+name, jwkOf(t, k, map[string]any{name: b64.EncodeToString(append([]byte{0}, v...))}))
		}
	}
}

// J9: the salt of RSASSA-PSS is as long as the hash (RFC 7518 section 3.5).
func TestForeignPSSSaltIsTheHashLength(t *testing.T) {
	t.Parallel()
	k := rsaKeys[0]()
	set := parsed(t, jwkOf(t, k, nil))
	for alg, h := range map[string]crypto.Hash{"PS256": crypto.SHA256, "PS384": crypto.SHA384, "PS512": crypto.SHA512} {
		tok := sign(t, k, alg, `{"alg":"`+alg+`"}`, `{}`)
		verifies(t, set, tok)
		in := tok[:strings.LastIndexByte(tok, '.')]
		sum := h.New()
		sum.Write([]byte(in))
		for _, salt := range []int{h.Size() - 1, 8, rsa.PSSSaltLengthAuto} {
			sig, err := rsa.SignPSS(rand.Reader, k, h, sum.Sum(nil), &rsa.PSSOptions{SaltLength: salt})
			if err != nil {
				t.Fatal(err)
			}
			refuses(t, set, in+"."+b64.EncodeToString(sig))
		}
		// a PSS signature is not a PKCS#1 v1.5 one, nor the other way
		refuses(t, set, sign(t, k, "RS"+alg[2:], `{"alg":"`+alg+`"}`, `{}`))
		refuses(t, set, sign(t, k, alg, `{"alg":"RS`+alg[2:]+`"}`, `{}`))
	}
}

// J10: an RSA key under 2048 bits, or with an exponent that is even or under 3, is skipped.
func TestForeignSkipsWeakRSAKeys(t *testing.T) {
	t.Parallel()
	small, err := rsa.GenerateKey(rand.Reader, 1024)
	if err != nil {
		t.Fatal(err)
	}
	unusable(t, "1024 bits", jwkOf(t, small, nil))
	good := rsaKeys[1]()
	for name, e := range map[string][]byte{"e=1": {1}, "e=2": {2}, "e even": {1, 0, 0}, "e empty": {}, "e of 5 bytes": {1, 0, 0, 0, 1}, "e over int32": {0x80, 0, 0, 1}} {
		unusable(t, name, jwkOf(t, good, map[string]any{"e": b64.EncodeToString(e)}))
	}
	unusable(t, "padded n", jwkOf(t, good, map[string]any{"n": jwkOf(t, good, nil)["n"].(string) + "="}))
}

// D141: an RSA modulus over 8192 bits is skipped before it becomes a number, and the other keys of the set still verify; 8192 bits pass,
// with one leading zero octet too on another issuer's set, never in z0's own form (RSAKey).
func TestForeignSkipsRSAKeysOver8192Bits(t *testing.T) {
	t.Parallel()
	ones := func(n int) []byte { return bytes.Repeat([]byte{0xff}, n) }
	aqab := b64.EncodeToString([]byte{1, 0, 1})
	for name, n := range map[string][]byte{"16384 bits": ones(2048), "8193 bits": append([]byte{1}, ones(1024)...), "two zero octets and 8192 bits": append([]byte{0, 0}, ones(1024)...)} {
		unusable(t, name, map[string]any{"kty": "RSA", "n": b64.EncodeToString(n), "e": aqab})
	}
	for name, n := range map[string][]byte{"8192 bits": ones(1024), "a zero octet and 8192 bits": append([]byte{0}, ones(1024)...)} {
		if k, err := ParseForeignJWKS(doc(t, map[string]any{"kty": "RSA", "n": b64.EncodeToString(n), "e": aqab}), every); err != nil || len(k.keys) != 1 {
			t.Errorf("%s: %d keys, %v; want the key", name, len(k.keys), err)
		}
	}
	if _, err := RSAKey(ones(1024), []byte{1, 0, 1}); err != nil {
		t.Errorf("RSAKey of 8192 bits: %v", err)
	}
	for name, n := range map[string][]byte{"8193 bits": append([]byte{1}, ones(1024)...), "a zero octet": append([]byte{0}, ones(1024)...)} {
		if _, err := RSAKey(n, []byte{1, 0, 1}); err == nil {
			t.Errorf("RSAKey of %s: a key", name)
		}
	}
}

// K1: keys of a kind, curve or use this package does not verify with are skipped, never fatal (RFC 7517 section 5).
func TestForeignSkipsUnsupportedKeys(t *testing.T) {
	t.Parallel()
	k, e, ed := rsaKeys[1](), newEC(t, elliptic.P256()), newEd(t)
	for name, jwk := range map[string]any{
		"ES256K":          jwkOf(t, e, map[string]any{"crv": "secp256k1", "alg": "ES256K"}),
		"P-224":           jwkOf(t, newEC(t, elliptic.P224()), nil),
		"Ed448":           jwkOf(t, ed, map[string]any{"crv": "Ed448"}),
		"X25519":          jwkOf(t, ed, map[string]any{"crv": "X25519"}),
		"short Ed25519":   jwkOf(t, ed, map[string]any{"x": "AAAA"}),
		"oct":             map[string]any{"kty": "oct", "k": "c2VjcmV0"},
		"unknown kty":     map[string]any{"kty": "AKP", "pub": "AAAA"},
		"use enc":         jwkOf(t, k, map[string]any{"use": "enc"}),
		"use not text":    jwkOf(t, k, map[string]any{"use": 1}),
		"key_ops encrypt": jwkOf(t, k, map[string]any{"key_ops": []string{"encrypt"}}),
		"key_ops empty":   jwkOf(t, k, map[string]any{"key_ops": []string{}}),
		"key_ops text":    jwkOf(t, k, map[string]any{"key_ops": "verify"}),
		"alg RSA-OAEP":    jwkOf(t, k, map[string]any{"alg": "RSA-OAEP"}),
		"alg of an EC":    jwkOf(t, k, map[string]any{"alg": "ES256"}),
		"alg of RSA":      jwkOf(t, e, map[string]any{"alg": "RS256"}),
		"kid not text":    jwkOf(t, k, map[string]any{"kid": 1}),
		"no kty":          jwkOf(t, k, map[string]any{"kty": nil}),
		"kty upper case":  jwkOf(t, k, map[string]any{"kty": nil, "Kty": "RSA"}),
		"a number":        7,
		"null":            nil,
	} {
		unusable(t, name, jwk)
	}
	set := parsed(t, jwkOf(t, k, map[string]any{"use": "sig", "key_ops": []string{"verify"}, "alg": "RS256"}), jwkOf(t, ed, nil))
	verifies(t, set, sign(t, k, "RS256", `{"alg":"RS256"}`, `{}`))
	verifies(t, set, sign(t, ed, "EdDSA", `{"alg":"EdDSA"}`, `{}`))
	// a key no allowed algorithm uses is not usable
	if _, err := ParseForeignJWKS(doc(t, jwkOf(t, ed, nil), jwkOf(t, e, nil)), []string{"RS256"}); err == nil {
		t.Error("a set with no key of an allowed algorithm")
	}
	if _, err := ParseForeignJWKS(doc(t, jwkOf(t, k, map[string]any{"alg": "RS512"})), []string{"RS256"}); err == nil {
		t.Error("a set whose key is pinned to an algorithm that is not allowed")
	}
}

// K2: a set with nothing to verify with is the issuer's failure, not a verdict on a token.
func TestForeignAKeySetWithNoUsableKeyIsNotAnInvalidToken(t *testing.T) {
	t.Parallel()
	for _, d := range []string{``, `<html>`, `[]`, `null`, `{}`, `{"keys":null}`, `{"keys":[]}`, `{"keys":"x"}`, `{"keys":[{"kty":"oct","k":"AA"}]}`} {
		k, err := ParseForeignJWKS([]byte(d), every)
		if err == nil || errors.Is(err, ErrInvalid) || len(k.keys) != 0 {
			t.Errorf("%q: %d keys, %v", d, len(k.keys), err)
		}
	}
}

// K3: the alg of a key pins it.
func TestForeignTheAlgOfAKeyPinsIt(t *testing.T) {
	t.Parallel()
	k := rsaKeys[0]()
	pinned := parsed(t, jwkOf(t, k, map[string]any{"alg": "RS256"}))
	verifies(t, pinned, sign(t, k, "RS256", `{"alg":"RS256"}`, `{}`))
	refuses(t, pinned, sign(t, k, "PS256", `{"alg":"PS256"}`, `{}`))
	refuses(t, pinned, sign(t, k, "RS384", `{"alg":"RS384"}`, `{}`))
	free := parsed(t, jwkOf(t, k, nil))
	verifies(t, free, sign(t, k, "PS256", `{"alg":"PS256"}`, `{}`))
	// the caller's list holds whatever the key says
	if _, _, err := free.Verify(sign(t, k, "PS256", `{"alg":"PS256"}`, `{}`), []string{"RS256"}); !errors.Is(err, ErrInvalid) {
		t.Error(err)
	}
}

// K4: the keys of the kid of the token, all of them when it has none; the kid is case-sensitive.
func TestForeignKidSelectsTheCandidates(t *testing.T) {
	t.Parallel()
	a, b := rsaKeys[0](), rsaKeys[1]()
	set := parsed(t, jwkOf(t, a, map[string]any{"kid": "k1"}), jwkOf(t, b, map[string]any{"kid": "k1"}))
	for _, k := range []*rsa.PrivateKey{a, b} {
		verifies(t, set, sign(t, k, "RS256", `{"alg":"RS256","kid":"k1"}`, `{}`))
		verifies(t, set, sign(t, k, "RS256", `{"alg":"RS256"}`, `{}`))
		refuses(t, set, sign(t, k, "RS256", `{"alg":"RS256","kid":"k2"}`, `{}`))
		refuses(t, set, sign(t, k, "RS256", `{"alg":"RS256","kid":"K1"}`, `{}`))
	}
	two := parsed(t, jwkOf(t, a, map[string]any{"kid": "a"}), jwkOf(t, b, nil))
	verifies(t, two, sign(t, b, "RS256", `{"alg":"RS256"}`, `{}`))
	refuses(t, two, sign(t, b, "RS256", `{"alg":"RS256","kid":"a"}`, `{}`)) // not the key of that id
	refuses(t, two, sign(t, b, "RS256", `{"alg":"RS256","kid":"b"}`, `{}`)) // a key without an id is not the key of any id
	refuses(t, Keys{}, sign(t, a, "RS256", `{"alg":"RS256"}`, `{}`))
}

// K5: a JWK with a private member verifies nothing.
func TestForeignSkipsPrivateKeys(t *testing.T) {
	t.Parallel()
	k := rsaKeys[1]()
	for _, member := range []string{"d", "p", "q", "dp", "dq", "qi", "oth", "k"} {
		unusable(t, member, jwkOf(t, k, map[string]any{member: "AQAB"}))
	}
	unusable(t, "d of an OKP key", jwkOf(t, newEd(t), map[string]any{"d": "AQAB"}))
}

// P5: what the relying party reads does not widen the provider.
func TestTheProviderIsNotWidened(t *testing.T) {
	t.Parallel()
	k, ed := rsaKeys[0](), newEd(t)
	for name, jwk := range map[string]map[string]any{
		"RS384": jwkOf(t, k, map[string]any{"kid": "k", "alg": "RS384"}),
		"PS256": jwkOf(t, k, map[string]any{"kid": "k", "alg": "PS256"}),
		"ES384": jwkOf(t, newEC(t, elliptic.P384()), map[string]any{"kid": "k", "alg": "ES384"}),
		"OKP":   jwkOf(t, ed, map[string]any{"kid": "k", "alg": "EdDSA"}),
	} {
		b, err := json.Marshal(jwk)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := ParseJWK(b); err == nil {
			t.Errorf("%s: the provider reads it", name)
		}
	}
	b, err := json.Marshal(jwkOf(t, k, map[string]any{"kid": "k", "alg": "RS256"}))
	if err != nil {
		t.Fatal(err)
	}
	pub, err := ParseJWK(b)
	if err != nil {
		t.Fatal(err)
	}
	set, err := NewSet(pub)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := set.Verify(sign(t, k, "RS256", `{"alg":"RS256","kid":"k"}`, `{}`), RS256); err != nil {
		t.Fatal(err)
	}
	for _, alg := range []string{"PS256", "RS384"} {
		tok := sign(t, k, alg, `{"alg":"`+alg+`","kid":"k"}`, `{}`)
		if _, _, err := set.Verify(tok, RS256, alg); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s under an RS256 key: %v", alg, err)
		}
	}
}

// F1: a document either gives keys that may verify, or an error and none.
func FuzzParseForeignJWKS(f *testing.F) {
	e, ed := newEC(f, elliptic.P521()), newEd(f)
	f.Add(doc(f, jwkOf(f, rsaKeys[0](), map[string]any{"kid": "a", "alg": "PS256", "key_ops": []string{"verify"}})))
	f.Add(doc(f, jwkOf(f, e, map[string]any{"use": "sig"}), jwkOf(f, ed, nil), 7, nil))
	f.Add([]byte(`{"keys":[{"kty":"EC","crv":"P-256","x":"AA","y":"AA"},{"kty":"RSA","n":"AQAB","e":"AQAB"}]}`))
	f.Fuzz(func(t *testing.T, d []byte) {
		set, err := ParseForeignJWKS(d, every)
		if (err != nil) != (len(set.keys) == 0) || errors.Is(err, ErrInvalid) {
			t.Fatalf("%q: %d keys, %v", d, len(set.keys), err)
		}
		for _, k := range set.keys {
			if k.Alg != "" && !fits(k.key, k.Alg) || !slices.ContainsFunc(every, func(a string) bool { return fits(k.key, a) }) {
				t.Fatalf("%q: a key of alg %q", d, k.Alg)
			}
			if r, ok := k.key.(*rsa.PublicKey); ok && (r.N.BitLen() < 2048 || r.E < 3 || r.E%2 == 0) {
				t.Fatalf("%q: a weak RSA key", d)
			}
		}
	})
}

// F1: only the token that was signed verifies: one byte changed, dropped or added is refused.
func FuzzForeignVerifyMutated(f *testing.F) {
	k := newEC(f, elliptic.P256())
	set := parsed(f, jwkOf(f, k, map[string]any{"kid": "k"}))
	tok := sign(f, k, "ES256", `{"alg":"ES256","kid":"k","typ":"at+jwt"}`, `{"sub":"u1","aud":"c1"}`)
	if _, _, err := set.Verify(tok, every); err != nil {
		f.Fatal(err)
	}
	f.Add(uint16(0), uint8(0), byte('a'))
	f.Add(uint16(len(tok)-1), uint8(0), byte('B'))
	f.Add(uint16(10), uint8(2), byte('\n'))
	f.Fuzz(func(t *testing.T, pos uint16, how uint8, b byte) {
		m := []byte(tok)
		i := int(pos) % len(m)
		switch how % 3 {
		case 0:
			m[i] = b
		case 1:
			m = slices.Delete(m, i, i+1)
		default:
			m = slices.Insert(m, i, b)
		}
		h, p, err := set.Verify(string(m), every)
		if string(m) == tok {
			if err != nil {
				t.Fatal(err)
			}
			return
		}
		if !errors.Is(err, ErrInvalid) || h != nil || p != nil {
			t.Fatalf("%q: %v with %q %q", m, err, h, p)
		}
		_, _ = ParseHeader(string(m), every)
	})
}

// The BCL review's L3: the fewest-octets rule of RSAKey is z0's own (its JWKS, a passkey's COSE key: TestAnRSAKeyIsWrittenInTheFewestOctets and
// internal/webauthn). Another issuer's key whose n or e has a leading zero octet is read as before, and verifies its tokens, while ParseJWK refuses
// the same key; padded or not, one under 2048 bits is still skipped.
func TestAForeignRSAKeyWithALeadingZeroOctetIsRead(t *testing.T) {
	t.Parallel()
	k := rsaKeys[0]()
	tok := sign(t, k, "RS256", `{"alg":"RS256","kid":"z"}`, `{}`)
	for name, pad := range map[string]map[string]any{
		"n": {"n": b64.EncodeToString(append([]byte{0}, k.N.Bytes()...))},
		"e": {"e": "AAEAAQ"},
	} {
		jwk := jwkOf(t, k, pad)
		jwk["kid"], jwk["alg"], jwk["use"] = "z", "RS256", "sig"
		verifies(t, parsed(t, jwk), tok)
		b, _ := json.Marshal(jwk)
		if _, err := ParseJWK(b); err == nil {
			t.Errorf("ParseJWK took z0's own form of a key whose %s has a leading zero octet", name)
		}
	}
	small, err := rsa.GenerateKey(rand.Reader, 1024)
	if err != nil {
		t.Fatal(err)
	}
	padded := make([]byte, 256) // 2048 bits of octets, 1024 of key
	small.N.FillBytes(padded)
	unusable(t, "a 1024 bit key padded to 256 octets", jwkOf(t, small, map[string]any{"n": b64.EncodeToString(padded)}))
}
