// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"bytes"
	"io"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	fl "github.com/agentum-cloud/z0/internal/flow"
)

// `compensate` with nothing to undo (story 18.42, docs/flow.md "Compensate"): a run in which no step that declares `compensate` was sent or applied is
// refused 422 nothing_to_undo, whole; a plan that comes out empty is an incident, never `compensated`.

// peekBody reads the body of r and puts it back.
func peekBody(r *http.Request) string {
	b, _ := io.ReadAll(r.Body)
	r.Body = io.NopCloser(bytes.NewReader(b))
	return string(b)
}

// compensate asks the move and returns the status and the body.
func (w *flowWorld) compensate(run string) (int, string) {
	w.t.Helper()
	code, m := w.call("POST", "/flow_runs/"+run+"/compensate", "", "If-Match", w.etag("/flow_runs/"+run))
	return code, toJSON(m["errors"])
}

// runKeys are the fields a refused move must leave as they were.
func (w *flowWorld) runKeys(run string) map[string]any {
	r := w.run(run)
	out := map[string]any{}
	for _, k := range []string{"status", "try", "plan", "planned", "compensation_started", "node", "incident_code"} {
		out[k] = r[k]
	}
	return out
}

// TestCompensateNothingToUndo (Lean `compensate_needs_a_target`): an incident run whose only step was refused has nothing to undo: compensate is 422
// and the run is as it was, no row of an undo is made, and retry still works.
func TestCompensateNothingToUndo(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		run := w.incidentAfter()
		was, rows := w.runKeys(run), w.stepCount(run)
		if code, b := w.compensate(run); code != 422 || !strings.Contains(b, `"code":"nothing_to_undo"`) {
			t.Fatalf("compensate: %d %s", code, b)
		}
		if got := w.runKeys(run); !reflect.DeepEqual(got, was) || w.stepCount(run) != rows {
			t.Errorf("the refused move changed the run: %v, it was %v; %d rows, it had %d", got, was, w.stepCount(run), rows)
		}
		if code := w.move(run, "retry"); code != 200 {
			t.Fatalf("retry: %d", code)
		}
		eventually(t, "the refused step is refused again", func() bool { r := w.run(run); return r["try"] == float64(2) && r["status"] == fl.RunIncident })
	})
}

// TestCompensateKnownRefusedIsNoTarget: a step that declares compensate and was refused with a known code sent nothing: it is no target.
func TestCompensateKnownRefusedIsNoTarget(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		paid := w.paidRefund()
		boom := `{"stepId":"boom","operationId":"pay_refund","parameters":{"id":"` + paid + `"},"compensate":{"operationId":"delete_refund","parameters":{"id":"` + paid + `"}}}`
		fid, vid := w.flow("known", defOf(boom))
		w.rows(fid)
		run := w.start(fid, vid, "bob", "", "k1")
		if got := w.ends(run); got != fl.RunIncident {
			t.Fatalf("%s: %v", got, w.steps(run))
		}
		if code, b := w.compensate(run); code != 422 || !strings.Contains(b, `"code":"nothing_to_undo"`) {
			t.Errorf("compensate of a refused step: %d %s", code, b)
		}
	})
}

// TestCompensateCompletedStepWithNoUndoIsNoTarget (F14): a step that completed and declares no compensate is no target: compensate is 422
// nothing_to_undo, the run as it was. Mutant: the `s.Undo == nil` guard of undoTargets (internal/flow/plan.go) removed makes `mk` a target, and the
// move is 200.
func TestCompensateCompletedStepWithNoUndoIsNoTarget(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		run := w.incidentAfter(mkStep)
		if rows := w.stepRows(run, "mk"); len(rows) != 1 || rows[0]["status"] != fl.StepCompleted {
			t.Fatalf("the step mk: %v, want one completed", rows)
		}
		was, n := w.runKeys(run), w.stepCount(run)
		if code, b := w.compensate(run); code != 422 || !strings.Contains(b, `"code":"nothing_to_undo"`) {
			t.Fatalf("compensate: %d %s", code, b)
		}
		if got := w.runKeys(run); !reflect.DeepEqual(got, was) || w.stepCount(run) != n {
			t.Errorf("the refused move changed the run: %v, it was %v", got, was)
		}
	})
}

// TestCompensateRefusedToAStranger: the table is asked before the Hook tells the state of the run: a caller the table refuses is answered 403, with nothing of
// the run's steps; a caller it allows is told nothing_to_undo, for the same run.
func TestCompensateRefusedToAStranger(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newAuthWorld(t, mk)
		fid, vid := w.flow("hold", defOf(`{"stepId":"hold","delay":"1h"}`))
		run := w.start(fid, vid, "bob", "", "k1")
		activate(t, w.app, "", flowRun{}, `[{"key":"reads","when":{"field":"$request.action","in":["get","list"]},"then":{"effect":"allow"}},`+
			`{"key":"through-bot","when":{"all":[{"field":"$request.action","in":["compensate"]},{"field":"$actor.via","has":"bot"}]},"then":{"effect":"allow"}}]`)
		ask := func(who string) (int, string) {
			code, _, b := w.as(who, "POST", "/flow_runs/"+run+"/compensate", "", "If-Match", w.etag("/flow_runs/"+run))
			return code, b
		}
		if code, b := ask("mallory:person"); code != 403 || strings.Contains(b, "nothing_to_undo") || strings.Contains(b, "hook_refused") {
			t.Errorf("a caller the table refuses: %d %s, want the 403 of the table and nothing of the steps", code, b)
		}
		if code, b := ask("ann:agent:bot"); code != 422 || !strings.Contains(b, "nothing_to_undo") {
			t.Errorf("a caller the table allows: %d %s, want 422 nothing_to_undo", code, b)
		}
	})
}

// TestCompensateKeepsTheWait: the refusal is made before the waits are cancelled: a run that waits, with no step to undo, keeps its wait; terminate ends it.
func TestCompensateKeepsTheWait(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		quickPoll(t)
		w := newFlowWorld(t, mk)
		rec := w.refund(`{"amount":100}`)
		_, run := w.waitOn(`{"trigger":{"type":"refund.patch"},"steps":[{"stepId":"approval","wait":{"record":{"resource":"refund","id":"$input.id"},"until":`+paidUntil+`,"timeout":"1h"}}]}`, rec)
		eventually(t, "the run waits", func() bool { return w.waitStatus(run) == fl.WaitWaiting })
		if code, b := w.compensate(run); code != 422 || !strings.Contains(b, "nothing_to_undo") {
			t.Fatalf("compensate: %d %s", code, b)
		}
		if ws := w.waitStatus(run); ws != fl.WaitWaiting {
			t.Fatalf("the refused move cancelled the wait: %v", ws)
		}
		if code := w.move(run, "terminate"); code != 200 || w.waitStatus(run) != fl.WaitCancelled {
			t.Errorf("terminate: %d, the wait is %v", code, w.waitStatus(run))
		}
	})
}

// TestCompensateEmptyPlanIsIncident (Lean `empty_plan_is_incident`): a step is sent and has no answer; compensate is refused over it (FlowSettle),
// so the run is made compensating past the move's Hook; the step is sent again and refused, nothing was sent, the plan is empty, and the run is an
// incident, never `compensated`. A second compensate is refused; terminate ends it.
func TestCompensateEmptyPlanIsIncident(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		tuneOf(t).FlowPoll.Set(time.Hour) // the driver sends once on each move and then waits
		t.Cleanup(func() { tuneOf(t).FlowPoll.Set(0) })
		var mu sync.Mutex
		posts := 0
		tap(t, func(next http.Handler, w http.ResponseWriter, r *http.Request) {
			if r.Method == "POST" && r.URL.Path == "/refunds" {
				mu.Lock()
				posts++
				first := posts == 1
				mu.Unlock()
				if first {
					w.WriteHeader(http.StatusServiceUnavailable) // never lands, never answers
				} else {
					w.Header().Set("Content-Type", "application/problem+json")
					w.WriteHeader(http.StatusUnprocessableEntity)
					_, _ = w.Write([]byte(`{"code":"nope"}`))
				}
				return
			}
			next.ServeHTTP(w, r)
		})
		w := newFlowWorld(t, mk)
		fid, vid := w.flow("empty", defOf(reserve("a", 1)))
		w.rows(fid)
		run := w.start(fid, vid, "bob", "", "k1")
		// the send recorded, not the row alone: a row is made active and never sent, and an unsent active row is a target that compensate takes (undoTargets)
		eventually(t, "the step is sent and unknown", func() bool {
			rows := w.stepRows(run, "a")
			return len(rows) == 1 && rows[0]["outcome"] == nil && rows[0][fl.FieldSentAt] != nil
		})
		if code := w.move(run, "compensate"); code != 422 { // a step sent with no answer refuses the move first (FlowSettle)
			t.Fatalf("compensate: %d", code)
		}
		w.sqlMove(run, fl.RunCompensating, 2) // the move, past its Hook: the driver's own resolution is the guard behind it
		if _, err := w.pool.Exec(t.Context(), `UPDATE flow_runs SET compensation_started = true WHERE id = $1`, run); err != nil {
			t.Fatal(err)
		}
		eventually(t, "the empty plan is an incident", func() bool {
			_ = w.driveNow(run)
			r := w.run(run)
			return r["status"] == fl.RunIncident && r["incident_code"] == fl.IncidentNothingToUndo
		})
		time.Sleep(300 * time.Millisecond)
		r := w.run(run)
		if r["status"] != fl.RunIncident || r["compensation_started"] != true || r["planned"] != true || !reflect.DeepEqual(r["plan"], []any{}) {
			t.Errorf("the run is %v, compensation_started %v, planned %v, plan %v", r["status"], r["compensation_started"], r["planned"], r["plan"])
		}
		if code, b := w.compensate(run); code != 422 || !strings.Contains(b, "nothing_to_undo") {
			t.Errorf("compensate again: %d %s", code, b)
		}
		if code := w.move(run, "retry"); code != 422 {
			t.Errorf("retry of a run that compensated: %d", code)
		}
		if code := w.move(run, "terminate"); code != 200 || w.run(run)["status"] != fl.RunTerminated {
			t.Errorf("terminate: %d, the run is %v", code, w.run(run)["status"])
		}
	})
}

// TestCompensateAfterAFailedSettle (Lean `compensate_resumes_an_undoing_incident`): every step is undone and the write of `compensated` was refused once: the
// run is an incident whose steps are all compensated; compensate is allowed (a compensated row is a target) and ends `compensated`, with no new undo.
func TestCompensateAfterAFailedSettle(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		var mu sync.Mutex
		refusedOnce, deletes := false, 0
		calls := func() int { mu.Lock(); defer mu.Unlock(); return deletes } // a second tap replaces the first: this one counts the undos too
		tap(t, func(next http.Handler, w http.ResponseWriter, r *http.Request) {
			if r.Method == "DELETE" {
				mu.Lock()
				deletes++
				mu.Unlock()
			}
			body := peekBody(r)
			if r.Method == "PATCH" && strings.HasPrefix(r.URL.Path, "/flow_runs/") && strings.Contains(body, `"compensated"`) {
				mu.Lock()
				first := !refusedOnce
				refusedOnce = true
				mu.Unlock()
				if first {
					w.Header().Set("Content-Type", "application/problem+json")
					w.WriteHeader(http.StatusBadRequest)
					_, _ = w.Write([]byte(`{"code":"nope"}`))
					return
				}
			}
			next.ServeHTTP(w, r)
		})
		w := newFlowWorld(t, mk)
		run := w.incidentAfter(reserve("a", 1), reserve("b", 2))
		if code := w.move(run, "compensate"); code != 200 {
			t.Fatalf("compensate: %d", code)
		}
		eventually(t, "the undone steps and the refused settle", func() bool {
			return calls() == 2 && w.run(run)["status"] == fl.RunIncident && w.stepRows(run, "b")[0]["status"] == fl.StepCompensated && w.stepRows(run, "a")[0]["status"] == fl.StepCompensated
		})
		undos := calls()
		if code := w.move(run, "compensate"); code != 200 {
			t.Fatalf("compensate again: %d", code)
		}
		w.until(run, fl.RunCompensated)
		if calls() != undos {
			t.Errorf("an undo was sent again: %d, it was %d", calls(), undos)
		}
	})
}
