// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Package jose is the least JOSE an OpenID provider and a relying party need, on the standard library only. For the provider: RS256
// (mandatory for a provider) and ES256 compact signing, JWK and JWKS documents of public keys, RFC 7638 thumbprints, and the verifier of
// a [Set], which refuses whatever its own tokens do not say (jwk, jku, x5u, x5c, crit among them). For the relying party: [Keys], the key
// set of another issuer, with the asymmetric algorithms of RFC 7518 and RFC 8037. In both the algorithm is pinned by the caller and by the
// key, never taken from the token, and a key is never taken from the token.
package jose

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	_ "crypto/sha512" // SHA-384 and SHA-512, taken by crypto.Hash
	"crypto/x509"
	"encoding/asn1"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/big"
	"slices"
	"strings"
)

// The algorithms a provider signs with and a [Set] accepts. Neither "none" nor an HMAC is accepted anywhere.
const (
	RS256 = "RS256"
	ES256 = "ES256"
)

// MaxToken is the largest token [Set.Verify] reads, checked before any decoding.
const MaxToken = 8 << 10

// ErrInvalid is every refusal of a token: it never says which check failed, so an answer teaches an attacker nothing.
var ErrInvalid = errors.New("jose: invalid token")

var b64 = base64.RawURLEncoding.Strict()

// Private is a signing key with its id and algorithm.
type Private struct {
	KID string
	Alg string
	key crypto.Signer
}

// Public is a verification key with its id and algorithm.
type Public struct {
	KID string
	Alg string
	key crypto.PublicKey
}

// Generate makes a key: RSA 3072 bits for RS256 (ASVS V11.2.3; a stored key of 2048 bits is still read), P-256 for ES256. Its id is the RFC 7638 thumbprint of its public JWK.
func Generate(alg string) (*Private, error) {
	var k crypto.Signer
	var err error
	switch alg {
	case RS256:
		k, err = rsa.GenerateKey(rand.Reader, 3072)
	case ES256:
		k, err = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	default:
		return nil, fmt.Errorf("jose: algorithm %q is not supported", alg)
	}
	if err != nil {
		return nil, err
	}
	p := &Private{Alg: alg, key: k}
	if p.KID, err = Thumbprint(alg, k.Public()); err != nil {
		return nil, err
	}
	return p, nil
}

// Public is the verification half.
func (p *Private) Public() Public { return Public{KID: p.KID, Alg: p.Alg, key: p.key.Public()} }

// Marshal is the private key as PKCS #8 DER: the caller seals it before it is stored.
func (p *Private) Marshal() ([]byte, error) { return x509.MarshalPKCS8PrivateKey(p.key) }

// ParsePrivate reads what [Private.Marshal] wrote, for the algorithm and id the caller holds, and refuses a key of another type or one
// whose thumbprint is not kid (a row moved to another kid does not sign under it).
func ParsePrivate(der []byte, alg, kid string) (*Private, error) {
	k, err := x509.ParsePKCS8PrivateKey(der)
	if err != nil {
		return nil, errors.New("jose: the private key cannot be read")
	}
	p := &Private{KID: kid, Alg: alg}
	switch k := k.(type) {
	case *rsa.PrivateKey:
		if alg != RS256 || k.N.BitLen() < 2048 {
			return nil, errors.New("jose: the private key is not an RS256 key of 2048 bits or more")
		}
		p.key = k
	case *ecdsa.PrivateKey:
		if alg != ES256 || k.Curve != elliptic.P256() {
			return nil, errors.New("jose: the private key is not an ES256 key")
		}
		p.key = k
	default:
		return nil, errors.New("jose: the private key is of an unsupported type")
	}
	if want, err := Thumbprint(alg, p.key.Public()); err != nil || want != kid {
		return nil, errors.New("jose: the private key is not the key of this id")
	}
	return p, nil
}

type jwk struct {
	Kty string `json:"kty"`
	Use string `json:"use,omitempty"`
	Alg string `json:"alg,omitempty"`
	KID string `json:"kid,omitempty"`
	N   string `json:"n,omitempty"`
	E   string `json:"e,omitempty"`
	Crv string `json:"crv,omitempty"`
	X   string `json:"x,omitempty"`
	Y   string `json:"y,omitempty"`
}

func fill(alg string, pub crypto.PublicKey) (jwk, error) {
	switch k := pub.(type) {
	case *rsa.PublicKey:
		if alg != RS256 {
			break
		}
		return jwk{Kty: "RSA", N: b64.EncodeToString(k.N.Bytes()), E: b64.EncodeToString(big.NewInt(int64(k.E)).Bytes())}, nil
	case *ecdsa.PublicKey:
		if alg != ES256 || k.Curve != elliptic.P256() {
			break
		}
		raw, err := k.Bytes() // 0x04, X, Y: 32 bytes each, left padded
		if err != nil {
			return jwk{}, err
		}
		return jwk{Kty: "EC", Crv: "P-256", X: b64.EncodeToString(raw[1:33]), Y: b64.EncodeToString(raw[33:])}, nil
	}
	return jwk{}, errors.New("jose: the key does not fit the algorithm")
}

// Thumbprint is the RFC 7638 thumbprint of a public key, base64url: the kid of every key made here. The members are in the order the RFC
// fixes, written by hand so that no encoder can reorder them.
func Thumbprint(alg string, pub crypto.PublicKey) (string, error) {
	j, err := fill(alg, pub)
	if err != nil {
		return "", err
	}
	var s string
	if j.Kty == "RSA" {
		s = `{"e":"` + j.E + `","kty":"RSA","n":"` + j.N + `"}`
	} else {
		s = `{"crv":"P-256","kty":"EC","x":"` + j.X + `","y":"` + j.Y + `"}`
	}
	d := sha256.Sum256([]byte(s))
	return b64.EncodeToString(d[:]), nil
}

// JWK is the public JWK of k: kty, use sig, alg, kid, and n and e or crv, x and y. It has no private member.
func (k Public) JWK() ([]byte, error) {
	j, err := fill(k.Alg, k.key)
	if err != nil {
		return nil, err
	}
	j.Use, j.Alg, j.KID = "sig", k.Alg, k.KID
	return json.Marshal(j)
}

// ParseJWK reads a public JWK this package or a peer wrote. It refuses a private member, a use other than sig, an algorithm it does not
// sign, an RSA key under 2048 bits or with an exponent under 3 and a point not on P-256; a key whose kid is empty.
func ParseJWK(b []byte) (Public, error) {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(b, &m); err != nil {
		return Public{}, errors.New("jose: not a JWK")
	}
	for name := range m { // every member of a JWK is lower case; the struct below would read "D" as "d", so a member in any other case is refused
		if name != strings.ToLower(name) {
			return Public{}, errors.New("jose: a JWK member name is lower case")
		}
	}
	for _, private := range privateMembers {
		if _, ok := m[private]; ok {
			return Public{}, errors.New("jose: a JWK with a private member is not a public key")
		}
	}
	var j jwk
	if err := json.Unmarshal(b, &j); err != nil || j.KID == "" || (j.Use != "" && j.Use != "sig") {
		return Public{}, errors.New("jose: a JWK needs a kid and use sig")
	}
	out := Public{KID: j.KID, Alg: j.Alg}
	var err error
	switch {
	case j.Kty == "RSA" && j.Alg == RS256:
		out.key, err = RSAKey(dec(j.N), dec(j.E))
	case j.Kty == "EC" && j.Alg == ES256 && j.Crv == "P-256":
		out.key, err = ECKey(elliptic.P256(), dec(j.X), dec(j.Y))
	default:
		err = errors.New("jose: a JWK of kty RSA with alg RS256 or EC P-256 with alg ES256")
	}
	if err != nil {
		return Public{}, err
	}
	return out, nil
}

// privateMembers are the members of a JWK that hold a private or a secret key.
var privateMembers = []string{"d", "p", "q", "dp", "dq", "qi", "oth", "k"}

// RSAKey is the RSA public key of a modulus and an exponent where z0 decides the form (its own JWKS, a passkey's COSE key): [foreignRSAKey], each
// also written in the fewest octets that hold it (no leading zero octet: RFC 7518 section 6.3.1.1 for a JWK, RFC 8230 section 4 for a COSE key).
func RSAKey(n, e []byte) (*rsa.PublicKey, error) {
	if len(n) > 0 && n[0] == 0 || len(e) > 0 && e[0] == 0 {
		return nil, errors.New("jose: an RSA modulus or exponent with a leading zero octet")
	}
	return foreignRSAKey(n, e)
}

// maxRSABytes is the longest RSA modulus read, 8,192 bits: a longer one is refused before any big.Int is made of it, so a key set cannot make
// a verifier spend its time on a huge modulus.
const maxRSABytes = 1024

// foreignRSAKey is the RSA public key of a modulus and an exponent of another issuer's key set: 2048 to 8192 bits, an exponent that is odd and
// at least 3. A leading zero octet is read as the number it pads: some issuers publish one, and refusing it would refuse every token they sign
// while saying nothing of the key's strength, which the bit length bounds.
func foreignRSAKey(n, e []byte) (*rsa.PublicKey, error) {
	if len(n) > maxRSABytes+1 || len(n) == maxRSABytes+1 && n[0] != 0 {
		return nil, errors.New("jose: an RSA key over 8192 bits")
	}
	if len(n) == 0 || len(e) == 0 || len(e) > 4 || new(big.Int).SetBytes(n).BitLen() < 2048 {
		return nil, errors.New("jose: an RSA key under 2048 bits")
	}
	ev := new(big.Int).SetBytes(e).Int64()
	if ev < 3 || ev > math.MaxInt32 || ev%2 == 0 {
		return nil, errors.New("jose: an RSA exponent that is not odd and at least 3")
	}
	return &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: int(ev)}, nil
}

// ECKey is the point x, y of curve, each coordinate at the full width of the curve (RFC 7518 section 6.2.1).
func ECKey(curve elliptic.Curve, x, y []byte) (*ecdsa.PublicKey, error) {
	if size := (curve.Params().BitSize + 7) / 8; len(x) != size || len(y) != size {
		return nil, errors.New("jose: a coordinate of the wrong length")
	}
	pk, err := ecdsa.ParseUncompressedPublicKey(curve, slices.Concat([]byte{4}, x, y))
	if err != nil {
		return nil, errors.New("jose: the point is not on the curve")
	}
	return pk, nil
}

func dec(s string) []byte {
	b, err := b64.DecodeString(s)
	if err != nil {
		return nil
	}
	return b
}

// JWKS is the document of a set of public keys: {"keys": [...]}.
func JWKS(keys []Public) ([]byte, error) {
	out := make([]json.RawMessage, 0, len(keys))
	for _, k := range keys {
		j, err := k.JWK()
		if err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return json.Marshal(struct {
		Keys []json.RawMessage `json:"keys"`
	}{out})
}

// Sign makes the compact JWS of claims (JSON) with typ in its header ("JWT" when typ is empty), under p.Alg and p.KID.
func (p *Private) Sign(claims []byte, typ string) (string, error) {
	if typ == "" {
		typ = "JWT"
	}
	h, err := json.Marshal(struct {
		Alg string `json:"alg"`
		KID string `json:"kid"`
		Typ string `json:"typ"`
	}{p.Alg, p.KID, typ})
	if err != nil {
		return "", err
	}
	in := b64.EncodeToString(h) + "." + b64.EncodeToString(claims)
	d := sha256.Sum256([]byte(in))
	var sig []byte
	switch k := p.key.(type) {
	case *rsa.PrivateKey:
		sig, err = rsa.SignPKCS1v15(rand.Reader, k, crypto.SHA256, d[:])
	case *ecdsa.PrivateKey:
		var der []byte
		if der, err = ecdsa.SignASN1(rand.Reader, k, d[:]); err == nil {
			sig, err = RawES256(der)
		}
	}
	if err != nil {
		return "", err
	}
	return in + "." + b64.EncodeToString(sig), nil
}

type rs struct{ R, S *big.Int }

// RawES256 turns an ASN.1 DER signature of P-256 (the standard library's, and a WebAuthn authenticator's, §6.5.6) into the 64 bytes r || s of
// RFC 7518, which [VerifySig] takes: r and s positive and of at most 32 bytes, the encoding canonical DER with nothing after it, so the
// conversion admits no signature ecdsa.VerifyASN1 would refuse.
func RawES256(der []byte) ([]byte, error) {
	var v rs
	rest, err := asn1.Unmarshal(der, &v)
	if err != nil || len(rest) != 0 || v.R.Sign() <= 0 || v.S.Sign() <= 0 || v.R.BitLen() > 256 || v.S.BitLen() > 256 {
		return nil, errors.New("jose: signature")
	}
	if canon, err := asn1.Marshal(v); err != nil || !bytes.Equal(canon, der) {
		return nil, errors.New("jose: signature")
	}
	out := make([]byte, 64)
	v.R.FillBytes(out[:32])
	v.S.FillBytes(out[32:])
	return out, nil
}

// curves is the curve each ECDSA algorithm signs on (RFC 7518 section 3.4).
var curves = map[string]elliptic.Curve{ES256: elliptic.P256(), "ES384": elliptic.P384(), "ES512": elliptic.P521()}

// fits says that alg is an algorithm a key of this type (for ECDSA, of this curve) signs with.
func fits(pub crypto.PublicKey, alg string) bool {
	switch k := pub.(type) {
	case *rsa.PublicKey:
		return slices.Contains([]string{RS256, "RS384", "RS512", "PS256", "PS384", "PS512"}, alg)
	case *ecdsa.PublicKey:
		return curves[alg] != nil && k.Curve == curves[alg]
	case ed25519.PublicKey:
		return alg == "EdDSA" && len(k) == ed25519.PublicKeySize
	}
	return false
}

// VerifySig checks the signature of input under pub and alg, which the caller has pinned: the header alone decides nothing. It is the module's one
// signature check: a token's here, a passkey's assertion in internal/webauthn (an ES256 one turned to r || s by [RawES256] first).
func VerifySig(pub crypto.PublicKey, alg string, input, sig []byte) bool {
	if !fits(pub, alg) {
		return false
	}
	if k, ok := pub.(ed25519.PublicKey); ok {
		return ed25519.Verify(k, input, sig) // it signs the input itself, not a hash of it
	}
	h := crypto.SHA256
	switch alg[2:] {
	case "384":
		h = crypto.SHA384
	case "512":
		h = crypto.SHA512
	}
	sum := h.New()
	sum.Write(input)
	d := sum.Sum(nil)
	switch k := pub.(type) {
	case *rsa.PublicKey:
		if alg[0] == 'P' { // the salt is as long as the hash (RFC 7518 section 3.5)
			return rsa.VerifyPSS(k, h, d, sig, &rsa.PSSOptions{SaltLength: rsa.PSSSaltLengthEqualsHash}) == nil
		}
		return rsa.VerifyPKCS1v15(k, h, d, sig) == nil
	case *ecdsa.PublicKey:
		size := (k.Curve.Params().BitSize + 7) / 8
		if len(sig) != 2*size {
			return false
		}
		der, err := asn1.Marshal(rs{new(big.Int).SetBytes(sig[:size]), new(big.Int).SetBytes(sig[size:])})
		return err == nil && ecdsa.VerifyASN1(k, d, der)
	}
	return false
}

// Set is the verification keys a verifier holds, by kid.
type Set struct{ keys map[string]Public }

// NewSet holds keys. A duplicate kid is an error: with two keys under one kid the token would pick one by luck.
func NewSet(keys ...Public) (Set, error) {
	s := Set{keys: make(map[string]Public, len(keys))}
	for _, k := range keys {
		if _, dup := s.keys[k.KID]; dup || k.KID == "" {
			return Set{}, errors.New("jose: a key set holds one key for each non-empty kid")
		}
		s.keys[k.KID] = k
	}
	return s, nil
}

// ParseJWKS reads a {"keys": [...]} document into a [Set]; one key that cannot be read, or two with one kid, refuse the whole document.
func ParseJWKS(b []byte) (Set, error) {
	var d struct {
		Keys []json.RawMessage `json:"keys"`
	}
	if err := json.Unmarshal(b, &d); err != nil {
		return Set{}, errors.New("jose: not a JWKS")
	}
	keys := make([]Public, 0, len(d.Keys))
	for _, raw := range d.Keys {
		k, err := ParseJWK(raw)
		if err != nil {
			return Set{}, err
		}
		keys = append(keys, k)
	}
	return NewSet(keys...)
}

// Verify checks a compact JWS and returns its header and payload. allowed are the algorithms the caller accepts: the header's alg must be
// one of them AND the alg of the key its kid names; a header without a kid, with an unknown kid, or with any member but alg, kid and typ
// (jwk, jku, x5u, x5c, crit, b64 ...) is refused, as is a token over [MaxToken] bytes, one with padding, a line break or any character
// outside base64url, and one whose signature is not the key's.
func (s Set) Verify(token string, allowed ...string) (header, payload []byte, err error) {
	j, ok := compact(token, MaxToken)
	if !ok {
		return nil, nil, ErrInvalid
	}
	for m := range j.members {
		if m != "alg" && m != "kid" && m != "typ" {
			return nil, nil, ErrInvalid
		}
	}
	var alg, kid string
	if json.Unmarshal(j.members["alg"], &alg) != nil || json.Unmarshal(j.members["kid"], &kid) != nil || kid == "" {
		return nil, nil, ErrInvalid
	}
	key, ok := s.keys[kid]
	if !ok || alg != key.Alg || !slices.Contains(allowed, alg) || !VerifySig(key.key, alg, j.input, j.sig) {
		return nil, nil, ErrInvalid
	}
	return j.header, j.payload, nil
}

// jws is a compact JWS taken apart, nothing of it verified.
type jws struct {
	header, payload, sig []byte
	input                []byte // what the signature is over
	members              map[string]json.RawMessage
}

// compact splits a token of at most limit bytes: three parts of canonical base64url without padding or line break, the first a JSON
// object. A member name twice in the header counts once, the last (RFC 7515 section 4 allows that).
func compact(token string, limit int) (j jws, ok bool) {
	if len(token) > limit || strings.ContainsAny(token, "\r\n") { // the decoder would skip a line break
		return jws{}, false
	}
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return jws{}, false
	}
	var err [3]error
	j.header, err[0] = b64.DecodeString(parts[0])
	j.payload, err[1] = b64.DecodeString(parts[1])
	j.sig, err[2] = b64.DecodeString(parts[2])
	if err != [3]error{} || json.Unmarshal(j.header, &j.members) != nil {
		return jws{}, false
	}
	j.input = []byte(token[:len(parts[0])+1+len(parts[1])])
	return j, true
}
