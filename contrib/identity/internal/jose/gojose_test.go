// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package jose

import (
	"encoding/json"
	"errors"
	"os"
	"testing"
)

// Interop: a token of every algorithm made by another library (testdata/gojose.json says which and how) verifies under its key set,
// and does not with one bit of the signature flipped.
func TestForeignVerifiesTheTokensOfAnotherLibrary(t *testing.T) {
	t.Parallel()
	b, err := os.ReadFile("testdata/gojose.json")
	if err != nil {
		t.Fatal(err)
	}
	var d struct {
		JWKS   json.RawMessage   `json:"jwks"`
		Tokens map[string]string `json:"tokens"`
	}
	if err := json.Unmarshal(b, &d); err != nil || len(d.Tokens) != 10 {
		t.Fatalf("%d tokens: %v", len(d.Tokens), err)
	}
	for alg, token := range d.Tokens {
		allowed := []string{alg}
		keys, err := ParseForeignJWKS(d.JWKS, allowed)
		if err != nil {
			t.Fatalf("%s: %v", alg, err)
		}
		if _, _, err := keys.Verify(token, allowed); err != nil {
			t.Errorf("%s: %v", alg, err)
		}
		tampered := []byte(token)
		i := len(tampered) - 10 // inside the signature, away from the unused bits of the last character
		if tampered[i] == 'A' {
			tampered[i] = 'B'
		} else {
			tampered[i] = 'A'
		}
		if _, _, err := keys.Verify(string(tampered), allowed); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: a tampered token: %v", alg, err)
		}
	}
}
