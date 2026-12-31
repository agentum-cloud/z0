// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package condition

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
)

// A flow's $steps.<id>.<output> is read on the field side of an atom as $input.x is: a step that completed gives its value, one that did not is
// undetermined, and an undeclared step or output is unknown_path.
func TestStepsOutputOnTheFieldSide(t *testing.T) {
	t.Parallel()
	n, err := ParseNode([]byte(`{"field":"$steps.check.effect","eq":"deny"}`))
	if err != nil {
		t.Fatal(err)
	}
	str := Field{Name: "effect", Kind: model.Types[model.String].Name}
	decl := map[string][]Field{"steps.check": {str}}
	if err := n.Check(decl); err != nil {
		t.Fatalf("check: %v", err)
	}
	if err := n.Check(map[string][]Field{}); err == nil {
		t.Error("an undeclared step passes the check")
	}
	if err := n.Check(map[string][]Field{"steps.check": {{Name: "other", Kind: str.Kind}}}); err == nil {
		t.Error("an undeclared output passes the check")
	}
	at := time.Now()
	for name, c := range map[string]struct {
		slot Slot
		want model.Tri
	}{
		"completed, equal":     {Slot{Fields: decl["steps.check"], Rec: map[string]any{"effect": "deny"}}, model.TriTrue},
		"completed, other":     {Slot{Fields: decl["steps.check"], Rec: map[string]any{"effect": "allow"}}, model.TriFalse},
		"completed, no output": {Slot{Fields: decl["steps.check"], Rec: map[string]any{}}, model.TriUnknown},
		"did not complete":     {Slot{Fields: decl["steps.check"], Skipped: true}, model.TriUnknown},
	} {
		cond, err := n.Bind(Env{At: at, Slots: map[string]Slot{"steps.check": c.slot}})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got, ok := model.ConstOf(cond); !ok || got != c.want {
			t.Errorf("%s: %v %v, want %v", name, got, ok, c.want)
		}
	}
}

func TestSkippedIsNotAnEmptyField(t *testing.T) {
	t.Parallel()
	for _, slot := range []string{"steps.check", "old", "new"} {
		for _, op := range []string{"eq", "ne"} {
			n, err := ParseNode([]byte(`{"field":"$` + slot + `.effect","` + op + `":null}`))
			if err != nil {
				t.Fatal(err)
			}
			for _, skip := range []bool{false, true} {
				c, err := n.Bind(Env{At: time.Now(), Slots: map[string]Slot{slot: {Fields: []Field{{Name: "effect", Kind: "string"}}, Skipped: skip}}})
				want := tri(op == "eq")
				if skip {
					want = model.TriUnknown
				}
				if got, ok := model.ConstOf(c); err != nil || !ok || got != want {
					t.Errorf("%s %s skipped %t: %v %v", slot, op, skip, got, err)
				}
			}
		}
	}
}

func TestSchemaOfEveryCall(t *testing.T) {
	t.Parallel()
	var doc struct {
		Value struct {
			Forms []struct {
				Names      struct{ Enum []string } `json:"propertyNames"`
				Args       json.RawMessage         `json:"additionalProperties"`
				Properties map[string]any
			} `json:"oneOf"`
		} `json:"z0_value"`
	}
	if err := json.Unmarshal(Schema, &doc); err != nil {
		t.Fatal(err)
	}
	seen := map[string]int{}
	for _, form := range doc.Value.Forms {
		if form.Properties["flow"] != nil {
			seen["flow"] = 1
		}
		for _, name := range form.Names.Enum {
			var args struct{ MinItems, MaxItems int }
			if json.Unmarshal(form.Args, &args) == nil && args.MinItems == args.MaxItems {
				seen[name] = args.MinItems
			}
		}
	}
	if seen["flow"] != 1 {
		t.Error("flow reference")
	}
	names := []string{FnDate, FnFold}
	for _, fn := range model.Functions() {
		names = append(names, string(fn))
	}
	for _, name := range names {
		in, _, _ := sig(name)
		raw, _ := json.Marshal(map[string]any{name: make([]int, len(in))})
		if _, err := ParseValue(raw); err != nil || seen[name] != len(in) {
			t.Error(name, err, seen)
		}
	}
}
