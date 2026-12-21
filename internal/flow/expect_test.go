// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package flow

import "testing"

// TestKeptReadsTheStoredVerdict (FlowExpect R5, R3): a step that lists {"row": k} is kept from the verdict its match stored when it judged (the mark
// ExpectedKey, with not_allowed and the row) and from nothing else: a row stored with no mark (a refusal the match did not keep: another table's,
// a nested one's, an unlisted row) is never matched again, whatever the step lists, and a kept row reads code not_allowed and the row, which two
// entries tell apart. The control (rematch_stored_row_keeps): matching the stored row again would keep the nested refusal.
func TestKeptReadsTheStoredVerdict(t *testing.T) {
	t.Parallel()
	s := Step{Operation: "pay_refund", ExpectRows: []string{"locked", "frozen"}}
	failed := func(no map[string]any) map[string]any {
		return map[string]any{"status": StepFailed, "outcome": map[string]any{"no": no}}
	}
	for _, c := range []struct {
		name string
		no   map[string]any
		want map[string]any
	}{
		{"kept, before the send", map[string]any{"status": 403, "code": CallNotAllowed, "row": "locked", ExpectedKey: true}, map[string]any{"code": CallNotAllowed, "row": "locked"}},
		{"kept, the other row", map[string]any{"status": 403, "code": CallNotAllowed, "row": "frozen", ExpectedKey: true}, map[string]any{"code": CallNotAllowed, "row": "frozen"}},
		{"stored with no mark (nested, other table)", map[string]any{"status": 403, "code": CallNotAllowed, "row": "locked"}, nil},
		{"the wire's code with the row, no mark", map[string]any{"status": 403, "code": "forbidden", "row": "locked"}, nil},
		{"a mark on a row not listed", map[string]any{"status": 403, "code": CallNotAllowed, "row": "other", ExpectedKey: true}, nil},
		{"a mark with another code", map[string]any{"status": 403, "code": CallReadRefused, "row": "locked", ExpectedKey: true}, nil},
		{"a mark that is not true", map[string]any{"status": 403, "code": CallNotAllowed, "row": "locked", ExpectedKey: "yes"}, nil},
		{"no row", map[string]any{"status": 403, "code": CallNotAllowed, ExpectedKey: true}, nil},
	} {
		out, kept := Kept(s, failed(c.no))
		if kept != (c.want != nil) || c.want != nil && (out["code"] != c.want["code"] || out["row"] != c.want["row"] || len(out) != 2) {
			t.Errorf("%s: %v %v, want %v", c.name, out, kept, c.want)
		}
	}
	// a code entry keeps its code and no row; a row entry of another step's list is not this one's
	if out, kept := Kept(Step{Expect: []string{"unique_conflict"}}, failed(map[string]any{"status": 409, "code": "unique_conflict"})); !kept || out["code"] != "unique_conflict" || out["row"] != nil {
		t.Errorf("a code entry: %v %v", out, kept)
	}
	if out, kept := Kept(Step{Expect: []string{CallNotAllowed}}, failed(map[string]any{"status": 403, "code": CallNotAllowed, "row": "locked", ExpectedKey: true})); kept {
		t.Errorf("a step that lists no row keeps a marked row: %v", out)
	}
	// the control: a re-drive that matched the stored row again (no resource, no mark to read) would keep a refusal the match did not
	rematch := func(s Step, row map[string]any) bool {
		no, _ := row["outcome"].(map[string]any)["no"].(map[string]any)
		r, _ := no["row"].(string)
		for _, k := range s.ExpectRows {
			if k == r {
				return true
			}
		}
		return false
	}
	if nested := failed(map[string]any{"status": 403, "code": CallNotAllowed, "row": "locked"}); !rematch(s, nested) {
		t.Errorf("the control keeps nothing: the test shows no hazard")
	}
}

// TestOutputsOfAStepThatExpects (FlowExpect item 6): a call with expect declares the outputs code and row, a wait with expect code alone, a step
// with none neither.
func TestOutputsOfAStepThatExpects(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name string
		s    Step
		want []string
	}{
		{"a call, a row", Step{Operation: "x", ExpectRows: []string{"locked"}}, []string{"code", "row"}},
		{"a call, a code", Step{Operation: "x", Expect: []string{"unique_conflict"}}, []string{"code", "row"}},
		{"a wait", Step{Wait: &WaitFor{}, Expect: []string{IncidentWaitTimeout}}, []string{"code"}},
		{"no expect", Step{Operation: "x"}, nil},
	} {
		var got []string
		for _, f := range NewOps(nil).outputsOf(c.s) {
			got = append(got, f.Name)
		}
		if len(got) != len(c.want) || len(got) > 0 && (got[0] != c.want[0] || got[len(got)-1] != c.want[len(c.want)-1]) {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}
