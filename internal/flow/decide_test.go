// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package flow

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
)

// The Hooks' half of one decision per (run, node, try) (Lean FlowDecide; the races themselves are the root's flow_decide_test.go).

// TestWaitEndIsTheOneMapping: the end of each status of a wait, the one the driver writes and the Hook of a step takes.
func TestWaitEndIsTheOneMapping(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		w       map[string]any
		status  string
		outcome string
		ok      bool
	}{
		{map[string]any{"status": WaitMatched}, StepCompleted, `{"ok":{"outcome":"matched"}}`, true},
		{map[string]any{"status": WaitTimedOut}, StepFailed, `{"no":{"code":"wait_timeout"}}`, true},
		{map[string]any{"status": WaitGone, "ended_code": IncidentWaitReadRefused}, StepFailed, `{"no":{"code":"wait_read_refused"}}`, true},
		{map[string]any{"status": WaitGone}, StepFailed, `{"no":{"code":"wait_record_gone"}}`, true},
		{map[string]any{"status": WaitWaiting}, "", "null", false},
		{map[string]any{"status": WaitCancelled}, "", "null", false},
	} {
		status, outcome, ok := WaitEnd(c.w)
		if b, _ := json.Marshal(outcome); status != c.status || string(b) != c.outcome || ok != c.ok {
			t.Errorf("%v: %q %s %v, want %q %s %v", c.w, status, b, ok, c.status, c.outcome, c.ok)
		}
	}
}

// decideCtx is the context of a Hook whose transaction reads the running run r, the wait w of the key (none for nil) and the step rows rows, and
// counts the calls of the seam.
func decideCtx(w map[string]any, rows []map[string]any, held *int) context.Context {
	rd := &txReader{recs: map[string]map[string]any{"r": {"status": RunRunning}}, rows: rows, now: t0}
	if w != nil {
		rd.waits = []map[string]any{w}
	}
	return WithHold(model.WithHooked(context.Background(), &model.Hooked{Reader: rd}), func() { *held++ })
}

// TestStepOverAWaitIsItsEnd (Lean FlowDecide.one_decision_per_try, end_accepted, skip_only_keeps_wrong_end): the step Hook takes a row
// of a (run, node, try) that has a wait only when it is that wait's end; every other kind of row is refused `decided`, a wait that waits or was
// cancelled takes none, and a try with no wait takes any row. The seam is called once, after the read.
func TestStepOverAWaitIsItsEnd(t *testing.T) {
	t.Parallel()
	h := stepHook(func(context.Context, model.Request, map[string]any) error { return nil }, func() Sending { return Sending{Window: time.Hour, Deadline: time.Minute} })
	rec := func(status string, outcome any) map[string]any {
		return map[string]any{"flow_run_id": "r", "node": "a", "try": json.Number("1"), "status": status, "outcome": outcome}
	}
	no := func(code string) map[string]any { return map[string]any{"no": map[string]any{"code": code}} }
	matched := rec(StepCompleted, map[string]any{"ok": map[string]any{"outcome": WaitMatched}})
	skipped := rec(StepSkipped, map[string]any{"skipped": map[string]any{}})
	active := rec(StepActive, nil)
	timeout := rec(StepFailed, no(IncidentWaitTimeout))
	gone := rec(StepFailed, no(IncidentWaitRecordGone))
	refused := rec(StepFailed, no(IncidentWaitReadRefused))
	for _, c := range []struct {
		name string
		wait map[string]any
		rec  map[string]any
		code string
	}{
		{"no wait, a skip", nil, skipped, ""},
		{"no wait, an active row", nil, active, ""},
		{"no wait, a refused registration's end", nil, gone, ""},
		{"matched, its end", map[string]any{"status": WaitMatched}, matched, ""},
		{"matched, a skip", map[string]any{"status": WaitMatched}, skipped, FaultDecided},
		{"matched, an active row", map[string]any{"status": WaitMatched}, active, FaultDecided},
		{"matched, gone", map[string]any{"status": WaitMatched}, gone, FaultDecided},
		{"matched, timeout", map[string]any{"status": WaitMatched}, timeout, FaultDecided},
		{"timeout, its end", map[string]any{"status": WaitTimedOut}, timeout, ""},
		{"timeout, matched", map[string]any{"status": WaitTimedOut}, matched, FaultDecided},
		{"gone read refused, its end", map[string]any{"status": WaitGone, "ended_code": IncidentWaitReadRefused}, refused, ""},
		{"gone read refused, gone", map[string]any{"status": WaitGone, "ended_code": IncidentWaitReadRefused}, gone, FaultDecided},
		{"gone, no code, its end", map[string]any{"status": WaitGone}, gone, ""},
		{"waiting, matched", map[string]any{"status": WaitWaiting}, matched, FaultDecided},
		{"waiting, a skip", map[string]any{"status": WaitWaiting}, skipped, FaultDecided},
		{"cancelled, a skip", map[string]any{"status": WaitCancelled}, skipped, FaultDecided},
	} {
		held := 0
		err := h(decideCtx(c.wait, nil, &held), model.Request{Op: model.OpCreate, Handler: HandlerName}, c.rec)
		if codeOf(err) != c.code || c.code == "" && err != nil || held != 1 {
			t.Errorf("%s: %v, %d holds, want %q and one hold", c.name, err, held, c.code)
		}
	}
}

// TestWaitOverAStepIsRefused (Lean FlowDecide.skip_first_wait_refused): the wait Hook refuses a wait of a (run, node, try) that has a
// row of a step, whatever its kind, first, before it reads the record; a try with no row lets it on. The seam is called once, after the read.
func TestWaitOverAStepIsRefused(t *testing.T) {
	t.Parallel()
	h := waitHook(func(context.Context, model.Request, map[string]any) error { return nil }, Ops{}, nil, nil)
	rec := func() map[string]any {
		return map[string]any{"flow_run_id": "r", "node": "a", "try": json.Number("1"), "record_id": "x"}
	}
	for _, r := range []map[string]any{row("a", StepSkipped), row("a", StepActive), row("a", StepFailed, IncidentWaitRecordGone), row("a", StepCompleted)} {
		held := 0
		if err := h(decideCtx(nil, []map[string]any{r}, &held), model.Request{Op: model.OpCreate, Handler: HandlerName}, rec()); codeOf(err) != FaultDecided || held != 1 {
			t.Errorf("over %v: %v, %d holds", r, err, held)
		}
	}
	held := 0
	if err := noStep(decideCtx(nil, nil, &held), rec()); err != nil || held != 1 {
		t.Errorf("no row: %v, %d holds", err, held)
	}
}

// keyReader is a txReader that keeps the conditions of the first list of each resource.
type keyReader struct {
	*txReader
	asked map[string][]model.Cond
}

func (r *keyReader) List(res string, n int, cs ...model.Cond) ([]map[string]any, error) {
	if _, ok := r.asked[res]; !ok {
		r.asked[res] = cs
	}
	return r.txReader.List(res, n, cs...)
}

// TestDecideReadsTheWholeKey (L2 of the Lean review): each Hook reads the other table by the whole (run, node, try) of the row it makes, never by
// the latest try of the node.
func TestDecideReadsTheWholeKey(t *testing.T) {
	t.Parallel()
	mayCreate := func(context.Context, model.Request, map[string]any) error { return nil }
	want := []model.Cond{model.CondEq("flow_run_id", "r"), model.CondEq("node", "a"), model.CondEq("try", int64(3))}
	for name, c := range map[string]struct {
		h      hook
		res    string
		status any
	}{
		"step": {stepHook(mayCreate, func() Sending { return Sending{} }), model.ResFlowWait, StepActive},
		"wait": {waitHook(mayCreate, Ops{}, nil, nil), model.ResFlowStep, nil},
	} {
		rd := &keyReader{&txReader{recs: map[string]map[string]any{"r": {"status": RunRunning}}}, map[string][]model.Cond{}}
		ctx := model.WithHooked(context.Background(), &model.Hooked{Reader: rd})
		_ = c.h(ctx, model.Request{Op: model.OpCreate, Handler: HandlerName}, map[string]any{"flow_run_id": "r", "node": "a", "try": json.Number("3"), "status": c.status})
		if got := rd.asked[c.res]; !reflect.DeepEqual(got, want) {
			t.Errorf("the %s Hook read %s by %v, want the whole key %v", name, c.res, got, want)
		}
	}
}

// TestNoDecisionIsDeleted (L4 of the Lean review; FlowDecide's world deletes no row): the engine's delete of a step row or a wait is refused by its
// Hook, so no delete frees a key.
func TestNoDecisionIsDeleted(t *testing.T) {
	t.Parallel()
	mayCreate := func(context.Context, model.Request, map[string]any) error { return nil }
	req := model.Request{Op: model.OpDelete, Handler: HandlerName, Old: map[string]any{"flow_run_id": "r", "node": "a", "try": json.Number("1")}}
	for name, h := range map[string]hook{
		"step": stepHook(mayCreate, func() Sending { return Sending{} }),
		"wait": waitHook(mayCreate, Ops{}, nil, nil),
	} {
		if err := h(decideCtx(nil, nil, new(int)), req, nil); !errors.Is(err, errNoDelete) {
			t.Errorf("the engine's delete of a %s: %v", name, err)
		}
	}
}
