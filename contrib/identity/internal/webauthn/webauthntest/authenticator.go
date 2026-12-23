// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Package webauthntest is a software authenticator for the tests of the passkeys: it makes the clientDataJSON, the attestation object and the
// assertion a browser and an authenticator would (W3C WebAuthn Level 3, attestation "none"), with every flag and member a test may break. It is
// test support: no code of the module imports it.
package webauthntest

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"math/big"
	"slices"
	"sort"
)

// The COSE algorithms (the values of the module's webauthn package).
const (
	ES256 int64 = -7
	EdDSA int64 = -8
	RS256 int64 = -257
)

// Authenticator holds one credential. Its exported members are what the next ceremony says; a test changes one to break that ceremony.
type Authenticator struct {
	Alg        int64
	ID         []byte // the credential id
	UserHandle []byte // nil: the assertion carries none
	AAGUID     []byte
	Count      uint32 // the signature counter of the next ceremony
	// The flags of the next ceremony's authenticator data.
	UP, UV, BE, BS bool
	// Type, when not empty, replaces the type of the next client data; CrossOrigin sets its crossOrigin.
	Type        string
	CrossOrigin bool
	signer      crypto.Signer
}

// New is an authenticator of alg (ES256, EdDSA or RS256) whose credential is the user's of userHandle: a random credential id of 32 bytes,
// user presence and verification on, backup eligible and backed up (a synced passkey), the counter at 0.
func New(alg int64, userHandle []byte) *Authenticator {
	a := &Authenticator{Alg: alg, ID: random(32), UserHandle: userHandle, AAGUID: random(16), UP: true, UV: true, BE: true, BS: true}
	var err error
	switch alg {
	case ES256:
		a.signer, err = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	case EdDSA:
		_, a.signer, err = ed25519.GenerateKey(rand.Reader)
	case RS256:
		a.signer, err = rsa.GenerateKey(rand.Reader, 2048)
	default:
		panic("webauthntest: no such algorithm")
	}
	if err != nil {
		panic(err)
	}
	return a
}

func random(n int) []byte {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return b
}

// COSEKey is the credential public key as a COSE_Key.
func (a *Authenticator) COSEKey() []byte {
	switch k := a.signer.Public().(type) {
	case *ecdsa.PublicKey:
		b, _ := k.Bytes() // 0x04 || x || y
		return Encode(map[any]any{int64(1): int64(2), int64(3): ES256, int64(-1): int64(1), int64(-2): b[1:33], int64(-3): b[33:65]})
	case ed25519.PublicKey:
		return Encode(map[any]any{int64(1): int64(1), int64(3): EdDSA, int64(-1): int64(6), int64(-2): []byte(k)})
	case *rsa.PublicKey:
		return Encode(map[any]any{int64(1): int64(3), int64(3): RS256, int64(-1): k.N.Bytes(), int64(-2): big.NewInt(int64(k.E)).Bytes()})
	}
	panic("webauthntest: no key")
}

// ClientData is the clientDataJSON of a ceremony of typ for challenge at origin.
func (a *Authenticator) ClientData(typ, challenge, origin string) []byte {
	if a.Type != "" {
		typ = a.Type
	}
	b, _ := json.Marshal(map[string]any{"type": typ, "challenge": challenge, "origin": origin, "crossOrigin": a.CrossOrigin})
	return b
}

// AuthData is the authenticator data for rpID, with the attested credential data when attested.
func (a *Authenticator) AuthData(rpID string, attested bool) []byte {
	h := sha256.Sum256([]byte(rpID))
	var f byte
	for bit, on := range map[byte]bool{1 << 0: a.UP, 1 << 2: a.UV, 1 << 3: a.BE, 1 << 4: a.BS, 1 << 6: attested} {
		if on {
			f |= bit
		}
	}
	out := slices.Concat(h[:], []byte{f}, binary.BigEndian.AppendUint32(nil, a.Count))
	if attested {
		out = slices.Concat(out, a.AAGUID, binary.BigEndian.AppendUint16(nil, uint16(len(a.ID))), a.ID, a.COSEKey()) // #nosec G115 -- a test authenticator: its id is the few bytes a test sets
	}
	return out
}

// Register is a registration: the clientDataJSON and the attestation object (attestation "none").
func (a *Authenticator) Register(challenge, origin, rpID string) (clientDataJSON, attestationObject []byte) {
	return a.ClientData("webauthn.create", challenge, origin), Encode(map[any]any{"fmt": "none", "attStmt": map[any]any{}, "authData": a.AuthData(rpID, true)})
}

// Assert is an authentication: the clientDataJSON, the authenticator data and the signature over both.
func (a *Authenticator) Assert(challenge, origin, rpID string) (clientDataJSON, authenticatorData, signature []byte) {
	clientDataJSON = a.ClientData("webauthn.get", challenge, origin)
	authenticatorData = a.AuthData(rpID, false)
	return clientDataJSON, authenticatorData, a.Sign(authenticatorData, clientDataJSON)
}

// Sign is the credential's signature over authenticatorData and the SHA-256 of clientDataJSON.
func (a *Authenticator) Sign(authenticatorData, clientDataJSON []byte) []byte {
	h := sha256.Sum256(clientDataJSON)
	msg := slices.Concat(authenticatorData, h[:])
	var sig []byte
	var err error
	if a.Alg == EdDSA {
		sig, err = a.signer.Sign(rand.Reader, msg, crypto.Hash(0))
	} else {
		d := sha256.Sum256(msg)
		sig, err = a.signer.Sign(rand.Reader, d[:], crypto.SHA256)
	}
	if err != nil {
		panic(err)
	}
	return sig
}

// b64 is base64url with no padding, as the JSON forms write bytes.
func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

// RegistrationJSON is the RegistrationResponseJSON SimpleWebAuthn's startRegistration (13.3) returns, member for member.
func (a *Authenticator) RegistrationJSON(challenge, origin, rpID string) map[string]any {
	cd, att := a.Register(challenge, origin, rpID)
	return map[string]any{
		"id": b64(a.ID), "rawId": b64(a.ID), "type": "public-key",
		"response": map[string]any{"clientDataJSON": b64(cd), "attestationObject": b64(att), "transports": []string{"internal", "hybrid"},
			"publicKeyAlgorithm": a.Alg, "authenticatorData": b64(a.AuthData(rpID, true))},
		"clientExtensionResults": map[string]any{}, "authenticatorAttachment": "platform",
	}
}

// AuthenticationJSON is the AuthenticationResponseJSON SimpleWebAuthn's startAuthentication (13.3) returns; userHandle is left out when the
// authenticator has none, as there.
func (a *Authenticator) AuthenticationJSON(challenge, origin, rpID string) map[string]any {
	cd, ad, sig := a.Assert(challenge, origin, rpID)
	resp := map[string]any{"clientDataJSON": b64(cd), "authenticatorData": b64(ad), "signature": b64(sig)}
	if a.UserHandle != nil {
		resp["userHandle"] = b64(a.UserHandle)
	}
	return map[string]any{"id": b64(a.ID), "rawId": b64(a.ID), "type": "public-key", "response": resp,
		"clientExtensionResults": map[string]any{}, "authenticatorAttachment": "platform"}
}

// Encode is the CBOR of v (int64, []byte, string, bool, []any, map[any]any), a map's keys in the canonical order of CTAP2 (shorter encoding
// first, then bytewise).
func Encode(v any) []byte {
	var b bytes.Buffer
	encode(&b, v)
	return b.Bytes()
}

func head(b *bytes.Buffer, major byte, n uint64) {
	switch {
	case n < 24:
		b.WriteByte(major<<5 | byte(n))
	case n < 1<<8:
		b.Write([]byte{major<<5 | 24, byte(n)})
	case n < 1<<16:
		b.WriteByte(major<<5 | 25)
		b.Write(binary.BigEndian.AppendUint16(nil, uint16(n)))
	case n < 1<<32:
		b.WriteByte(major<<5 | 26)
		b.Write(binary.BigEndian.AppendUint32(nil, uint32(n)))
	default:
		b.WriteByte(major<<5 | 27)
		b.Write(binary.BigEndian.AppendUint64(nil, n))
	}
}

func encode(b *bytes.Buffer, v any) {
	switch x := v.(type) {
	case int64:
		if x >= 0 {
			head(b, 0, uint64(x))
		} else {
			head(b, 1, uint64(-1-x))
		}
	case int:
		encode(b, int64(x))
	case []byte:
		head(b, 2, uint64(len(x)))
		b.Write(x)
	case string:
		head(b, 3, uint64(len(x)))
		b.WriteString(x)
	case bool:
		if x {
			b.WriteByte(0xf5)
		} else {
			b.WriteByte(0xf4)
		}
	case []any:
		head(b, 4, uint64(len(x)))
		for _, e := range x {
			encode(b, e)
		}
	case map[any]any:
		keys := make([][]byte, 0, len(x))
		vals := map[string]any{}
		for k, e := range x {
			kb := Encode(k)
			keys = append(keys, kb)
			vals[string(kb)] = e
		}
		sort.Slice(keys, func(i, j int) bool {
			if len(keys[i]) != len(keys[j]) {
				return len(keys[i]) < len(keys[j])
			}
			return bytes.Compare(keys[i], keys[j]) < 0
		})
		head(b, 5, uint64(len(x)))
		for _, k := range keys {
			b.Write(k)
			encode(b, vals[string(k)])
		}
	default:
		panic("webauthntest: cannot encode")
	}
}
