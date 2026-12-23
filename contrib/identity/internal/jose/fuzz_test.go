// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package jose

import (
	"bytes"
	"errors"
	"slices"
	"strings"
	"testing"
)

// FuzzVerifyMutated: a token signed by the key of the set verifies; the same token with one byte changed, dropped or repeated verifies only
// if it is still a token of that payload under that key, and every refusal is ErrInvalid with nothing returned.
func FuzzVerifyMutated(f *testing.F) {
	priv, err := Generate(ES256)
	if err != nil {
		f.Fatal(err)
	}
	set, err := NewSet(priv.Public())
	if err != nil {
		f.Fatal(err)
	}
	claims := []byte(`{"sub":"u1","aud":"c1"}`)
	tok, err := priv.Sign(claims, "JWT")
	if err != nil {
		f.Fatal(err)
	}
	if _, p, err := set.Verify(tok, ES256); err != nil || !bytes.Equal(p, claims) {
		f.Fatalf("a signed token does not verify: %v", err)
	}
	// the checks of the header against the caller and the key: a valid signature is not enough
	pub := priv.Public()
	relabeled, err := NewSet(Public{KID: pub.KID, Alg: RS256, key: pub.key}) // a key whose declared algorithm is not the token's
	if err != nil {
		f.Fatal(err)
	}
	if _, _, err := relabeled.Verify(tok, ES256, RS256); !errors.Is(err, ErrInvalid) {
		f.Fatalf("a token of alg ES256 verified under a key declared RS256: %v", err)
	}
	if _, _, err := set.Verify(tok, RS256); !errors.Is(err, ErrInvalid) {
		f.Fatalf("a token of alg ES256 verified though the caller allows only RS256: %v", err)
	}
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
		h, p, err := set.Verify(string(m), ES256)
		if err != nil {
			if !errors.Is(err, ErrInvalid) || h != nil || p != nil {
				t.Fatalf("%q: refusal %v with %q %q", m, err, h, p)
			}
			return
		}
		if !bytes.Equal(p, claims) || !strings.HasPrefix(string(h), "{") {
			t.Fatalf("%q verified with another payload %q", m, p)
		}
	})
}

// FuzzVerifyForged: no string verifies under a key nobody holds the private half of, whatever the header says; every refusal is ErrInvalid.
// The keys have the kid "k" of the seeds, so a seed reaches the algorithm and signature checks.
func FuzzVerifyForged(f *testing.F) {
	var sets []Set
	for _, alg := range []string{ES256, RS256} {
		priv, err := Generate(alg)
		if err != nil {
			f.Fatal(err)
		}
		priv.KID = "k" // the kid of the seeds: a token with another kid is refused before its signature is read
		set, err := NewSet(priv.Public())
		if err != nil {
			f.Fatal(err)
		}
		sets = append(sets, set)
	}
	f.Fuzz(func(t *testing.T, token string) {
		for _, set := range sets {
			if _, _, err := set.Verify(token, ES256, RS256); !errors.Is(err, ErrInvalid) {
				t.Fatalf("%q: %v", token, err)
			}
		}
	})
}

// FuzzParseJWKS: a document that parses holds keys that write to a JWKS that parses to the same kids, algs and thumbprints; one that does
// not is refused with an error, never a partial set.
func FuzzParseJWKS(f *testing.F) {
	f.Fuzz(func(t *testing.T, doc []byte) {
		set, err := ParseJWKS(doc)
		if err != nil {
			if len(set.keys) != 0 {
				t.Fatalf("%q: refused with %d keys", doc, len(set.keys))
			}
			return
		}
		keys := make([]Public, 0, len(set.keys))
		for _, k := range set.keys {
			keys = append(keys, k)
		}
		slices.SortFunc(keys, func(a, b Public) int { return strings.Compare(a.KID, b.KID) })
		out, err := JWKS(keys)
		if err != nil {
			t.Fatalf("%q parsed, but does not write: %v", doc, err)
		}
		back, err := ParseJWKS(out)
		if err != nil || len(back.keys) != len(set.keys) {
			t.Fatalf("%q wrote %s, which parses to %v, %v", doc, out, back.keys, err)
		}
		for _, k := range keys {
			k2, ok := back.keys[k.KID]
			if !ok || k2.Alg != k.Alg {
				t.Fatalf("%q: key %q changed in %s", doc, k.KID, out)
			}
			t1, e1 := Thumbprint(k.Alg, k.key)
			t2, e2 := Thumbprint(k2.Alg, k2.key)
			if e1 != nil || e2 != nil || t1 != t2 {
				t.Fatalf("%q: key %q: thumbprint %q %v then %q %v", doc, k.KID, t1, e1, t2, e2)
			}
		}
	})
}
