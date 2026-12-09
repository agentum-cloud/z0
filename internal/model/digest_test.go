// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"strings"
	"testing"
)

func digestField() Field {
	return Field{Name: "token", Type: String, Digest: true, DigestPrefix: "p_", Secret: true, Unique: true, Optional: true, MaxLength: DigestLen}
}

// Go-must: the status a Digest resource's activate move changes is Strict, so that no PATCH makes a key active with no value; a status
// that is not Strict is refused when the schema is made, with a message that says why. A move of another name on a plain Enum is not asked.
func TestTheStatusOfAnActivateMoveIsStrict(t *testing.T) {
	resource := func(strict bool, move string) Resource {
		return Resource{Name: "key", Plural: "keys",
			Fields: []Field{{Name: "name", Type: String}, {Name: "status", Type: String, Enum: []string{"pending", "active"}, Default: "pending", Strict: strict}, digestField()},
			Moves:  []Move{{Name: move, Field: "status", To: "active", From: []string{"pending"}}}}
	}
	if err := ValidateAll(Link([]Resource{resource(true, ActivateMove)})); err != nil {
		t.Fatalf("a Strict status with the activate move is refused: %v", err)
	}
	err := ValidateAll(Link([]Resource{resource(false, ActivateMove)}))
	if err == nil || !strings.Contains(err.Error(), "Strict") || !strings.Contains(err.Error(), `"status"`) {
		t.Errorf("a status that is not Strict: %v, want a refusal that says the field must be Strict", err)
	}
	if err := ValidateAll(Link([]Resource{resource(false, "approve")})); err != nil {
		t.Errorf("another move on a status that is not Strict is refused: %v", err)
	}
	plain := resource(false, ActivateMove)
	plain.Fields = plain.Fields[:2] // no Digest field: the name carries no rule
	if err := ValidateAll(Link([]Resource{plain})); err != nil {
		t.Errorf("a move named activate on a resource with no Digest field is refused: %v", err)
	}
}

// Go-must: the activate move of a Digest resource is the one way to its To, and a record starts where it can be activated: a second edge
// into the To, a Default that is the To, a MoveAny of the field and a From without the Default are each refused when the schema is made.
func TestTheActivateMoveOfADigestResourceIsTheOneWayToItsTo(t *testing.T) {
	resource := func(def string, moves ...Move) Resource {
		return Resource{Name: "key", Plural: "keys",
			Fields: []Field{{Name: "name", Type: String}, {Name: "status", Type: String, Enum: []string{"pending", "active", "held"}, Default: def, Strict: true}, digestField()},
			Moves:  moves}
	}
	activate := Move{Name: ActivateMove, Field: "status", To: "active", From: []string{"pending"}}
	if err := ValidateAll(Link([]Resource{resource("pending", activate, Move{Name: "hold", Field: "status", To: "held", From: []string{"pending"}})})); err != nil {
		t.Fatalf("an activate with another move to another value is refused: %v", err)
	}
	for name, r := range map[string]Resource{
		"another edge into the To": resource("pending", activate, Move{Name: "hold", Field: "status", To: "held", From: []string{"pending"}},
			Move{Name: "release", Field: "status", To: "active", From: []string{"held"}}),
		"a MoveAny of the field":        resource("pending", activate, Move{Name: "set", Field: "status", Any: true}),
		"a Default that is the To":      resource("active", Move{Name: ActivateMove, Field: "status", To: "active", From: []string{"pending"}}),
		"an activate that is a MoveAny": resource("pending", Move{Name: ActivateMove, Field: "status", Any: true}),
		"a From without the Default":    resource("pending", Move{Name: ActivateMove, Field: "status", To: "active", From: []string{"held"}}),
	} {
		err := ValidateAll(Link([]Resource{r}))
		if err == nil || !strings.Contains(err.Error(), `action "activate"`) {
			t.Errorf("%s: %v, want a refusal that names the move", name, err)
		}
	}
}

// Go-must: the stored form is a unique index on the field's own column, and the declarations that would show or change the value are refused.
func TestADigestFieldIsDeclared(t *testing.T) {
	ok := Resource{Name: "key", Plural: "keys", Fields: []Field{{Name: "name", Type: String}, digestField(), {Name: "hint", Type: String, Hint: "token", Optional: true, MaxLength: 6}}}
	if err := ValidateAll(Link([]Resource{ok})); err != nil {
		t.Fatalf("a Digest field with its hint is refused: %v", err)
	}
	if ix := ok.UniqueIndexes(); len(ix) != 1 {
		t.Errorf("%d unique indexes, want one for the Digest field: %v", len(ix), ix)
	}
	for name, mut := range map[string]func(f *Field){
		"Filter": func(f *Field) { f.Filter = true }, "Sort": func(f *Field) { f.Sort = true }, "Default": func(f *Field) { f.Default = "x" },
		"Enum": func(f *Field) { f.Enum = []string{"a"} }, "Immutable": func(f *Field) { f.Immutable = true },
		"Generated": func(f *Field) { f.Generated = true }, "HookSet": func(f *Field) { f.HookSet = true },
		"a type other than String": func(f *Field) { f.Type = Text },
		"a prefix with a dash":     func(f *Field) { f.DigestPrefix = "p-" },
		"a prefix of 17":           func(f *Field) { f.DigestPrefix = strings.Repeat("a", 17) },
		"not Secret":               func(f *Field) { f.Secret = false },
		"MaxLen other than 64":     func(f *Field) { f.MaxLength = 63 },
	} {
		d := digestField()
		mut(&d)
		r := Resource{Name: "key", Plural: "keys", Fields: []Field{{Name: "name", Type: String}, d}}
		if ValidateAll(Link([]Resource{r})) == nil {
			t.Errorf("a Digest field with %s is accepted", name)
		}
	}
	// the hint has a fixed bound (1 to MaxHint characters); 17 and 0 are refused, 16 and 1 are not.
	for n, want := range map[int]bool{0: false, 1: true, 16: true, 17: false} {
		h := ok
		h.Fields = append([]Field{}, ok.Fields[:2]...)
		h.Fields = append(h.Fields, Field{Name: "hint", Type: String, Hint: "token", Optional: true, MaxLength: n})
		if got := ValidateAll(Link([]Resource{h})) == nil; got != want {
			t.Errorf("a hint of MaxLen %d: accepted %v, want %v", n, got, want)
		}
	}
	second := ok
	second.Fields = append(append([]Field{}, ok.Fields...), Field{Name: "other", Type: String, Digest: true, DigestPrefix: "q_", Secret: true, Unique: true, Optional: true, MaxLength: DigestLen})
	if ValidateAll(Link([]Resource{second})) == nil {
		t.Error("a second Digest field is accepted")
	}
	tuple := ok
	tuple.Uniques = []Unique{{Names: []string{"name", "token"}}}
	if ValidateAll(Link([]Resource{tuple})) == nil {
		t.Error("a Digest field in a Unique tuple is accepted")
	}
	loose := ok
	loose.Fields = append(append([]Field{}, ok.Fields...), Field{Name: "h2", Type: String, Hint: "name", Optional: true, MaxLength: 6})
	if ValidateAll(Link([]Resource{loose})) == nil {
		t.Error("a hint of a field that is no Digest is accepted")
	}
	if c, _ := Violation(digestField(), strings.Repeat("a", 65)); c == "" {
		t.Error("the stored digest is not bounded to 64 characters")
	}
}
