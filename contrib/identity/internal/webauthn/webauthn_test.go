// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package webauthn

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/contrib/identity/internal/webauthn/webauthntest"
)

const (
	rp     = "example.com"
	origin = "https://app.example.com"
	chal   = "Y2hhbGxlbmdlLW9mLXRoZS1yZWxheWluZy1wYXJ0eS0x"
)

func expect(typ string) Expect {
	return Expect{Type: typ, Challenge: chal, Origins: []string{origin}, RPID: rp}
}

func refusedErr(t *testing.T, name string, err error) {
	t.Helper()
	if !errors.Is(err, ErrRefused) {
		t.Errorf("%s: %v, want a refusal", name, err)
	}
}

// PK-4 (the verifier's half): a registration of each algorithm passes, and each check of §7.1 refuses a response that fails it alone.
func TestARegistrationPassesEachCheckOfLevel3(t *testing.T) {
	t.Parallel()
	for _, alg := range Algorithms {
		a := webauthntest.New(alg, []byte("user"))
		cd, att := a.Register(chal, origin, rp)
		c, err := VerifyRegistration(expect(TypeCreate), cd, att, Algorithms)
		if err != nil || !bytes.Equal(c.ID, a.ID) || c.Alg != alg || !bytes.Equal(c.AAGUID, a.AAGUID) || !c.BE || !c.BS {
			t.Fatalf("alg %d: %+v %v", alg, c, err)
		}
		if _, err := ParseKey(c.Key); err != nil {
			t.Fatalf("alg %d: the stored key does not parse: %v", alg, err)
		}
	}
	for name, breakIt := range map[string]func(a *webauthntest.Authenticator, e *Expect, algs *[]int64){
		"type":      func(a *webauthntest.Authenticator, _ *Expect, _ *[]int64) { a.Type = TypeGet },
		"challenge": func(_ *webauthntest.Authenticator, e *Expect, _ *[]int64) { e.Challenge = "b3RoZXI" },
		"origin": func(_ *webauthntest.Authenticator, e *Expect, _ *[]int64) {
			e.Origins = []string{"https://evil.example"}
		},
		"rpIdHash":     func(_ *webauthntest.Authenticator, e *Expect, _ *[]int64) { e.RPID = "other.example" },
		"cross origin": func(a *webauthntest.Authenticator, _ *Expect, _ *[]int64) { a.CrossOrigin = true },
		"UP":           func(a *webauthntest.Authenticator, _ *Expect, _ *[]int64) { a.UP = false },
		"UV":           func(a *webauthntest.Authenticator, _ *Expect, _ *[]int64) { a.UV = false },
		"BE 0 BS 1":    func(a *webauthntest.Authenticator, _ *Expect, _ *[]int64) { a.BE, a.BS = false, true },
		"alg":          func(_ *webauthntest.Authenticator, _ *Expect, algs *[]int64) { *algs = []int64{RS256} },
		"id too long":  func(a *webauthntest.Authenticator, _ *Expect, _ *[]int64) { a.ID = make([]byte, 1024) }, // §7.1 step 25: at most 1023 bytes
	} {
		a := webauthntest.New(ES256, []byte("user"))
		e, algs := expect(TypeCreate), slices.Clone(Algorithms)
		breakIt(a, &e, &algs)
		cd, att := a.Register(chal, origin, rp)
		_, err := VerifyRegistration(e, cd, att, algs)
		refusedErr(t, name, err)
	}
	// a credential id of exactly 1023 bytes is taken
	a := webauthntest.New(EdDSA, []byte("user"))
	a.ID = make([]byte, 1023)
	cd, att := a.Register(chal, origin, rp)
	if _, err := VerifyRegistration(expect(TypeCreate), cd, att, Algorithms); err != nil {
		t.Errorf("an id of 1023 bytes: %v", err)
	}
}

// PK-6 and PK-12 (the verifier's half): an assertion of each algorithm passes; each check of §7.2 refuses one that fails it alone, a UP-only
// assertion (UV 0) and a signature of another key among them.
func TestAnAssertionPassesEachCheckOfLevel3(t *testing.T) {
	t.Parallel()
	for _, alg := range Algorithms {
		a := webauthntest.New(alg, []byte("user"))
		a.Count = 7
		k, err := ParseKey(a.COSEKey())
		if err != nil {
			t.Fatal(err)
		}
		cd, ad, sig := a.Assert(chal, origin, rp)
		got, err := VerifyAssertion(expect(TypeGet), cd, ad, sig, k)
		if err != nil || got.SignCount != 7 || !got.BE || !got.BS || !got.UV {
			t.Fatalf("alg %d: %+v %v", alg, got, err)
		}
	}
	other, _ := ParseKey(webauthntest.New(ES256, nil).COSEKey())
	for name, breakIt := range map[string]func(a *webauthntest.Authenticator, e *Expect){
		"type":      func(a *webauthntest.Authenticator, _ *Expect) { a.Type = TypeCreate },
		"challenge": func(_ *webauthntest.Authenticator, e *Expect) { e.Challenge = "b3RoZXI" },
		"origin":    func(_ *webauthntest.Authenticator, e *Expect) { e.Origins = []string{"https://evil.example"} },
		"rpIdHash":  func(_ *webauthntest.Authenticator, e *Expect) { e.RPID = "other.example" },
		"UP":        func(a *webauthntest.Authenticator, _ *Expect) { a.UP = false },
		"UV":        func(a *webauthntest.Authenticator, _ *Expect) { a.UV = false },
		"BE 0 BS 1": func(a *webauthntest.Authenticator, _ *Expect) { a.BE, a.BS = false, true },
	} {
		a := webauthntest.New(ES256, []byte("user"))
		k, _ := ParseKey(a.COSEKey())
		e := expect(TypeGet)
		breakIt(a, &e)
		cd, ad, sig := a.Assert(chal, origin, rp)
		_, err := VerifyAssertion(e, cd, ad, sig, k)
		refusedErr(t, name, err)
	}
	a := webauthntest.New(ES256, []byte("user"))
	cd, ad, sig := a.Assert(chal, origin, rp)
	_, err := VerifyAssertion(expect(TypeGet), cd, ad, sig, other)
	refusedErr(t, "another key", err)
	_, err = VerifyAssertion(expect(TypeGet), cd, slices.Concat(ad[:33], []byte{0, 0, 0, 9}), sig, mustKey(t, a))
	refusedErr(t, "a changed counter (the signature covers the data)", err)
}

func mustKey(t *testing.T, a *webauthntest.Authenticator) PublicKey {
	t.Helper()
	k, err := ParseKey(a.COSEKey())
	if err != nil {
		t.Fatal(err)
	}
	return k
}

// PK-7: the counter rule of §6.1.1: 0 and 0 pass, a greater count passes, an equal or smaller one fails, a stored count and a new 0 fail.
func TestTheSignCountRuleIsLevel3s(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		stored, got uint32
		ok          bool
	}{{0, 0, true}, {0, 1, true}, {5, 7, true}, {7, 6, false}, {7, 7, false}, {5, 0, false}} {
		if CountOK(c.stored, c.got) != c.ok {
			t.Errorf("stored %d, new %d: %v, want %v", c.stored, c.got, !c.ok, c.ok)
		}
	}
}

// The decoder takes what a ceremony carries and refuses the rest: a float, a tag, an indefinite length, a length past the input, a map key
// twice or of another type, text that is not UTF-8, and nesting deeper than maxDepth.
func TestTheCBORDecoderRefusesWhatACeremonyNeverCarries(t *testing.T) {
	t.Parallel()
	ok := webauthntest.Encode(map[any]any{"a": []any{int64(-300), []byte{1, 2}, true, false}, int64(5): "x"})
	v, rest, err := decodeCBOR(append(ok, 0xff))
	if err != nil || !bytes.Equal(rest, []byte{0xff}) || v.(map[any]any)[int64(5)] != "x" {
		t.Fatalf("a good item: %v %x %v", v, rest, err)
	}
	// eight levels of nesting are read (the innermost item at depth 8), nine are not
	if _, _, err := decodeCBOR(append(bytes.Repeat([]byte{0x81}, 8), 0x00)); err != nil {
		t.Errorf("eight levels: %v", err)
	}
	deep := bytes.Repeat([]byte{0x81}, 9)
	for name, b := range map[string][]byte{
		"float":       {0xfa, 0, 0, 0, 0},
		"tag":         {0xc0, 0x01},
		"indefinite":  {0x5f, 0x41, 0x00, 0xff},
		"long bytes":  {0x5a, 0xff, 0xff, 0xff, 0xff, 0x00},
		"long array":  {0x9b, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff},
		"key twice":   {0xa2, 0x01, 0x01, 0x01, 0x02},
		"bytes key":   {0xa1, 0x41, 0x00, 0x01},
		"not UTF-8":   {0x62, 0xc3, 0x28},
		"too deep":    append(deep, 0x00),
		"empty":       {},
		"big integer": {0x1b, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff},
		"truncated":   {0x19, 0x01},
		"undefined":   {0xf7},
	} {
		if _, _, err := decodeCBOR(b); err == nil {
			t.Errorf("%s: decoded", name)
		}
	}
}

// The authenticator data's length agrees with its flags: bytes after what the flags announce, an extension flag with no map and attested
// data cut short are refused.
func TestTheAuthenticatorDataIsWhatItsFlagsSay(t *testing.T) {
	t.Parallel()
	a := webauthntest.New(ES256, nil)
	good := a.AuthData(rp, true)
	if got, err := ParseAuthData(good); err != nil || !bytes.Equal(got.CredentialID, a.ID) || !bytes.Equal(got.Key, a.COSEKey()) {
		t.Fatalf("good: %+v %v", got, err)
	}
	noAT := a.AuthData(rp, false)
	withED := slices.Clone(noAT)
	withED[32] |= flagED
	withED = append(withED, webauthntest.Encode(map[any]any{"credProps": true})...)
	if _, err := ParseAuthData(withED); err != nil {
		t.Errorf("extensions: %v", err)
	}
	for name, b := range map[string][]byte{
		"trailing":       append(slices.Clone(noAT), 0),
		"ED no map":      func() []byte { b := slices.Clone(noAT); b[32] |= flagED; return append(b, 0x01) }(),
		"AT cut":         good[:len(good)-1],
		"short":          noAT[:36],
		"zero length id": func() []byte { b := slices.Clone(good[:55]); binary.BigEndian.PutUint16(b[53:], 0); return b }(),
	} {
		_, err := ParseAuthData(b)
		refusedErr(t, name, err)
	}
}

// A key is taken only of an algorithm offered, with its key type and curve, a point of the curve and an RSA modulus of 2048 bits or more.
func TestAKeyIsOfTheAlgorithmItsTypeAndCurveSay(t *testing.T) {
	t.Parallel()
	ec := webauthntest.New(ES256, nil).COSEKey()
	v, _, _ := decodeCBOR(ec)
	m := v.(map[any]any)
	with := func(k, val any) []byte {
		c := map[any]any{}
		for a, b := range m {
			c[a] = b
		}
		if val == nil {
			delete(c, k)
		} else {
			c[k] = val
		}
		return webauthntest.Encode(c)
	}
	off := slices.Clone(m[int64(coseX)].([]byte))
	off[0] ^= 1
	for name, b := range map[string][]byte{
		"no alg":       with(int64(coseAlg), nil),
		"alg of RSA":   with(int64(coseAlg), RS256),
		"P-384":        with(int64(coseCrv), int64(2)),
		"off curve":    with(int64(coseX), off),
		"short x":      with(int64(coseX), []byte{1}),
		"kty of OKP":   with(int64(coseKty), int64(ktyOKP)),
		"trailing":     append(slices.Clone(ec), 0),
		"not a map":    webauthntest.Encode([]any{int64(1)}),
		"HMAC (alg 5)": with(int64(coseAlg), int64(5)),
	} {
		_, err := ParseKey(b)
		refusedErr(t, name, err)
	}
	small := webauthntest.Encode(map[any]any{int64(1): int64(3), int64(3): RS256, int64(-1): bytes.Repeat([]byte{0xff}, 128), int64(-2): []byte{1, 0, 1}})
	_, err := ParseKey(small)
	refusedErr(t, "RSA 1024", err)
	// RFC 8230 4: n and e in the fewest octets; a leading zero octet refuses the key (the same check as a JWK's, jose.RSAKey)
	modulus := append([]byte{0xc1}, bytes.Repeat([]byte{0xff}, 255)...)
	rsaKey := func(n, e []byte) []byte {
		return webauthntest.Encode(map[any]any{int64(1): int64(3), int64(3): RS256, int64(-1): n, int64(-2): e})
	}
	if _, err := ParseKey(rsaKey(modulus, []byte{1, 0, 1})); err != nil {
		t.Fatalf("a minimal RSA 2048 key: %v", err)
	}
	for name, b := range map[string][]byte{"n with a leading zero": rsaKey(append([]byte{0}, modulus...), []byte{1, 0, 1}), "e with a leading zero": rsaKey(modulus, []byte{0, 1, 0, 1})} {
		_, err := ParseKey(b)
		refusedErr(t, name, err)
	}
	if _, err := ParseKey(bytes.Repeat([]byte{0}, MaxKey+1)); err == nil || !strings.Contains(err.Error(), "too long") {
		t.Errorf("a key over MaxKey: %v", err)
	}
}

// Interop (A6): the answers SimpleWebAuthn 13.3's startRegistration and startAuthentication return (testdata/simplewebauthn.json, made by
// testdata/simplewebauthn.mjs from options shaped as the module answers them) pass the verifier unchanged: the registration's key verifies the
// authentication's signature, and the userHandle is the options' user.id.
func TestSimpleWebAuthnsAnswersVerify(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile("testdata/simplewebauthn.json")
	if err != nil {
		t.Fatal(err)
	}
	type answer struct {
		ID, RawID string
		Response  struct{ ClientDataJSON, AttestationObject, AuthenticatorData, Signature, UserHandle string }
	}
	var f struct {
		Origin, RP string
		Creation   struct {
			Challenge string
			User      struct{ ID string }
		}
		Request                      struct{ Challenge string }
		Registration, Authentication answer
	}
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	dec := func(s string) []byte {
		b, err := Base64(s)
		if err != nil {
			t.Fatalf("%q: %v", s, err)
		}
		return b
	}
	c, err := VerifyRegistration(Expect{Type: TypeCreate, Challenge: f.Creation.Challenge, Origins: []string{f.Origin}, RPID: f.RP},
		dec(f.Registration.Response.ClientDataJSON), dec(f.Registration.Response.AttestationObject), Algorithms)
	if err != nil || Text(c.ID) != f.Registration.RawID || c.Alg != ES256 {
		t.Fatalf("SimpleWebAuthn's registration: %+v %v", c, err)
	}
	k, err := ParseKey(c.Key)
	if err != nil {
		t.Fatal(err)
	}
	a := f.Authentication.Response
	got, err := VerifyAssertion(Expect{Type: TypeGet, Challenge: f.Request.Challenge, Origins: []string{f.Origin}, RPID: f.RP}, dec(a.ClientDataJSON), dec(a.AuthenticatorData), dec(a.Signature), k)
	if err != nil || !CountOK(c.SignCount, got.SignCount) || a.UserHandle != f.Creation.User.ID || f.Authentication.RawID != f.Registration.RawID {
		t.Fatalf("SimpleWebAuthn's authentication: %+v %v", got, err)
	}
}

func FuzzParseAuthData(f *testing.F) {
	f.Add(webauthntest.New(ES256, nil).AuthData(rp, true))
	f.Fuzz(func(t *testing.T, b []byte) {
		a, err := ParseAuthData(b)
		if err == nil && a.Key != nil {
			_, _ = ParseKey(a.Key)
		}
	})
}
