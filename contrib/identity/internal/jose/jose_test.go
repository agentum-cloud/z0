// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package jose

import (
	"crypto/hmac"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/asn1"
	"encoding/json"
	"math/big"
	"strings"
	"testing"
)

// RFC 7638 section 3.1: the thumbprint of this RSA key.
func TestThumbprintIsTheRFC7638Vector(t *testing.T) {
	t.Parallel()
	n := "0vx7agoebGcQSuuPiLJXZptN9nndrQmbXEps2aiAFbWhM78LhWx4cbbfAAtVT86zwu1RK7aPFFxuhDR1L6tSoc_BJECPebWKRXjBZCiFV4n3oknjhMstn64tZ_2W-5JsGY4Hc5n9yBXArwl93lqt7_RN5w6Cf0h4QyQ5v-65YGjQR0_FDW2QvzqY368QQMicAtaSqzs8KJZgnYb9c7d0zgdAZHzu6qMQvRL5hajrn1n91CbOpbISD08qNLyrdkt-bFTWhAI4vMQFh6WeZu0fM4lFd2NcRwr3XPksINHaQ-G_xBniIqbw0Ls1jF44-csFCur-kEgU8awapJzKnqDKgw"
	pub := &rsa.PublicKey{N: new(big.Int).SetBytes(dec(n)), E: 65537}
	got, err := Thumbprint(RS256, pub)
	if err != nil || got != "NzbLsXh8uDCcd-6MNwXF4W_7noWXFZAfHkxZsRGC9Xs" {
		t.Fatalf("thumbprint %q, %v", got, err)
	}
}

// RFC 7515 appendix A.2 (RS256) and A.3 (ES256): the signatures of the RFC verify under the keys of the RFC. The RFC headers carry no
// kid, so the primitive is checked directly; Set.Verify needs a kid and is tested below.
func TestTheRFC7515AppendixSignaturesVerify(t *testing.T) {
	t.Parallel()
	rsaJWK := `{"kty":"RSA","kid":"a2","n":"ofgWCuLjybRlzo0tZWJjNiuSfb4p4fAkd_wWJcyQoTbji9k0l8W26mPddxHmfHQp-Vaw-4qPCJrcS2mJPMEzP1Pt0Bm4d4QlL-yRT-SFd2lZS-pCgNMsD1W_YpRPEwOWvG6b32690r2jZ47soMZo9wGzjb_7OMg0LOL-bSf63kpaSHSXndS5z5rexMdbBYUsLA9e-KXBdQOS-UTo7WTBEMa2R2CapHg665xsmtdVMTBQY4uDZlxvb3qCo5ZwKh9kG4LT6_I5IhlJH7aGhyxXFvUK-DWNmoudF8NAco9_h9iaGNj8q2ethFkMLs91kzk2PAcDTW9gb54h4FRWyuXpoQ","e":"AQAB","alg":"RS256"}`
	rsaJWS := "eyJhbGciOiJSUzI1NiJ9.eyJpc3MiOiJqb2UiLA0KICJleHAiOjEzMDA4MTkzODAsDQogImh0dHA6Ly9leGFtcGxlLmNvbS9pc19yb290Ijp0cnVlfQ.cC4hiUPoj9Eetdgtv3hF80EGrhuB__dzERat0XF9g2VtQgr9PJbu3XOiZj5RZmh7AAuHIm4Bh-0Qc_lF5YKt_O8W2Fp5jujGbds9uJdbF9CUAr7t1dnZcAcQjbKBYNX4BAynRFdiuB--f_nZLgrnbyTyWzO75vRK5h6xBArLIARNPvkSjtQBMHlb1L07Qe7K0GarZRmB_eSN9383LcOLn6_dO--xi12jzDwusC-eOkHWEsqtFZESc6BfI7noOPqvhJ1phCnvWh6IeYI2w9QOYEUipUTI8np6LbgGY9Fs98rqVt5AXLIhWkWywlVmtVrBp0igcN_IoypGlUPQGe77Rw"
	ecJWK := `{"kty":"EC","crv":"P-256","kid":"a3","x":"f83OJ3D2xF1Bg8vub9tLe1gHMzV76e8Tus9uPHvRVEU","y":"x_FEzRu9m36HLN_tue659LNpXW6pCyStikYjKIWI5a0","alg":"ES256"}`
	ecJWS := "eyJhbGciOiJFUzI1NiJ9.eyJpc3MiOiJqb2UiLA0KICJleHAiOjEzMDA4MTkzODAsDQogImh0dHA6Ly9leGFtcGxlLmNvbS9pc19yb290Ijp0cnVlfQ.DtEhU3ljbEg8L38VWAfUAqOyKAM6-Xx-F4GawxaepmXFCgfTjDxw5djxLa8ISlSApmWQxfKTUJqPP3-Kg6NU1Q"
	for name, c := range map[string][2]string{"RS256": {rsaJWK, rsaJWS}, "ES256": {ecJWK, ecJWS}} {
		k, err := ParseJWK([]byte(c[0]))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		p := strings.Split(c[1], ".")
		if !VerifySig(k.key, k.Alg, []byte(p[0]+"."+p[1]), dec(p[2])) {
			t.Fatalf("%s: the signature of the RFC does not verify", name)
		}
		if VerifySig(k.key, k.Alg, []byte(p[0]+"."+p[1]+"x"), dec(p[2])) {
			t.Fatalf("%s: a changed input verified", name)
		}
	}
}

// RawES256 reads what an authenticator sends (WebAuthn §6.5.6) before VerifySig: canonical DER of two positive integers of at most 32 bytes,
// and nothing else, so the turn to r || s takes no signature ecdsa.VerifyASN1 would refuse (a negative r, a padded integer, a byte after it) and
// no integer FillBytes could not hold.
func TestRawES256TakesCanonicalDEROnly(t *testing.T) {
	t.Parallel()
	der := func(r, s *big.Int) []byte {
		b, err := asn1.Marshal(rs{r, s})
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	one, s := big.NewInt(1), big.NewInt(7)
	good := der(one, s)
	if raw, err := RawES256(good); err != nil || len(raw) != 64 || raw[31] != 1 || raw[63] != 7 {
		t.Fatalf("a good signature: %x %v", raw, err)
	}
	padded := []byte{0x30, 0x07, 0x02, 0x02, 0x00, 0x01, 0x02, 0x01, 0x07} // r as 00 01: not minimal
	for name, b := range map[string][]byte{
		"negative r":    der(big.NewInt(-1), s),
		"zero s":        der(one, big.NewInt(0)),
		"r of 33 bytes": der(new(big.Int).Lsh(one, 256), s),
		"trailing":      append(append([]byte(nil), good...), 0),
		"padded r":      padded,
		"empty":         nil,
	} {
		if raw, err := RawES256(b); err == nil {
			t.Errorf("%s: taken as %x", name, raw)
		}
	}
}

func keys(t *testing.T) (rsaK, ecK *Private, set Set) {
	t.Helper()
	var err error
	if rsaK, err = Generate(RS256); err != nil {
		t.Fatal(err)
	}
	if ecK, err = Generate(ES256); err != nil {
		t.Fatal(err)
	}
	if set, err = NewSet(rsaK.Public(), ecK.Public()); err != nil {
		t.Fatal(err)
	}
	return
}

func TestSignAndVerifyRoundTripForBothAlgorithms(t *testing.T) {
	t.Parallel()
	r, e, set := keys(t)
	for _, k := range []*Private{r, e} {
		tok, err := k.Sign([]byte(`{"sub":"u1"}`), "")
		if err != nil {
			t.Fatal(err)
		}
		h, p, err := set.Verify(tok, RS256, ES256)
		if err != nil || string(p) != `{"sub":"u1"}` || !strings.Contains(string(h), `"kid":"`+k.KID+`"`) {
			t.Fatalf("%s: %s %s %v", k.Alg, h, p, err)
		}
		if _, _, err := set.Verify(tok, k.Alg); err != nil {
			t.Fatalf("%s pinned alone: %v", k.Alg, err)
		}
	}
	tok, _ := r.Sign([]byte(`{}`), "at+jwt")
	if h, _, err := set.Verify(tok, RS256); err != nil || !strings.Contains(string(h), `"typ":"at+jwt"`) {
		t.Fatalf("typ: %s %v", h, err)
	}
}

func TestAKidIsTheThumbprintOfItsPublicJWK(t *testing.T) {
	t.Parallel()
	r, e, _ := keys(t)
	for _, k := range []*Private{r, e} {
		b, err := k.Public().JWK()
		if err != nil {
			t.Fatal(err)
		}
		pub, err := ParseJWK(b)
		if err != nil || pub.KID != k.KID {
			t.Fatalf("%s: %v", k.Alg, err)
		}
		if got, _ := Thumbprint(k.Alg, pub.key); got != k.KID {
			t.Fatalf("%s: kid %q is not its thumbprint %q", k.Alg, k.KID, got)
		}
	}
}

func TestVerifyRefusesWhatItMustRefuse(t *testing.T) {
	t.Parallel()
	r, e, set := keys(t)
	good, _ := r.Sign([]byte(`{"sub":"u"}`), "")
	p := strings.Split(good, ".")
	enc := func(s string) string { return b64.EncodeToString([]byte(s)) }
	other, _ := Generate(RS256)
	foreign, _ := other.Sign([]byte(`{"sub":"u"}`), "")
	fp := strings.Split(foreign, ".")
	// HS256 with the public key of the OP as the secret: the classic algorithm confusion.
	pubJWK, _ := r.Public().JWK()
	hdr := enc(`{"alg":"HS256","kid":"` + r.KID + `"}`)
	mac := hmac.New(sha256.New, pubJWK)
	mac.Write([]byte(hdr + "." + p[1]))
	hs := hdr + "." + p[1] + "." + b64.EncodeToString(mac.Sum(nil))
	cases := map[string]string{
		"alg none":                    enc(`{"alg":"none","kid":"`+r.KID+`"}`) + "." + p[1] + ".",
		"alg none with a signature":   enc(`{"alg":"none","kid":"`+r.KID+`"}`) + "." + p[1] + "." + p[2],
		"HS256 signed with the key":   hs,
		"RS256 header over an ES key": enc(`{"alg":"RS256","kid":"`+e.KID+`"}`) + "." + p[1] + "." + p[2],
		"kid missing":                 enc(`{"alg":"RS256"}`) + "." + p[1] + "." + p[2],
		"kid unknown":                 enc(`{"alg":"RS256","kid":"nobody"}`) + "." + p[1] + "." + p[2],
		"embedded jwk":                enc(`{"alg":"RS256","kid":"`+r.KID+`","jwk":{"kty":"RSA"}}`) + "." + p[1] + "." + p[2],
		"jku":                         enc(`{"alg":"RS256","kid":"`+r.KID+`","jku":"https://evil"}`) + "." + p[1] + "." + p[2],
		"x5u":                         enc(`{"alg":"RS256","kid":"`+r.KID+`","x5u":"https://evil"}`) + "." + p[1] + "." + p[2],
		"crit":                        enc(`{"alg":"RS256","kid":"`+r.KID+`","crit":["exp"]}`) + "." + p[1] + "." + p[2],
		"truncated":                   good[:len(good)-10],
		"two parts":                   p[0] + "." + p[1],
		"four parts":                  good + ".x",
		"empty":                       "",
		"oversized":                   p[0] + "." + p[1] + "." + strings.Repeat("A", MaxToken),
		"another key's signature":     p[0] + "." + p[1] + "." + fp[2],
		"tampered payload":            p[0] + "." + enc(`{"sub":"admin"}`) + "." + p[2],
		"padding":                     good + "=",
		"line break":                  p[0] + "\n." + p[1] + "." + p[2],
		"header not JSON":             enc(`nope`) + "." + p[1] + "." + p[2],
	}
	for name, tok := range cases {
		if _, _, err := set.Verify(tok, RS256, ES256); err != ErrInvalid {
			t.Errorf("%s: accepted or wrong error: %v", name, err)
		}
	}
	if _, _, err := set.Verify(good, ES256); err != ErrInvalid {
		t.Error("an RS256 token passed a verifier that allows ES256 only")
	}
	if _, _, err := set.Verify(good); err != ErrInvalid {
		t.Error("a verifier that allows nothing accepted a token")
	}
}

func TestASetRefusesADuplicateOrEmptyKid(t *testing.T) {
	t.Parallel()
	r, _, _ := keys(t)
	if _, err := NewSet(r.Public(), r.Public()); err == nil {
		t.Error("a duplicate kid was accepted")
	}
	if _, err := NewSet(Public{Alg: RS256}); err == nil {
		t.Error("an empty kid was accepted")
	}
	one, _ := r.Public().JWK()
	if _, err := ParseJWKS([]byte(`{"keys":[` + string(one) + `,` + string(one) + `]}`)); err == nil {
		t.Error("a JWKS with a duplicate kid was accepted")
	}
	if s, err := ParseJWKS([]byte(`{"keys":[` + string(one) + `]}`)); err != nil || len(s.keys) != 1 {
		t.Errorf("one key: %v", err)
	}
}

func TestParseJWKRefusesWhatIsNotAPublicSigningKey(t *testing.T) {
	t.Parallel()
	r, _, _ := keys(t)
	good, _ := r.Public().JWK()
	var m map[string]any
	_ = json.Unmarshal(good, &m)
	with := func(k string, v any) []byte {
		c := map[string]any{}
		for a, b := range m {
			c[a] = b
		}
		if v == nil {
			delete(c, k)
		} else {
			c[k] = v
		}
		b, _ := json.Marshal(c)
		return b
	}
	for name, b := range map[string][]byte{
		"private d":                     with("d", "AQAB"),
		"private p":                     with("p", "AQAB"),
		"symmetric k":                   with("k", "AQAB"),
		"use enc":                       with("use", "enc"),
		"kid missing":                   with("kid", nil),
		"alg none":                      with("alg", "none"),
		"alg HS256":                     with("alg", "HS256"),
		"short modulus":                 with("n", "AQAB"),
		"even exponent":                 with("e", "AA"),
		"exponent three bytes too long": with("e", "AQAAAAAB"),
		"private D":                     with("D", "AQAB"),
		"member N twice":                with("N", m["n"]),
		"not JSON":                      []byte("x"),
	} {
		if _, err := ParseJWK(b); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := ParseJWK([]byte(`{"kty":"EC","crv":"P-256","alg":"ES256","kid":"k","x":"AQ","y":"AQ"}`)); err == nil {
		t.Error("a short P-256 coordinate was accepted")
	}
	if _, err := ParseJWK([]byte(`{"kty":"EC","crv":"P-256","alg":"ES256","kid":"k","x":"` + strings.Repeat("A", 43) + `","y":"` + strings.Repeat("A", 43) + `"}`)); err == nil {
		t.Error("a point that is not on the curve was accepted")
	}
}

func TestAPrivateKeyRoundTripsOnlyUnderItsOwnKid(t *testing.T) {
	t.Parallel()
	r, e, _ := keys(t)
	for _, k := range []*Private{r, e} {
		der, err := k.Marshal()
		if err != nil {
			t.Fatal(err)
		}
		back, err := ParsePrivate(der, k.Alg, k.KID)
		if err != nil {
			t.Fatal(err)
		}
		set, _ := NewSet(k.Public())
		tok, _ := back.Sign([]byte(`{}`), "")
		if _, _, err := set.Verify(tok, k.Alg); err != nil {
			t.Fatalf("%s: %v", k.Alg, err)
		}
		if _, err := ParsePrivate(der, k.Alg, "another"); err == nil {
			t.Errorf("%s: a key opened under another kid", k.Alg)
		}
	}
	der, _ := r.Marshal()
	if _, err := ParsePrivate(der, ES256, r.KID); err == nil {
		t.Error("an RSA key opened as ES256")
	}
	if _, err := ParsePrivate([]byte("junk"), RS256, "k"); err == nil {
		t.Error("junk opened as a key")
	}
}

func TestJWKSHasNoPrivateMember(t *testing.T) {
	t.Parallel()
	r, e, _ := keys(t)
	b, err := JWKS([]Public{r.Public(), e.Public()})
	if err != nil {
		t.Fatal(err)
	}
	var d struct{ Keys []map[string]any }
	if json.Unmarshal(b, &d) != nil || len(d.Keys) != 2 {
		t.Fatalf("%s", b)
	}
	for _, k := range d.Keys {
		for _, m := range []string{"d", "p", "q", "dp", "dq", "qi", "k", "oth"} {
			if _, ok := k[m]; ok {
				t.Errorf("a private member %s in %v", m, k)
			}
		}
		if k["use"] != "sig" || k["kid"] == "" || k["alg"] == nil {
			t.Errorf("%v", k)
		}
	}
}

// RFC 7518 6.3.1.1 (and RFC 8230 4, for COSE: internal/webauthn's test): n and e are written in the fewest octets that hold them. A modulus or an
// exponent with a leading zero octet is refused, by RSAKey and so by a JWK; the same key written minimally is taken.
func TestAnRSAKeyIsWrittenInTheFewestOctets_Spec_RFC7518_6_3_1_1(t *testing.T) {
	t.Parallel()
	r, _, _ := keys(t)
	pub := r.key.Public().(*rsa.PublicKey)
	n, e := pub.N.Bytes(), big.NewInt(int64(pub.E)).Bytes()
	if _, err := RSAKey(n, e); err != nil {
		t.Fatalf("the minimal key: %v", err)
	}
	for name, ne := range map[string][2][]byte{"n": {append([]byte{0}, n...), e}, "e": {n, append([]byte{0}, e...)}} {
		if _, err := RSAKey(ne[0], ne[1]); err == nil {
			t.Errorf("RSAKey: %s with a leading zero octet was taken", name)
		}
	}
	good, _ := r.Public().JWK()
	var m map[string]any
	_ = json.Unmarshal(good, &m)
	for name, v := range map[string]string{"n": b64.EncodeToString(append([]byte{0}, n...)), "e": "AAEAAQ"} {
		c := map[string]any{}
		for k, x := range m {
			c[k] = x
		}
		c[name] = v
		b, _ := json.Marshal(c)
		if _, err := ParseJWK(b); err == nil {
			t.Errorf("a JWK whose %s has a leading zero octet was taken", name)
		}
	}
}

// A new RSA key has 3072 bits (ASVS V11.2.3); a stored key of 2048 is still read.
func TestNewRSAKeysAre3072Bits_Spec_ASVS_11_2_3(t *testing.T) {
	t.Parallel()
	k, err := Generate(RS256)
	if err != nil {
		t.Fatal(err)
	}
	if n := k.key.Public().(*rsa.PublicKey).N.BitLen(); n != 3072 {
		t.Errorf("%d bits", n)
	}
}
