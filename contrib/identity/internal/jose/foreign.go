// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package jose

import (
	"crypto/ed25519"
	"crypto/elliptic"
	"encoding/json"
	"errors"
	"slices"
)

// This file reads what another issuer made, for a relying party: more algorithms, keys with and without a kid, members it does not know.
// As [Set] does, it takes a key from the key set it was given and from nowhere else.

// ErrNoKeys is a key set that holds no key to verify with: it says something of its issuer and nothing of a token.
var ErrNoKeys = errors.New("jose: the key set holds no usable key")

// MaxForeignToken is the largest token [ParseHeader] and [Keys.Verify] read: an issuer that puts groups in a token makes a long one.
const MaxForeignToken = 16 << 10

// Header is what the header of a foreign token says of it. Nothing of it is verified.
type Header struct {
	Alg string
	KID string // "" when the token names no key
	Typ any    // the typ member as it was decoded, nil when absent: which kinds of token pass is the caller's rule
	Cty any    // the cty member, the same way
}

// ParseHeader reads the header of a compact JWS whose alg is one of allowed: the check that comes before any key is looked at or fetched.
// A critical header (crit) is refused, as none is understood; every other member is ignored.
func ParseHeader(token string, allowed []string) (Header, error) {
	_, h, ok := foreign(token, allowed)
	if !ok {
		return Header{}, ErrInvalid
	}
	return h, nil
}

func foreign(token string, allowed []string) (jws, Header, bool) {
	var h Header
	j, ok := compact(token, MaxForeignToken)
	if _, crit := j.members["crit"]; !ok || crit || len(j.sig) == 0 ||
		json.Unmarshal(j.members["alg"], &h.Alg) != nil || !slices.Contains(allowed, h.Alg) {
		return jws{}, Header{}, false
	}
	if raw, ok := j.members["kid"]; ok && json.Unmarshal(raw, &h.KID) != nil {
		return jws{}, Header{}, false
	}
	_ = json.Unmarshal(j.members["typ"], &h.Typ) // absent: nil; present, it is JSON already and decodes into any
	_ = json.Unmarshal(j.members["cty"], &h.Cty)
	return j, h, true
}

// Keys is the verification keys of another issuer. Unlike a [Set], a key may have no kid or no alg, and several may share a kid. The zero
// value verifies nothing.
type Keys struct{ keys []Public }

// ParseForeignJWKS reads the key set of another issuer and keeps the keys that may verify a signature of an allowed algorithm. A key it
// cannot use (RFC 7517 section 5: another kty or curve, a use other than sig, key_ops without verify, a private member, an RSA key under
// 2048 bits or over 8192, a point off its curve) is skipped. A document with no key left is [ErrNoKeys]; what is not a key set is another error.
func ParseForeignJWKS(b []byte, allowed []string) (Keys, error) {
	var d struct {
		Keys []json.RawMessage `json:"keys"`
	}
	if err := json.Unmarshal(b, &d); err != nil {
		return Keys{}, errors.New("jose: not a JWKS")
	}
	var out Keys
	for _, raw := range d.Keys {
		if k, ok := foreignKey(raw); ok && slices.ContainsFunc(allowed, func(a string) bool {
			return (k.Alg == "" || k.Alg == a) && fits(k.key, a)
		}) {
			out.keys = append(out.keys, k)
		}
	}
	if len(out.keys) == 0 {
		return Keys{}, ErrNoKeys
	}
	return out, nil
}

// foreignKey reads one JWK. Members are taken by their exact name, so one in another case is a member that is not known.
func foreignKey(raw json.RawMessage) (Public, bool) {
	var m map[string]json.RawMessage
	if json.Unmarshal(raw, &m) != nil {
		return Public{}, false
	}
	for _, name := range privateMembers {
		if _, ok := m[name]; ok {
			return Public{}, false
		}
	}
	ok := true
	str := func(name string) (s string) {
		if v, present := m[name]; present && json.Unmarshal(v, &s) != nil {
			ok = false
		}
		return s
	}
	if v, present := m["key_ops"]; present {
		var ops []string
		if json.Unmarshal(v, &ops) != nil || !slices.Contains(ops, "verify") {
			return Public{}, false
		}
	}
	out := Public{KID: str("kid"), Alg: str("alg")}
	use, kty, crv := str("use"), str("kty"), str("crv")
	var err error
	switch {
	case kty == "RSA":
		out.key, err = foreignRSAKey(dec(str("n")), dec(str("e")))
	case kty == "EC" && crv == "P-256":
		out.key, err = ECKey(elliptic.P256(), dec(str("x")), dec(str("y")))
	case kty == "EC" && crv == "P-384":
		out.key, err = ECKey(elliptic.P384(), dec(str("x")), dec(str("y")))
	case kty == "EC" && crv == "P-521":
		out.key, err = ECKey(elliptic.P521(), dec(str("x")), dec(str("y")))
	case kty == "OKP" && crv == "Ed25519":
		out.key = ed25519.PublicKey(dec(str("x"))) // fits checks the length
	default:
		return Public{}, false
	}
	return out, ok && err == nil && (use == "" || use == "sig")
}

// Verify checks a compact JWS of another issuer and returns its header and payload. The candidates are the keys with the kid of the
// token, all keys when it names none; a key with an alg takes tokens of that alg only. The header's alg must be one of allowed and fit
// the key. Every refusal is [ErrInvalid].
func (s Keys) Verify(token string, allowed []string) (header, payload []byte, err error) {
	j, h, ok := foreign(token, allowed)
	if !ok {
		return nil, nil, ErrInvalid
	}
	for _, k := range s.keys {
		if (h.KID == "" || k.KID == h.KID) && (k.Alg == "" || k.Alg == h.Alg) && VerifySig(k.key, h.Alg, j.input, j.sig) {
			return j.header, j.payload, nil
		}
	}
	return nil, nil, ErrInvalid
}
