// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"testing"

	"github.com/agentum-cloud/z0"
)

// The kind of a token, a consent and a grant is core's one order (z0.NarrowKind): a session kind that is no word of the vocabulary narrows
// to unknown under any ceiling, never to itself (the module's own meet returned it), and the lower of two known kinds wins.
func TestAnUnknownSessionKindNarrowsToUnknown(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ kind, ceiling, want z0.Kind }{
		{"system", z0.KindPerson, z0.KindUnknown},
		{"system", z0.KindService, z0.KindUnknown},
		{z0.KindPerson, z0.KindAgent, z0.KindAgent},
		{z0.KindService, z0.KindPerson, z0.KindService},
		{z0.KindAgent, z0.KindUnknown, z0.KindUnknown},
	} {
		if got := z0.NarrowKind(c.kind, c.ceiling); got != c.want {
			t.Errorf("NarrowKind(%q, %q) = %q, want %q", c.kind, c.ceiling, got, c.want)
		}
	}
}
