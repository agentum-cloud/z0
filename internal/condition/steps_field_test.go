// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package condition

import (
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
