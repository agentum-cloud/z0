// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import "testing"

// NarrowKind is the lower of two kinds, and unknown when either is no word of the vocabulary: a stray word never survives a narrowing.
func TestNarrowKindIsTheOneOrder(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ k, ceiling, want Kind }{
		{KindPerson, KindAgent, KindAgent}, {KindService, KindPerson, KindService}, {KindAgent, KindAgent, KindAgent},
		{"system", KindPerson, KindUnknown}, {KindPerson, "system", KindUnknown}, {KindAgent, KindUnknown, KindUnknown},
	} {
		if got := NarrowKind(c.k, c.ceiling); got != c.want {
			t.Errorf("NarrowKind(%q, %q) = %q, want %q", c.k, c.ceiling, got, c.want)
		}
	}
}
