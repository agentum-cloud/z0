// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package flow

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
)

// feb30 is a schedule with no due instant: the end of its sequence (NewCron refuses it; the search must still end).
func feb30(t *testing.T) Schedule {
	t.Helper()
	c, err := parseCron("0 0 30 2 *")
	if err != nil {
		t.Fatal(err)
	}
	return Schedule{cron: c, loc: time.UTC}
}

// TestFirstNotFired (Schedule.ended_task_names_first_not_fired): the task names the due instant after the latest run of the schedule, or the first
// after the start when none ran, in a number of reads that grows as the log of the runs; an error of a read is the answer's, and a sequence with no
// instant names none.
func TestFirstNotFired(t *testing.T) {
	t.Parallel()
	hourly, _ := NewEvery(time.Hour)
	start := t0.Add(30 * time.Minute) // 10:30: the dues are 11:00, 12:00, ...
	due := func(i int) time.Time { return t0.Add(time.Duration(i+1) * time.Hour) }
	for k := -1; k <= 70; k++ { // the index of the latest run, -1 for none
		reads := 0
		got, ok, err := firstNotFired(hourly, start, func(d time.Time) (bool, error) {
			reads++
			return k >= 0 && !d.After(due(k)), nil
		})
		if bound := 2*bitsOf(k+2) + 2; err != nil || !ok || !got.Equal(due(k+1)) || reads > bound {
			t.Errorf("latest run %d: %v %v %v in %d reads (at most %d), want %v", k, got, ok, err, reads, bound, due(k+1))
		}
	}
	boom := errors.New("boom")
	for _, after := range []int{0, 1, 5} { // the error of the first read, of the doubling and of the halving
		n := 0
		if _, _, err := firstNotFired(hourly, start, func(time.Time) (bool, error) {
			if n++; n > after {
				return false, boom
			}
			return true, nil
		}); !errors.Is(err, boom) {
			t.Errorf("an error at read %d: %v", after+1, err)
		}
	}
	if _, ok, err := firstNotFired(feb30(t), start, func(time.Time) (bool, error) { return true, nil }); ok || err != nil {
		t.Errorf("a sequence with no instant: %v %v", ok, err)
	}
}

// bitsOf is the count of bits of n: the log of the doubling.
func bitsOf(n int) (b int) {
	for ; n > 0; n >>= 1 {
		b++
	}
	return b
}

// TestEndTask (Schedule.end_writes_one_task): the activation that ends a schedule queues one task, as a step of itself, naming the flow, the start
// and the first due instant not fired; none for a start that is not there or a sequence with no instant.
func TestEndTask(t *testing.T) {
	t.Parallel()
	sched := map[string]any{"definition": map[string]any{"trigger": map[string]any{"schedule": map[string]any{"every": "1h"}}}}
	none := map[string]any{"definition": map[string]any{"steps": []any{}}}
	for _, c := range []struct {
		name  string
		start any
		want  any // the task queued, nil for none
	}{
		{"no run", "2026-12-15T08:30:00Z", map[string]any{"flow_id": "f", FieldScheduleStartedAt: "2026-12-15T08:30:00Z", FieldDueAt: "2026-12-15T09:00:00Z"}},
		{"no start", nil, nil},
	} {
		var queued []any
		rd := &txReader{recs: map[string]map[string]any{"s": sched, "n": none}}
		ctx := model.WithHooked(context.Background(), &model.Hooked{Reader: rd, StepCreate: func(res string, rec map[string]any) error {
			queued = append(queued, res, rec)
			return nil
		}})
		req := model.Request{Action: "activate", Old: map[string]any{"id": "f", "active_version_id": "s", FieldScheduleStartedAt: c.start}}
		rec := map[string]any{"id": "f", "active_version_id": "n", FieldScheduleStartedAt: c.start}
		err := scheduleStart(ctx, req, rec)
		switch {
		case c.want == nil && (err != nil || queued != nil):
			t.Errorf("%s: %v, queued %v", c.name, err, queued)
		case c.want != nil && (err != nil || len(queued) != 2 || queued[0] != model.ResFlowTask || !jsonEq(queued[1], c.want)):
			t.Errorf("%s: %v, queued %v, want %v", c.name, err, queued, c.want)
		}
		if rec[FieldScheduleStartedAt] != nil {
			t.Errorf("%s: the start %v is kept by an end", c.name, rec[FieldScheduleStartedAt])
		}
	}
	ctx := model.WithHooked(context.Background(), &model.Hooked{Reader: &txReader{}, StepCreate: func(string, map[string]any) error { t.Error("queued"); return nil }})
	if err := endTask(ctx, "f", feb30(t), t0); err != nil {
		t.Errorf("a sequence with no instant: %v", err)
	}
	if err := endTask(model.WithHooked(context.Background(), &model.Hooked{Reader: &txReader{}}), "f", mustCron(t, "0 * * * *", "UTC"), t0); !errors.Is(err, model.ErrNoWriter) {
		t.Errorf("a hook with no writer: %v", err)
	}
}

// TestTaskHook: a task is made only as a step of the activate of a flow; a client's or a handler's create is refused (after the rules are asked), a
// step of another write too, and no task is written; a delete and a restore are the rows'.
func TestTaskHook(t *testing.T) {
	t.Parallel()
	asked := 0
	h := taskHook(func(context.Context, model.Request, map[string]any) error { asked++; return nil })
	step := model.WithStep(context.Background(), true)
	activate := &model.Request{Resource: model.ResFlow, Action: "activate"}
	for _, c := range []struct {
		name string
		req  model.Request
		ok   bool
	}{
		{"the activate's step", model.MarkStep(step, model.Request{Op: model.OpCreate, Outer: activate}), true},
		{"a client", model.Request{Op: model.OpCreate}, false},
		{"the engine", model.Request{Op: model.OpCreate, Handler: HandlerName}, false},
		{"a step of a run's move", model.MarkStep(step, model.Request{Op: model.OpCreate, Outer: &model.Request{Resource: model.ResFlowRun, Action: "activate"}}), false},
		{"a step of another action", model.MarkStep(step, model.Request{Op: model.OpCreate, Outer: &model.Request{Resource: model.ResFlow, Action: "patch"}}), false},
		{"a step's patch", model.MarkStep(step, model.Request{Op: model.OpPatch, Outer: activate}), false},
		{"a delete", model.Request{Op: model.OpDelete}, true},
		{"a restore", model.Request{Op: model.OpRestore}, true},
		{"an update", model.Request{Op: model.OpUpdate}, false},
	} {
		if err := h(context.Background(), c.req, map[string]any{}); (err == nil) != c.ok {
			t.Errorf("%s: %v", c.name, err)
		}
	}
	if asked != 6 {
		t.Errorf("the rules were asked %d times, want once for each refusal", asked)
	}
	no := errors.New("no")
	if err := taskHook(func(context.Context, model.Request, map[string]any) error { return no })(context.Background(), model.Request{Op: model.OpCreate}, nil); !errors.Is(err, no) {
		t.Errorf("the rules' refusal is the answer: %v", err)
	}
}

// TestOwnResource: the seven resources of the engine are its own (a flow neither starts from them nor calls them); an app's is not.
func TestOwnResource(t *testing.T) {
	t.Parallel()
	for _, n := range []string{model.ResFlow, model.ResFlowVersion, model.ResFlowRun, model.ResFlowStep, model.ResFlowWait, model.ResFlowScan, model.ResFlowTask} {
		if !OwnResource(n) {
			t.Errorf("%s is not the engine's", n)
		}
	}
	if OwnResource("refund") {
		t.Error("an app's resource is the engine's")
	}
}

// TestDrives: the driver goes on after retry, compensate and resume, and after a settle whose claim landed, never after one that did not.
func TestDrives(t *testing.T) {
	t.Parallel()
	claim := func(landed any) map[string]any {
		return map[string]any{FieldSettlement: map[string]any{"node": "a", "landed": landed}}
	}
	for _, c := range []struct {
		move string
		run  map[string]any
		want bool
	}{
		{ActionRetry, nil, true}, {ActionCompensate, nil, true}, {ActionResume, nil, true}, {ActionPause, nil, false}, {"terminate", nil, false},
		{ActionSettle, claim(true), true}, {ActionSettle, claim(false), false}, {ActionSettle, claim("true"), false}, {ActionSettle, nil, false},
		{ActionRetry, claim(false), true},
	} {
		if got := Drives(c.move, c.run); got != c.want {
			t.Errorf("%s %v: %v, want %v", c.move, c.run, got, c.want)
		}
	}
}

// TestRetryRun (FlowSettle): the move retry, a person's or the engine's (the driver after a settle that landed), adds one to the try and ends
// the incident; it is refused while the latest row of a node, of any try, a step or an undo, was sent and has no stored outcome (failed unknown, or
// active with a send), and to a run that began to compensate. The engine's other writes of a run are not a retry.
// Law: FlowSettle.inflight_move_pays_twice
func TestRetryRun(t *testing.T) {
	t.Parallel()
	incident := func(m map[string]any) map[string]any {
		r := map[string]any{"id": "r", "status": RunIncident, "try": json.Number("2"), "node": "a", "incident_code": "x"}
		for k, v := range m {
			r[k] = v
		}
		return r
	}
	for _, c := range []struct {
		name string
		old  map[string]any
		rows []map[string]any
		code string
	}{
		{"an incident", incident(nil), nil, ""},
		{"a step unknown", incident(nil), []map[string]any{unknownRow()}, IncidentOutcomeUnknown},
		{"a step sent, its answer lost", incident(nil), []map[string]any{sentActive()}, IncidentOutcomeUnknown},
		{"an undo sent, its answer lost", incident(nil), []map[string]any{undoSent()}, IncidentOutcomeUnknown},
		{"an unknown step settled and retried since", incident(nil), []map[string]any{unknownRow(), retriedRow()}, ""},
		{"compensating", incident(map[string]any{"compensation_started": true}), nil, "compensating"},
		{"planned", incident(map[string]any{"planned": true}), nil, "compensating"},
	} {
		for _, engine := range []bool{false, true} {
			ctx := model.WithHooked(context.Background(), &model.Hooked{Reader: &txReader{rows: c.rows}})
			req := model.Request{Op: model.OpPatch, Action: ActionRetry, Old: c.old}
			rec := map[string]any{"status": RunRunning, "try": c.old["try"], "node": "a", "incident_code": "x"}
			var err error
			if engine {
				err = engineAction(ctx, req, rec)
			} else {
				err = actionRun(ctx, req, rec, func() Sending { return Sending{} }, Ops{}, nil)
			}
			if got := codeOf(err); got != c.code || c.code == "" && err != nil {
				t.Errorf("%s (engine %v): %v, want %q", c.name, engine, err, c.code)
				continue
			}
			if c.code == "" && (rec["try"] != json.Number("3") || rec["node"] != nil || rec["incident_code"] != nil) {
				t.Errorf("%s (engine %v): %v", c.name, engine, rec)
			}
		}
	}
	rec := map[string]any{"status": RunIncident, "try": json.Number("2")}
	if err := engineAction(context.Background(), model.Request{Op: model.OpPatch, Old: map[string]any{"status": RunRunning, "try": json.Number("2")}}, rec); err != nil || rec["try"] != json.Number("2") {
		t.Errorf("the engine's incident: %v %v", err, rec)
	}
}

// TestGuardOneRun: one_run_per_record changes only while no run of the flow is live, a write that leaves it as it was is not asked, and one that
// leaves it empty stores true.
func TestGuardOneRun(t *testing.T) {
	t.Parallel()
	live := []map[string]any{{"id": "r", "status": RunRunning}}
	for _, c := range []struct {
		name     string
		old, set any
		rows     []map[string]any
		code     string
		kept     any
	}{
		{"off while a run is live", true, false, live, "run_live", false},
		{"on while a run is live", false, true, live, "run_live", true},
		{"off with no live run", true, false, nil, "", false},
		{"unchanged while a run is live", true, true, live, "", true},
		{"emptied, which is true, while a run is live", false, nil, live, "run_live", true},
	} {
		ctx := model.WithHooked(context.Background(), &model.Hooked{Reader: &txReader{rows: c.rows}})
		rec := map[string]any{FieldOneRunPerRecord: c.set}
		err := guardOneRun(ctx, model.Request{Op: model.OpPatch, Old: map[string]any{"id": "f", FieldOneRunPerRecord: c.old}}, rec)
		if got := codeOf(err); got != c.code || c.code == "" && err != nil || rec[FieldOneRunPerRecord] != c.kept {
			t.Errorf("%s: %v, stored %v, want %q and %v", c.name, err, rec[FieldOneRunPerRecord], c.code, c.kept)
		}
	}
}

// guardTx is the transaction of a run's call: the run and the step rows by id.
type guardTx struct {
	model.Tx
	recs map[string]model.Record
}

func (g guardTx) Get(_, id string) (model.Record, bool, error) {
	r, ok := g.recs[id]
	return r, ok, nil
}
func (g guardTx) GetForShare(_, id string) (model.Record, bool, error) { return g.Get("", id) }

// TestTokenGuardFencesTheRow (FlowSettle): a call takes effect only while its step row is of its run and node and still active: a request
// of a try whose row was answered, settled or made unknown, of another node, of another run, or with no row, is refused whatever the clocks; the
// status of the run is asked first, as before.
func TestTokenGuardFencesTheRow(t *testing.T) {
	t.Parallel()
	row := func(id, run, node, status string) model.Record {
		return model.Record{"id": id, "flow_run_id": run, "node": node, "try": json.Number("1"), "status": status}
	}
	tx := guardTx{recs: map[string]model.Record{
		"r":  {"id": "r", "status": RunRunning},
		"c":  {"id": "c", "status": RunCompensating, "planned": true, "plan": []any{"a"}},
		"s1": row("s1", "r", "a", StepActive), "s2": row("s2", "r", "a", StepFailed), "s3": row("s3", "r", "a", StepCompleted),
		"s4": row("s4", "other", "a", StepActive), "u1": row("u1", "c", UndoPrefix+"a", StepActive), "u2": row("u2", "c", "a", StepActive),
	}}
	for _, c := range []struct {
		name, run, key, node, row string
		ok                        bool
	}{
		{"the active row", "r", KeyKindForward, "a", "s1", true},
		{"an unknown or not landed try", "r", KeyKindForward, "a", "s2", false},
		{"an answered try", "r", KeyKindForward, "a", "s3", false},
		{"another run's row", "r", KeyKindForward, "a", "s4", false},
		{"another node", "r", KeyKindForward, "b", "s1", false},
		{"no row", "r", KeyKindForward, "a", "", false},
		{"an undo's row", "c", KeyKindUndo, "a", "u1", true},
		{"an undo with the step's row", "c", KeyKindUndo, "a", "u2", false},
		{"a run not there", "x", KeyKindForward, "a", "s1", false},
		{"a run that takes no such key", "r", KeyKindUndo, "a", "s1", false},
	} {
		if err := TokenGuard(c.run, c.key, c.node, c.row)(tx); (err == nil) != c.ok || err != nil && !errors.Is(err, ErrRunNotRunning) {
			t.Errorf("%s: %v", c.name, err)
		}
	}
}
