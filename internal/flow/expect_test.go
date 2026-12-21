// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package flow

import (
	"maps"
	"testing"
	"time"
)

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

// TestAnOkAnswerReadsNoCodeOrRow (FlowExpect `lift`: an ok answer's code and row are empty): a step that expects reads code and row from a
// refusal only, whatever the step kind; an evaluate's answering row and a field of the answer named code stay in the stored row, unread.
func TestAnOkAnswerReadsNoCodeOrRow(t *testing.T) {
	t.Parallel()
	completed := func(ok map[string]any) map[string]any {
		return map[string]any{"status": StepCompleted, "outcome": map[string]any{"ok": ok}}
	}
	for _, c := range []struct {
		name string
		s    Step
		ok   map[string]any
	}{
		{"an evaluate, a row entry", Step{Operation: EvaluateID, ExpectRows: []string{"short"}}, map[string]any{"effect": "deny", "row": "short", "version_id": "v"}},
		{"an evaluate, a code entry", Step{Operation: EvaluateID, Expect: []string{"precondition_failed"}}, map[string]any{"effect": "deny", "row": "short", "version_id": "v"}},
		{"a call", Step{Operation: "x", ExpectRows: []string{"locked"}}, map[string]any{"code": "locked", "row": "locked", "id": "r"}},
		{"a wait", Step{Wait: &WaitFor{}, Expect: []string{IncidentWaitTimeout}}, map[string]any{"outcome": WaitMatched, "code": IncidentWaitTimeout}},
	} {
		stored := maps.Clone(c.ok)
		want := maps.Clone(c.ok)
		delete(want, "code")
		delete(want, "row")
		if out, kept := Kept(c.s, completed(c.ok)); !kept || !maps.Equal(out, want) || !maps.Equal(c.ok, stored) {
			t.Errorf("%s: %v %v, want %v; stored %v", c.name, out, kept, want, c.ok)
		}
	}
	// a step with no expect reads its answer as it is: no code or row is declared for it
	if out, _ := Kept(Step{Operation: EvaluateID}, completed(map[string]any{"effect": "deny", "row": "short"})); out["row"] != "short" {
		t.Errorf("no expect: %v", out)
	}
}

// TestTheSaveOfARowEntry (FlowExpect.saved_no_bare, item 6): a call lists {"row": k} beside its codes and a later step reads its row; the save
// refuses the default, a key not of a row's form, a bare not_allowed, and an output of the step's own named code or row.
func TestTheSaveOfARowEntry(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct{ step, at, code string }{
		"a row and a code":    {`"expect":[{"row":"locked"},"unique_conflict"]`, "", ""},
		"the default":         {`"expect":[{"row":"default"}]`, "/expect/0/row", "bad_code"},
		"a key of no form":    {`"expect":[{"row":"Locked"}]`, "/expect/0/row", "bad_code"},
		"bare not_allowed":    {`"expect":["not_allowed"]`, "/expect/0", "bad_code"},
		"an output named row": {`"outputs":{"row":"$response.body#/amount"},"expect":["unique_conflict"]`, "/outputs/row", "bad_name"},
	} {
		def := `{"steps":[{"stepId":"p","operationId":"create_payout","requestBody":{"amount":1},` + c.step + `},` +
			`{"stepId":"q","when":{"field":"$steps.p.row","eq":"locked"},"delay":"1h"}]}`
		_, _, errs := validate([]byte(def), testCatalogue(), time.Now(), none)
		if c.code == "" && len(errs) > 0 || c.code != "" && (len(errs) == 0 || errs[0].Field != base+"/steps/0"+c.at || errs[0].Code != c.code) {
			t.Errorf("%s: %+v, want %s at %s", name, errs, c.code, c.at)
		}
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
