// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"regexp"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

// The scope-token of RFC 6749 section 3.3 is written once (rg3c-12): ValidScope, the pattern of a list of scopes, a schema's Scopes() and the
// scopes of an InsufficientScope refusal all agree on every one of these.
func TestValidScopeIsTheOneScopeToken(t *testing.T) {
	t.Parallel()
	list := regexp.MustCompile("^" + ScopeListPattern + "$")
	for s, want := range map[string]bool{
		"notes:read": true, "a": true, "routes:userinfo": true, "!": true, "~": true, "a#b": true, strings.Repeat("a", 255): true,
		"": false, " ": false, "a b": false, `a"b`: false, `a\b`: false, "a\tb": false, "a\x7f": false, "é": false, "a\x00": false, strings.Repeat("a", 256): false,
	} {
		if got := ValidScope(s); got != want {
			t.Errorf("ValidScope(%q) = %v, want %v", s, got, want)
		}
		if len(s) <= 255 && s != "" && strings.TrimSpace(s) == s && !strings.ContainsAny(s, " ") { // one member of a list is a token exactly when the list pattern takes it
			if got := list.MatchString(s); got != want {
				t.Errorf("ScopeListPattern on %q = %v, want %v", s, got, want)
			}
		}
		if got := model.ScopesOf(InsufficientScope(s)) != nil; got != want {
			t.Errorf("a refusal that names %q is a challenge: %v, want %v", s, got, want)
		}
	}
	for s, want := range map[string]bool{"a b": true, "a  b": false, " a": false, "a ": false, "": false, "a b\tc": false} {
		if got := list.MatchString(s); got != want {
			t.Errorf("ScopeListPattern on the list %q = %v, want %v", s, got, want)
		}
	}
}
