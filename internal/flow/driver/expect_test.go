// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package driver

import (
	"errors"
	"testing"

	fl "github.com/agentum-cloud/z0/internal/flow"
	"github.com/agentum-cloud/z0/internal/model"
)

// TestRowOfKeepsOnlyTheStepsOwnRow (FlowExpect rules 1 and 2, R4): the match keeps a refusal of the step's own call's top-level judgement, of the
// step's target, not_allowed by a row it lists, and stores the row of such a refusal it does not list; it keeps and stores nothing of any other: a
// nested one (no Top: a Hook's queued write, the target's own table included), another table's naming the key, the default, undetermined, a
// step-up, a scope, a rule's error, and none handed over. The control (deep_match_branches): a match that ignored Top would keep the nested one.
func TestRowOfKeepsOnlyTheStepsOwnRow(t *testing.T) {
	t.Parallel()
	s := fl.Step{Operation: "pay_refund", ExpectRows: []string{"locked"}}
	ref := func(f func(*model.Refusal)) *model.Refusal {
		r := &model.Refusal{Resource: "refund", Top: true, Why: &model.Why{Table: "refund", Row: "locked", Code: model.CodeRefused}}
		f(r)
		return r
	}
	same := func(*model.Refusal) {}
	for _, c := range []struct {
		name string
		ref  *model.Refusal
		want map[string]any
	}{
		{"the step's own, listed", ref(same), map[string]any{"row": "locked", fl.ExpectedKey: true}},
		{"the step's own, another row", ref(func(r *model.Refusal) { r.Why.Row = "frozen" }), map[string]any{"row": "frozen"}},
		{"nested, the same table and row", ref(func(r *model.Refusal) { r.Top = false }), nil},
		{"another table, the same key", ref(func(r *model.Refusal) { r.Resource = "payout" }), nil},
		{"the default", ref(func(r *model.Refusal) { r.Why.Row = model.RowDefault; r.Why.Undecided = true }), nil},
		{"a row keyed default that refused", ref(func(r *model.Refusal) { r.Why.Row = model.RowDefault }), nil},
		{"undetermined by the listed row", ref(func(r *model.Refusal) { r.Why.Code = model.CodeUndetermined; r.Why.Undecided = true }), nil},
		{"a step-up by the listed row", ref(func(r *model.Refusal) { r.Why.StepUp = true }), nil},
		{"a scope", ref(func(r *model.Refusal) { r.Scopes = []string{"refunds:pay"} }), nil},
		{"a rule's error", ref(func(r *model.Refusal) { r.Cause = errors.New("x") }), nil},
		{"no why", ref(func(r *model.Refusal) { r.Why = nil }), nil},
		{"none handed over", nil, nil},
	} {
		got := rowOf(s, "refund", c.ref)
		if len(got) != len(c.want) || got["row"] != c.want["row"] || got[fl.ExpectedKey] != c.want[fl.ExpectedKey] {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
	if got := rowOf(fl.Step{Operation: "pay_refund"}, "refund", ref(same)); got[fl.ExpectedKey] != nil || got["row"] != "locked" {
		t.Errorf("a step with no expect keeps %v", got)
	}
	// the control: without the mark the nested refusal is the same answer as the step's own
	deep := ref(func(r *model.Refusal) { r.Top = false })
	if deep.Resource != "refund" || deep.Why.Row != "locked" || deep.Why.Code != model.CodeRefused {
		t.Errorf("the control shows no hazard")
	}
}
