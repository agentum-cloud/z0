// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"encoding/json"
	"strings"
	"testing"
)

// counter has a Strict Int, Bool and edge that no action sets (recount's Input holds them) and a Strict status that close sets.
func counter() Resource {
	return Resource{Name: "counter", Plural: "counters", Fields: []Field{
		{Name: "status", Type: String, Enum: []string{"open", "closed"}, Default: "open", Strict: true},
		{Name: "count", Type: Int, Default: 0, Strict: true},
		{Name: "locked", Type: Bool, Default: false, Strict: true},
		{Name: "level", Type: Int, Optional: true, Strict: true},
		{Name: "owner_id", Type: Ref, Target: "keeper", Optional: true, Strict: true},
	}, Actions: []Action{
		{Name: "close", Field: "status", To: "closed", From: []string{"open"}},
		{Name: "recount", Input: []string{"count", "locked", "level", "owner_id"}},
	}}
}

// Law: Actions.strict_any_born (the Go-must of review M-1): a create holds each Strict field at its start by the field's type, never by a
// string cast that reads every Int and Bool as "".
func TestStrictFaultHoldsACreateAtTheStartByTheFieldsType(t *testing.T) {
	t.Parallel()
	r := counter()
	start := func() map[string]any {
		return map[string]any{"status": "open", "count": json.Number("0"), "locked": false}
	}
	if f, why := r.StrictFault(nil, start(), nil); f != "" {
		t.Errorf("a create at the start: %s %s", f, why)
	}
	for name, v := range map[string]any{"count": json.Number("5"), "locked": true, "level": json.Number("0"), "owner_id": "9b2f1c3e-0d4a-4f5e-8a6b-7c8d9e0f1a2b"} {
		rec := start()
		rec[name] = v
		if f, _ := r.StrictFault(nil, rec, nil); f != name {
			t.Errorf("a create with %s %v: the fault is on %q", name, v, f)
		}
	}
	// after a create the fields no action sets are checkImmutable's: StrictFault judges the edges of status alone
	old, rec := start(), start()
	rec["count"], rec["status"] = json.Number("5"), "closed"
	if f, why := r.StrictFault(old, rec, nil); f != "" {
		t.Errorf("a write that closes: %s %s", f, why)
	}
	rec["status"] = "nowhere"
	if f, _ := r.StrictFault(old, rec, nil); f != "status" {
		t.Errorf("status to a value no action leads to: the fault is on %q", f)
	}
	for _, f := range r.Fields {
		if r.StrictIn(f) != (f.Name != "status") {
			t.Errorf("StrictIn(%s) = %v", f.Name, r.StrictIn(f))
		}
	}
}

// The declaration of a Strict field: any type, refused when it is Immutable, Generated, HookSet, Secret, a Digest or a hint, has no start
// value, or no action changes it; a field an action sets keeps the Enum refusals.
func TestAStrictFieldOfAnyTypeIsDeclaredWithAStartAndAnAction(t *testing.T) {
	t.Parallel()
	if err := counter().Validate(); err != nil {
		t.Fatalf("the good declaration: %v", err)
	}
	given := "a Strict field cannot be Immutable, Generated, HookSet, a Digest or a hint"
	for _, c := range []struct {
		name, want string
		mutate     func(*Resource)
	}{
		{"Immutable", given, func(r *Resource) { r.Fields[1].Immutable = true }},
		{"Generated", given, func(r *Resource) { r.Fields[3].Generated = true }},
		{"HookSet", given, func(r *Resource) { r.Fields[2].HookSet = true }},
		{"Digest", given, func(r *Resource) {
			r.Fields = append(r.Fields, Field{Name: "key", Type: String, Digest: true, DigestPrefix: "k_", Secret: true, Unique: true, Optional: true, MaxLength: DigestLen, Strict: true})
		}},
		{"hint", given, func(r *Resource) {
			r.Fields = append(r.Fields, Field{Name: "hint", Type: String, Optional: true, MaxLength: 4, Hint: "key", Strict: true})
		}},
		{"Secret", "cannot be Secret", func(r *Resource) {
			r.Fields = append(r.Fields, Field{Name: "pin", Type: String, Optional: true, Secret: true, Strict: true})
			r.Actions[1].Input = append(r.Actions[1].Input, "pin")
		}},
		{"no start", "needs a Default or Optional()", func(r *Resource) { r.Fields[1].Default = nil }},
		{"a required edge", "needs a Default or Optional()", func(r *Resource) { r.Fields[4].Optional = false }}, // an edge has no Default: To(...).Strict() needs Optional()
		{"no Input holds it", "no action changes it", func(r *Resource) { r.Actions[1].Input = []string{"count", "locked", "owner_id"} }},
		{"set, no Default", "an action sets it: it needs a Default", func(r *Resource) { r.Fields[0].Default, r.Fields[0].Optional = nil, true }},
		{"set, Optional", "it cannot be Optional", func(r *Resource) { r.Fields[0].Optional = true }},
		{"set, no Enum", "is no Enum field", func(r *Resource) {
			r.Actions = append(r.Actions, Action{Name: "zero", Field: "count", To: "0", From: []string{"1"}})
			r.Actions[1].Input = []string{"locked", "level", "owner_id"}
		}},
	} {
		r := counter()
		c.mutate(&r)
		if err := r.Validate(); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: want an error with %q, got %v", c.name, c.want, err)
		}
	}
}

// MaskWrite.changed (Go-must 6): a field named holds (the caller's mask hides it) is changed when the write names it, never by its values: a
// value sent again is a change, a value the write moves without naming it is none; a field named does not hold is judged by its values.
func TestEditsCountAHiddenFieldByProvenance(t *testing.T) {
	t.Parallel()
	r := Resource{Name: "doc", Fields: []Field{{Name: "a", Type: String}, {Name: "b", Type: String}, {Name: "c", Type: String}}}
	old := map[string]any{"a": "x", "b": "x", "c": "x"}
	rec := map[string]any{"a": "x", "b": "y", "c": "y"}
	if got := r.Edits(Action{}, old, rec, nil); strings.Join(got, ",") != "b,c" {
		t.Errorf("by value: %v", got)
	}
	if got := r.Edits(Action{}, old, rec, map[string]bool{"a": true, "b": false}); strings.Join(got, ",") != "a,c" {
		t.Errorf("a named again and b moved unnamed, both hidden: %v, want a,c", got)
	}
}
