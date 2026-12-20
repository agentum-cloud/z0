// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"fmt"
	"strings"
	"testing"
)

// 18.27a G2: an action whose Input is a field no body writes (Generated, HookSet, a Digest, a hint), or whose own field is a HookSet one, can
// never run (every route answers 400 generated), so the declaration is refused.
func TestAMoveOfAFieldNoBodyWritesIsRefused(t *testing.T) {
	t.Parallel()
	state := Field{Name: "s", Type: String, MaxLength: 5, Enum: []string{"a", "b"}, Default: "a"}
	for name, c := range map[string]struct {
		fields []Field
		move   Action
		want   string // "" for a declaration that is legal
	}{
		"a plain Input":   {[]Field{state, {Name: "x", Type: String, Optional: true}}, Action{Name: "go", Input: []string{"x"}}, ""},
		"a Generated one": {[]Field{state, {Name: "x", Type: String, Optional: true, Generated: true}}, Action{Name: "go", Input: []string{"x"}}, "Input"},
		"a HookSet one":   {[]Field{state, {Name: "x", Type: String, Optional: true, HookSet: true}}, Action{Name: "go", Input: []string{"x"}}, "Input"},
		"a Digest one":    {[]Field{state, {Name: "x", Type: String, Digest: true}}, Action{Name: "go", Input: []string{"x"}}, "Input"},
		"a hint one":      {[]Field{state, {Name: "x", Type: String, Hint: "y", Optional: true}}, Action{Name: "go", Input: []string{"x"}}, "Input"},
		"a HookSet field": {[]Field{{Name: "s", Type: String, MaxLength: 5, Enum: []string{"a", "b"}, Optional: true, HookSet: true}}, Action{Name: "go", Field: "s", To: "b", From: []string{"a"}}, "Generated"},
		"a plain field":   {[]Field{state}, Action{Name: "go", Field: "s", To: "b", From: []string{"a"}}, ""},
	} {
		r := Resource{Name: "doc", Fields: c.fields, Actions: []Action{c.move}}
		ps := fmt.Sprint(r.checkActions())
		if (c.want == "") != (ps == "[]") || !strings.Contains(ps, c.want) {
			t.Errorf("%s: faults %s, want %q", name, ps, c.want)
		}
	}
}

// An action with no Field (18.2a) is a legal declaration, Offered on every record and never derived: Derive names it only when the route
// does, and refuses it with another action. On a Digest resource the activate must say its field: the key's value comes with it.
func TestAMoveWithNoFieldIsLegalAndNamedOnly(t *testing.T) {
	t.Parallel()
	r := Resource{Name: "doc", Fields: []Field{
		{Name: "s", Type: String, MaxLength: 5, Enum: []string{"a", "b"}, Default: "a"},
		{Name: "ref", Type: String, MaxLength: 5, Optional: true, Immutable: true},
	}, Actions: []Action{{Name: "go", Field: "s", To: "b", From: []string{"a"}}, {Name: "rebase", Input: []string{"ref"}}}}
	if ps := r.checkActions(); len(ps) != 0 {
		t.Fatalf("faults: %v", ps)
	}
	m, _ := r.ActionByName("rebase")
	if !m.Offered(map[string]any{"s": "b"}) || m.Makes(nil, nil) {
		t.Error("an action with no field is not offered, or makes an edge")
	}
	old, rebased := map[string]any{"s": "a", "ref": "x"}, map[string]any{"s": "a", "ref": "y"}
	if name, err := r.Derive(old, rebased, "rebase"); name != "rebase" || err != nil {
		t.Errorf("the route rebase: %q %v", name, err)
	}
	if name, err := r.Derive(old, rebased, ""); name != "" || err != nil {
		t.Errorf("a PATCH of the same values: %q %v, want no action", name, err)
	}
	if name, err := r.Derive(old, map[string]any{"s": "b"}, "rebase"); name != "rebase" || err == nil {
		t.Errorf("the route rebase whose write makes go: %q %v, want rebase and a fault", name, err)
	}
	r.Fields = append(r.Fields, Field{Name: "token", Type: String, MaxLength: 64, Digest: true})
	r.Actions = append(r.Actions, Action{Name: ActivateAction})
	if ps := r.checkActions(); !strings.Contains(fmt.Sprint(ps), "must say the field it sets") {
		t.Errorf("a Digest activate with no field: %v", ps)
	}
}
