// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Package webauthn is the relying party's half of W3C Web Authentication Level 3 (Recommendation, 25 August 2026) on the standard library
// only: the checks of a registration (§7.1) and of an authentication (§7.2) that are about the bytes of a response, the authenticator data
// (§6.1), the CBOR it holds and the credential public key as a COSE_Key (§6.5.1.1) of ES256, EdDSA (Ed25519) or RS256. What a check needs of the
// relying party's state (the challenge it issued, the record of the credential, the user) is the caller's: [Expect] carries the challenge, the
// origins and the RP ID, and the caller compares the record (its user, its BE flag, its signCount). Every refusal wraps [ErrRefused] and says no
// value of the response.
//
// User verification is required by every ceremony (lead ruling M-B on Z0laws/Passkey.lean): a response without the UV flag is refused, so a
// credential this package accepts has uvInitialized true. The attestation statement is not verified: z0 asks for attestation "none" and trusts no
// attestation, so only the authenticator data is read (its AAGUID is kept to name the passkey's provider).
package webauthn

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"slices"
)

// The COSE algorithms a credential's key may have (IANA COSE Algorithms), in the order the creation options offer them.
const (
	ES256 int64 = -7   // ECDSA with SHA-256 on P-256
	EdDSA int64 = -8   // Ed25519
	RS256 int64 = -257 // RSASSA-PKCS1-v1_5 with SHA-256
)

// Algorithms are the algorithms of [ES256], [EdDSA] and [RS256], the pubKeyCredParams of a registration's options.
var Algorithms = []int64{ES256, EdDSA, RS256}

// The types of clientDataJSON (§5.8.1).
const (
	TypeCreate = "webauthn.create"
	TypeGet    = "webauthn.get"
)

const (
	// MaxCredentialID is the longest credential id a registration takes (§7.1 step 25: at most 1023 bytes).
	MaxCredentialID = 1023
	// MaxKey is the longest credential public key, in COSE bytes: an RSA key of 4096 bits is about 550.
	MaxKey = 1024
	// minRSABits is the shortest RSA modulus taken.
	minRSABits = 2048
)

// ErrRefused is wrapped by every refusal of a response.
var ErrRefused = errors.New("webauthn: the response is refused")

func refused(why string) error { return fmt.Errorf("%w: %s", ErrRefused, why) }

// Base64 decodes a member of a response or of the options: base64url with no padding, as the JSON forms of Level 3 (§5.1) and
// SimpleWebAuthn write it.
func Base64(s string) ([]byte, error) { return base64.RawURLEncoding.Strict().DecodeString(s) }

// Text is b as [Base64] reads it.
func Text(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

// Expect is what the relying party expects of clientDataJSON and of the authenticator data.
type Expect struct {
	Type      string   // TypeCreate or TypeGet
	Challenge string   // the challenge the options carried, as base64url
	Origins   []string // the origins of the app (§13.4.9): the response's must be one of them, exactly
	RPID      string   // the RP ID: the authenticator data's rpIdHash is its SHA-256
}

// clientData is the members of clientDataJSON a ceremony reads (§5.8.1).
type clientData struct {
	Type        string `json:"type"`
	Challenge   string `json:"challenge"`
	Origin      string `json:"origin"`
	CrossOrigin bool   `json:"crossOrigin"`
}

// ChallengeOf is the challenge clientDataJSON names: what the caller finds its challenge row by. It checks nothing else.
func ChallengeOf(clientDataJSON []byte) (string, error) {
	var c clientData
	if err := json.Unmarshal(clientDataJSON, &c); err != nil || c.Challenge == "" {
		return "", refused("clientDataJSON is not a client data")
	}
	return c.Challenge, nil
}

// checkClient is §7.1 steps 7 to 10 and §7.2 steps 10 to 13: the type, the challenge, an expected origin, and no cross-origin call (an iframe
// of another origin: z0 offers no related origins, §5.11).
func (e Expect) checkClient(raw []byte) error {
	var c clientData
	if err := json.Unmarshal(raw, &c); err != nil {
		return refused("clientDataJSON is not a client data")
	}
	switch {
	case c.Type != e.Type:
		return refused("the client data is of another ceremony")
	case e.Challenge == "" || subtle.ConstantTimeCompare([]byte(c.Challenge), []byte(e.Challenge)) != 1:
		return refused("the client data names another challenge")
	case !slices.Contains(e.Origins, c.Origin):
		return refused("the client data names an origin of another site")
	case c.CrossOrigin:
		return refused("the ceremony ran in a frame of another origin")
	}
	return nil
}

// AuthData is the authenticator data (§6.1) as a ceremony reads it.
type AuthData struct {
	RPIDHash       []byte
	UP, UV, BE, BS bool
	SignCount      uint32
	// The attested credential data (§6.5.2), at a registration only: nil when the AT flag is not set.
	AAGUID, CredentialID, Key []byte
}

// The flags of the authenticator data (§6.1).
const (
	flagUP = 1 << 0
	flagUV = 1 << 2
	flagBE = 1 << 3
	flagBS = 1 << 4
	flagAT = 1 << 6
	flagED = 1 << 7
)

// ParseAuthData reads the authenticator data: the rpIdHash, the flags and signCount; with AT the AAGUID, the credential id and its key (one
// CBOR item); with ED the extensions (one CBOR map, not read). Anything left after them is refused, as a flag that says data is there and
// none is.
func ParseAuthData(b []byte) (AuthData, error) {
	if len(b) < 37 {
		return AuthData{}, refused("the authenticator data is too short")
	}
	f := b[32]
	a := AuthData{RPIDHash: b[:32], UP: f&flagUP != 0, UV: f&flagUV != 0, BE: f&flagBE != 0, BS: f&flagBS != 0, SignCount: binary.BigEndian.Uint32(b[33:37])}
	rest := b[37:]
	if f&flagAT != 0 {
		if len(rest) < 18 {
			return AuthData{}, refused("the attested credential data is too short")
		}
		a.AAGUID = rest[:16]
		n := int(binary.BigEndian.Uint16(rest[16:18]))
		rest = rest[18:]
		if n == 0 || n > MaxCredentialID || n > len(rest) {
			return AuthData{}, refused("the credential id is empty, longer than 1023 bytes, or longer than the data")
		}
		a.CredentialID, rest = rest[:n], rest[n:]
		_, after, err := decodeCBOR(rest)
		if err != nil {
			return AuthData{}, refused("the credential public key is not CBOR")
		}
		a.Key, rest = rest[:len(rest)-len(after)], after
	}
	if f&flagED != 0 {
		v, after, err := decodeCBOR(rest)
		if _, ok := v.(map[any]any); err != nil || !ok {
			return AuthData{}, refused("the extensions are not a CBOR map")
		}
		rest = after
	}
	if len(rest) != 0 {
		return AuthData{}, refused("the authenticator data has bytes its flags do not announce")
	}
	return a, nil
}

// checkAuth is what both ceremonies ask of the authenticator data (§7.1 steps 13 to 17, §7.2 steps 15 to 18): the rpIdHash of the RP ID,
// the user present, the user verified (always required here), and a backup state only for a credential that is backup eligible (§6.1.3).
func (e Expect) checkAuth(a AuthData) error {
	want := sha256.Sum256([]byte(e.RPID))
	switch {
	case subtle.ConstantTimeCompare(a.RPIDHash, want[:]) != 1:
		return refused("the authenticator data is of another RP ID")
	case !a.UP:
		return refused("the user was not present")
	case !a.UV:
		return refused("the user was not verified")
	case a.BS && !a.BE:
		return refused("a credential that is not backup eligible says it is backed up")
	}
	return nil
}

// PublicKey is a credential public key: its COSE algorithm and the key.
type PublicKey struct {
	Alg int64
	key crypto.PublicKey
}

// The members of a COSE_Key a credential's key has (RFC 9052 §7, RFC 9053 §7).
const (
	coseKty, coseAlg       = 1, 3
	coseCrv, coseX, coseY  = -1, -2, -3 // EC2 and OKP
	coseN, coseE           = -1, -2     // RSA
	ktyOKP, ktyEC2, ktyRSA = 1, 2, 3
	crvP256, crvEd25519    = 1, 6
)

// ParseKey reads a COSE_Key (one CBOR map, nothing after it) of an algorithm of [Algorithms]: an EC2 key on P-256 for ES256 (the point must
// be on the curve), an OKP key on Ed25519 for EdDSA, an RSA key of at least 2048 bits for RS256. The key type, the curve and the algorithm must
// agree.
func ParseKey(cose []byte) (PublicKey, error) {
	if len(cose) > MaxKey {
		return PublicKey{}, refused("the credential public key is too long")
	}
	v, rest, err := decodeCBOR(cose)
	m, ok := v.(map[any]any)
	if err != nil || !ok || len(rest) != 0 {
		return PublicKey{}, refused("the credential public key is not a COSE key")
	}
	num := func(k int64) (int64, bool) { n, ok := m[k].(int64); return n, ok }
	octets := func(k int64) []byte { b, _ := m[k].([]byte); return b }
	kty, _ := num(coseKty)
	alg, _ := num(coseAlg)
	crv, _ := num(coseCrv)
	switch {
	case alg == ES256 && kty == ktyEC2 && crv == crvP256:
		x, y := octets(coseX), octets(coseY)
		if len(x) != 32 || len(y) != 32 {
			return PublicKey{}, refused("the P-256 key is not two coordinates of 32 bytes")
		}
		k, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), slices.Concat([]byte{4}, x, y))
		if err != nil {
			return PublicKey{}, refused("the P-256 key is not a point of the curve")
		}
		return PublicKey{ES256, k}, nil
	case alg == EdDSA && kty == ktyOKP && crv == crvEd25519:
		x := octets(coseX)
		if len(x) != ed25519.PublicKeySize {
			return PublicKey{}, refused("the Ed25519 key is not 32 bytes")
		}
		return PublicKey{EdDSA, ed25519.PublicKey(slices.Clone(x))}, nil
	case alg == RS256 && kty == ktyRSA:
		n, e := octets(coseN), octets(coseE)
		mod, exp := new(big.Int).SetBytes(n), new(big.Int).SetBytes(e)
		if len(n) == 0 || n[0] == 0 || mod.BitLen() < minRSABits || !exp.IsInt64() || exp.Int64() < 3 || exp.Int64() > 1<<31-1 || exp.Bit(0) == 0 {
			return PublicKey{}, refused("the RSA key is shorter than 2048 bits or its exponent is not an odd number below 2^31")
		}
		return PublicKey{RS256, &rsa.PublicKey{N: mod, E: int(exp.Int64())}}, nil
	}
	return PublicKey{}, refused("the credential public key is of an algorithm, a key type or a curve that is not offered")
}

// Verify says sig is k's signature of msg: ASN.1 DER for ES256 (§6.5.6), the 64 bytes of RFC 8032 for EdDSA, PKCS #1 v1.5 for RS256.
func (k PublicKey) Verify(msg, sig []byte) bool {
	h := sha256.Sum256(msg)
	switch p := k.key.(type) {
	case *ecdsa.PublicKey:
		return k.Alg == ES256 && ecdsa.VerifyASN1(p, h[:], sig)
	case ed25519.PublicKey:
		return k.Alg == EdDSA && ed25519.Verify(p, msg, sig)
	case *rsa.PublicKey:
		return k.Alg == RS256 && rsa.VerifyPKCS1v15(p, crypto.SHA256, h[:], sig) == nil
	}
	return false
}

// Credential is what a registration that passed gives the relying party to store (§4, "Credential Record"; uvInitialized is true, as every
// ceremony requires UV).
type Credential struct {
	ID, Key, AAGUID []byte // the credential id, its COSE public key and the authenticator's AAGUID
	Alg             int64
	SignCount       uint32
	BE, BS          bool
}

// VerifyRegistration is §7.1 for the bytes of a RegistrationResponseJSON (its clientDataJSON and attestationObject, decoded from base64url):
// steps 7 to 10 (the client data), 11 and 12 (the attestation object, CBOR: fmt, attStmt and authData, nothing else), 13 to 17 (the
// authenticator data: rpIdHash, UP, UV, BE and BS), the attested credential data present, the credential id at most 1023 bytes (step 25), and
// the key parsed and of an algorithm of algs, the options' pubKeyCredParams (step 20). The attestation statement is not verified (z0 asks for
// "none" and trusts no attestation: §7.1 step 21 with the attestation type None). That the credential id is not registered yet (step 26) and
// that the user may register it are the caller's.
func VerifyRegistration(e Expect, clientDataJSON, attestationObject []byte, algs []int64) (Credential, error) {
	if e.Type != TypeCreate {
		return Credential{}, refused("a registration expects webauthn.create")
	}
	if err := e.checkClient(clientDataJSON); err != nil {
		return Credential{}, err
	}
	v, rest, err := decodeCBOR(attestationObject)
	obj, ok := v.(map[any]any)
	if err != nil || !ok || len(rest) != 0 || len(obj) != 3 {
		return Credential{}, refused("the attestation object is not a CBOR map of fmt, attStmt and authData")
	}
	_, isFmt := obj["fmt"].(string)
	_, isStmt := obj["attStmt"].(map[any]any)
	raw, isData := obj["authData"].([]byte)
	if !isFmt || !isStmt || !isData {
		return Credential{}, refused("the attestation object is not a CBOR map of fmt, attStmt and authData")
	}
	a, err := ParseAuthData(raw)
	if err != nil {
		return Credential{}, err
	}
	if err := e.checkAuth(a); err != nil {
		return Credential{}, err
	}
	if a.CredentialID == nil {
		return Credential{}, refused("the authenticator data attests no credential")
	}
	k, err := ParseKey(a.Key)
	if err != nil {
		return Credential{}, err
	}
	if !slices.Contains(algs, k.Alg) {
		return Credential{}, refused("the credential's algorithm is not one the options offered")
	}
	return Credential{ID: bytes.Clone(a.CredentialID), Key: bytes.Clone(a.Key), AAGUID: bytes.Clone(a.AAGUID), Alg: k.Alg, SignCount: a.SignCount, BE: a.BE, BS: a.BS}, nil
}

// VerifyAssertion is §7.2 for the bytes of an AuthenticationResponseJSON (its clientDataJSON, authenticatorData and signature) against the
// stored key of the credential the caller found by its id: steps 10 to 13 (the client data), 15 to 18 (rpIdHash, UP, UV, BE and BS), and the
// signature over authenticatorData and the SHA-256 of clientDataJSON (steps 19 to 21). It returns the authenticator data, whose BE the caller
// compares with the stored one and whose signCount with the stored count ([CountOK]); the credential's user and userHandle are the caller's too.
func VerifyAssertion(e Expect, clientDataJSON, authenticatorData, signature []byte, k PublicKey) (AuthData, error) {
	if e.Type != TypeGet {
		return AuthData{}, refused("an assertion expects webauthn.get")
	}
	if err := e.checkClient(clientDataJSON); err != nil {
		return AuthData{}, err
	}
	a, err := ParseAuthData(authenticatorData)
	if err != nil {
		return AuthData{}, err
	}
	if err := e.checkAuth(a); err != nil {
		return AuthData{}, err
	}
	h := sha256.Sum256(clientDataJSON)
	if !k.Verify(slices.Concat(authenticatorData, h[:]), signature) {
		return AuthData{}, refused("the signature is not the credential's")
	}
	return a, nil
}

// CountOK is the signature counter rule of §6.1.1 as z0 applies it (as SimpleWebAuthn does: the ceremony fails): accepted iff both the
// stored and the new count are 0 (an authenticator that keeps none, a synced passkey), or the new one is greater.
func CountOK(stored, got uint32) bool { return stored == 0 && got == 0 || got > stored }
