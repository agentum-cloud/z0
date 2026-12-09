// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package decision

import (
	"context"
	"testing"

	"github.com/agentum-cloud/z0/internal/condition"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/versionlife"
)

// The draft contract types a $actor and $request slot as the judge does: from the one list of the facts.
func TestSlotKindsAreTheFactsOwn(t *testing.T) {
	e := &Evaluator{res: model.Resource{Name: "value table"}}
	env := FactsOf(e.req, e.cr).env(e.res)
	for _, slot := range []string{"actor", "request"} {
		for _, f := range env.Slots[slot].Fields {
			if got := e.kindOf(condition.Value{Kind: condition.Ref, Slot: slot, Field: f.Name}, nil); got != f.Kind {
				t.Errorf("$%s.%s: %s, the judge has %s", slot, f.Name, got, f.Kind)
			}
		}
	}
}

// 15.7 S07: a step of an activation is known by the move it is written under, the Outer of its request, not by the name of the
// resource it writes: a step on a resource not named decision is judged as the activation was, by the version in force before it.
func TestAnActivationStepIsKeyedOnItsOuter(t *testing.T) {
	activate := &model.Request{Resource: ResVersion, Move: "activate", Old: map[string]any{"id": "v2", "decision_id": "d1"}}
	step := model.Request{Resource: "ledger", Op: model.OpPatch, Old: map[string]any{"id": "x"}, New: map[string]any{"id": "x", "n": 1}, Outer: activate}
	d, err := New(nil, Core{}, Options{}).Rules("ledger")(context.Background(), nil, step)
	if allowed, _ := model.ScopeOf(d); err != nil || !allowed {
		t.Errorf("a step of an activation on ledger: %v %v, want the allow of the move", d, err)
	}
	for _, o := range []*model.Request{nil, {Resource: ResVersion, Move: "discard"}, {Resource: ResVersion, Move: "activate", Outer: activate}} {
		if step.Outer = o; versionlife.ActivationStep(step) {
			t.Errorf("under %+v the write is a step of an activation", o)
		}
	}
}
