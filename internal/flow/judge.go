// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package flow

import (
	"errors"
	"strings"
	"time"

	"github.com/agentum-cloud/z0/internal/condition"
	"github.com/agentum-cloud/z0/internal/model"
)

// The reasons a run is an incident that its steps do not show (FlowSteps `Why`): a `when` that cannot be computed, a value that reads a step
// that did not complete, an `end` that cannot be computed. The call is the step row's own `failed`.
const (
	WhyWhen  = "when"
	WhyValue = "value"
	WhyCall  = "call"
	WhyEnd   = "end"
)

func anyList(x any) []any { l, _ := x.([]any); return l }

// Reading is what a condition and a value of a run read: its input, and the outputs of each step that completed (a step refused with a code
// its `expect` lists keeps that code as its output). A step that is not in Done did not complete: skipped, not yet run, or later in the list.
type Reading struct {
	Input map[string]any
	Done  map[string]map[string]any
}

// outputsOf declares the outputs of a step as the save check does: the field of the answer each name keeps, and the code of an expected refusal.
func (o Ops) outputsOf(s Step) []condition.Field {
	if o.c == nil {
		return nil
	}
	var out []condition.Field
	op, found := o.c.ops[s.Operation]
	for name, from := range s.Outputs {
		switch fields := o.c.fieldsOf(op.resource.Name); {
		case !found:
		case s.Operation == EvaluateID: // the answer of a table is read as it is
			out = append(out, condition.Field{Name: name, Kind: model.Types[model.String].Name})
		default:
			for _, f := range fields {
				if f.Name == from {
					f.Name = name
					out = append(out, f)
				}
			}
		}
	}
	if len(s.Expect) > 0 {
		out = append(out, condition.Field{Name: "code", Kind: model.Types[model.String].Name})
	}
	return out
}

// Slots declares every step and the input of def, and gives the record of each that completed: a condition bound on them reads a step that did
// not complete as undetermined.
func (o Ops) Slots(def any, steps []Step, rd Reading) map[string]condition.Slot {
	slots := map[string]condition.Slot{}
	d, _ := def.(map[string]any)
	t, _ := d["trigger"].(map[string]any)
	if typ, _ := t["type"].(string); o.c != nil && typ != "" {
		slots["input"] = condition.Slot{Fields: o.c.fieldsOf(o.c.events[typ].resource.Name), Rec: rd.Input}
	} else {
		slots["input"] = condition.Slot{Rec: rd.Input}
	}
	for _, s := range steps {
		rec, ran := rd.Done[s.ID]
		slots["steps."+s.ID] = condition.Slot{Fields: o.outputsOf(s), Rec: rec, Skipped: !ran}
	}
	return slots
}

// Judge is the condition n on slots at the instant at, in core's three-valued judge: TRUE, FALSE or undetermined.
func Judge(n *condition.Node, at time.Time, slots map[string]condition.Slot) (model.Tri, error) {
	c, err := n.Bind(condition.Env{At: at, Slots: slots})
	if err != nil {
		return model.TriUnknown, err
	}
	t, ok := model.ConstOf(c)
	if !ok {
		return model.TriUnknown, errors.New("flow: a condition did not come to a value")
	}
	return t, nil
}

// Value is what a value of a step (a parameter, a member of the requestBody) is: a literal as it is, a reference as it reads; ok is false for a
// reference to a step that did not complete, which cannot be sent.
func Value(v any, rd Reading) (value any, ok bool) {
	s, isString := v.(string)
	if !isString || !strings.HasPrefix(s, "$") {
		return v, true
	}
	m := reference.FindStringSubmatch(s)
	if m == nil {
		return nil, false
	}
	if m[1] == "input" {
		return rd.Input[m[3]], true
	}
	rec, ran := rd.Done[m[2]]
	return rec[m[3]], ran
}
