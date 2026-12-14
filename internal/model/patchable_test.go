// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import "testing"

// A patch body may name a field unless the database, the module or z0 gives it its value, it never changes, or only a move changes it.
func TestFieldPatchable(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		f    Field
		want bool
	}{
		{Field{Name: "a"}, true},
		{Field{Name: "a", Secret: true}, true},
		{Field{Name: "a", Generated: true}, false},
		{Field{Name: "a", HookSet: true}, false},
		{Field{Name: "a", Immutable: true}, false},
		{Field{Name: "a", Digest: true}, false},
		{Field{Name: "a", Hint: "token"}, false},
		{Field{Name: "a", Strict: true}, false},
	} {
		if got := c.f.Patchable(); got != c.want {
			t.Errorf("%+v: Patchable %v, want %v", c.f, got, c.want)
		}
	}
}
