// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package claims

import (
	"testing"

	"golang.org/x/tools/go/analysis/analysistest"
)

// TestClaims: a Verifier called outside verifierCalls, the verifier's caller called outside the admission, a Principal given to the token's
// maker that the admission did not assign (the verifier's own answer, a reassigned one, a literal), a model.Token with Claims built
// outside tokenMakers, Claims set on a Principal outside the admission or on a Token outside tokenMakers (by an assignment or by a call that
// adds to them: maps.Copy, a helper), a method named admit of another type, and a line of a table that matches nothing are reported; the
// admission's own path (admit, stdio, a field set after it, a closure), the engine's parameter, a Token with no Claims, a call that reads or
// removes the claims (maps.Clone, len, json.Marshal, maps.DeleteFunc, delete) and a test file are not.
func TestClaims(t *testing.T) {
	t.Parallel()
	tb := root
	tb.verifierCalls = map[string]string{"auth.go: authConfig.call": "the goroutine", "auth.go: gone": "matches nothing"}
	tb.claimSetters = map[string]string{"allowed.go: withoutLogin": "the engine's strip"}
	a := newAnalyzer(tb)
	if err := a.Flags.Set("module", "m"); err != nil {
		t.Fatal(err)
	}
	analysistest.Run(t, analysistest.TestData(), a, "m")
}
