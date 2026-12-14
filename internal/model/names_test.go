// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import "testing"

// docs/stability.md lists, in one place, the names a type, a plural, a field or an edge cannot have. Each is refused at declaration, so
// a future z0 name of the same shape never meets an app that already uses it.
func TestTheNamesATypeCannotHave(t *testing.T) {
	t.Parallel()
	str := func(n string) Field { return Field{Name: n, Type: String, MaxLength: 10} }
	thing := func(plural string, fs ...Field) []Resource {
		return []Resource{{Name: "thing", Plural: plural, Fields: append([]Field{str("n")}, fs...)}}
	}
	if err := ValidateAll(thing("things")); err != nil {
		t.Fatalf("the control resource is refused: %v", err)
	}
	for _, plural := range []string{"batch", "mcp", "healthz", "z0_things"} {
		if ValidateAll(thing(plural)) == nil {
			t.Errorf("the plural %q is accepted", plural)
		}
	}
	for _, field := range []string{"id", "version", "created_at", "updated_at", "created_by", "updated_by", "deleted_at", "deleted_by", "z0_note", "_x", "N"} {
		if ValidateAll(thing("things", str(field))) == nil {
			t.Errorf("the field %q is accepted", field)
		}
	}
	for _, link := range []string{"self", "collection"} { // every record has these links, so an edge or a link back cannot
		rs := append(thing("things"), Resource{Name: "owner", Plural: "owners", Fields: []Field{{Name: "thing_id", Type: Ref, Target: "thing", Inverse: link}}})
		if ValidateAll(rs) == nil {
			t.Errorf("the link back %q is accepted", link)
		}
	}
}
