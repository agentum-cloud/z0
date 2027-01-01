// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	fl "github.com/agentum-cloud/z0/internal/flow"
	"github.com/agentum-cloud/z0/internal/flow/driver"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/outbox"
	"github.com/agentum-cloud/z0/pgtest"
)

// ---- flow_compensate ----

// The compensation of a run (docs/flow.md, "Compensate"): the calls that undo what the run did, last first, under their own keys.

// reserve is a call step that makes a refund of the amount and undoes it by deleting it; its output is the id of the refund.
func reserve(id string, amount int) string {
	return `{"stepId":"` + id + `","operationId":"create_refund","requestBody":{"amount":` + strconv.Itoa(amount) + `},"outputs":{"rid":"$response.body#/id"},` +
		`"compensate":{"operationId":"delete_refund","parameters":{"id":"$steps.` + id + `.rid"}}}`
}

// paidRefund makes a refund and pays it, so that a step that pays it again is refused.
func (w *flowWorld) paidRefund() string {
	w.t.Helper()
	id := w.make("/refunds", `{"amount":99}`)
	w.pay(id)
	return id
}

// refused is the step that fails: it pays a refund that is paid already.
func refused(paid string) string {
	return `{"stepId":"boom","operationId":"pay_refund","parameters":{"id":"` + paid + `"}}`
}

// undoCall is one DELETE the driver sent: the refund and the Idempotency-Key.
type undoCall struct{ id, key string }

// tapDeletes notes every DELETE of a refund the driver sends, in order, and refuses them with 422 until the returned function is called.
func tapDeletes(t *testing.T, refuse bool) (calls func() []undoCall, allow func()) {
	var mu sync.Mutex
	var got []undoCall
	tap(t, func(next http.Handler, w http.ResponseWriter, r *http.Request) {
		if r.Method != "DELETE" || !strings.HasPrefix(r.URL.Path, "/refunds/") {
			next.ServeHTTP(w, r)
			return
		}
		mu.Lock()
		got = append(got, undoCall{strings.TrimPrefix(r.URL.Path, "/refunds/"), r.Header.Get("Idempotency-Key")})
		no := refuse
		mu.Unlock()
		if no {
			w.Header().Set("Content-Type", "application/problem+json")
			w.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = w.Write([]byte(`{"code":"nope"}`))
			return
		}
		next.ServeHTTP(w, r)
	})
	return func() []undoCall { mu.Lock(); defer mu.Unlock(); return slices.Clone(got) }, func() { mu.Lock(); refuse = false; mu.Unlock() }
}

// outputOf is the id a step kept as its output rid.
func (w *flowWorld) outputOf(run, node string) string {
	rows := w.stepRows(run, node)
	b, _ := json.Marshal(rows[len(rows)-1]["outcome"])
	var o struct{ Ok struct{ Rid string } }
	_ = json.Unmarshal(b, &o)
	return o.Ok.Rid
}

// incidentAfter starts a run of steps (a refused step is last) and waits for it to be an incident.
func (w *flowWorld) incidentAfter(steps ...string) string {
	w.t.Helper()
	paid := w.paidRefund()
	fid, vid := w.flow("undo", defOf(append(steps, refused(paid))...))
	w.rows(fid)
	run := w.start(fid, vid, "bob", "", "k1")
	if got := w.ends(run); got != fl.RunIncident {
		w.t.Fatalf("%s: %v", got, w.steps(run))
	}
	return run
}

// aDone waits for the step `a` of the run to be completed: the run has a step that compensate can undo.
func (w *flowWorld) aDone(run string) {
	w.t.Helper()
	eventually(w.t, "the step a is completed", func() bool {
		rows := w.stepRows(run, "a")
		return len(rows) == 1 && rows[0]["status"] == fl.StepCompleted
	})
}

func (w *flowWorld) until(run, status string) {
	w.t.Helper()
	eventually(w.t, "the run is "+status, func() bool { return w.run(run)["status"] == status })
}

// liveRefunds are the refunds that are not deleted, by amount.
func (w *flowWorld) liveRefunds(amount float64) (n int) {
	for _, r := range w.refunds() {
		if r["amount"] == amount {
			n++
		}
	}
	return n
}

// TestCompensateReverseOrder: compensate calls the undo of each completed step, last first, and ends compensated: every undone step is compensated, its
// undo has a row of its own, and what the steps made is gone. A step that was refused has nothing to undo.
func TestCompensateReverseOrder(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		calls, _ := tapDeletes(t, false)
		w := newFlowWorld(t, mk)
		run := w.incidentAfter(reserve("a", 1), reserve("b", 2))
		a, b := w.outputOf(run, "a"), w.outputOf(run, "b")
		if code := w.move(run, "compensate"); code != 200 {
			t.Fatalf("compensate: %d", code)
		}
		w.until(run, fl.RunCompensated)
		got := calls()
		if len(got) != 2 || got[0].id != b || got[1].id != a {
			t.Fatalf("the undos went %v, want %s then %s", got, b, a)
		}
		for _, n := range []string{"a", "b"} {
			if rows := w.stepRows(run, n); len(rows) != 1 || rows[0]["status"] != fl.StepCompensated {
				t.Errorf("step %s: %v", n, rows)
			}
			if rows := w.stepRows(run, "undo:"+n); len(rows) != 1 || rows[0]["status"] != fl.StepCompleted {
				t.Errorf("undo of %s: %v", n, rows)
			}
		}
		if rows := w.stepRows(run, "boom"); len(rows) != 1 || rows[0]["status"] != fl.StepFailed {
			t.Errorf("the refused step: %v", rows)
		}
		if w.liveRefunds(1)+w.liveRefunds(2) != 0 {
			t.Errorf("the refunds the steps made are still there: %v", w.refunds())
		}
	})
}

// TestUndoKey: the undo of a step is sent under run:step:undo:try, a key of its own (try is the run's, which the compensate move raised), so it never
// meets the key of the step's own call.
func TestUndoKey(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		calls, _ := tapDeletes(t, false)
		w := newFlowWorld(t, mk)
		run := w.incidentAfter(reserve("a", 1))
		w.move(run, "compensate")
		w.until(run, fl.RunCompensated)
		got := calls()
		if len(got) != 1 || got[0].key != run+":a:undo:2" {
			t.Fatalf("the undo went %v, want the key %s:a:undo:2", got, run)
		}
		if rows := w.stepRows(run, "undo:a"); len(rows) != 1 || rows[0]["try"] != float64(2) {
			t.Errorf("the row of the undo: %v", rows)
		}
	})
}

// TestCompensateResolvesUnknownFirst: a step that was sent and has no answer (its effect landed, the answer was lost) is sent again under its own key
// before the plan is made, never undone blind: the stored answer is replayed, the step completes with its output, and its undo is the first of the plan.
// compensate itself is refused while such a step is left, so the run is made compensating past the move's Hook here.
// Law: FlowSettle.move_needs_nothing_landed
func TestCompensateResolvesUnknownFirst(t *testing.T) {
	t.Parallel()
	for _, landed := range []bool{true, false} { // the effect landed and the answer was lost, or the send never arrived
		t.Run("landed "+strconv.FormatBool(landed), func(t *testing.T) {
			onPostgres(t, func(t *testing.T, mk appMaker) {
				var mu sync.Mutex
				var keys []string
				lost := false
				calls, _ := tapDeletes(t, false)
				inner := *tuneOf(t).FlowTap.Load()
				tap(t, func(next http.Handler, w http.ResponseWriter, r *http.Request) {
					if r.Method != "POST" || r.URL.Path != "/refunds" {
						inner(next).ServeHTTP(w, r)
						return
					}
					mu.Lock()
					keys = append(keys, r.Header.Get("Idempotency-Key"))
					first := !lost
					lost = true
					mu.Unlock()
					if first {
						if landed {
							next.ServeHTTP(httptest.NewRecorder(), r)
						}
						w.WriteHeader(http.StatusServiceUnavailable)
						return
					}
					next.ServeHTTP(w, r)
				})
				w := newFlowWorld(t, mk)
				fid, vid := w.flow("undo", defOf(reserve("a", 1)))
				w.rows(fid)
				run := w.start(fid, vid, "bob", "", "k1")
				eventually(t, "the step is sent and unknown", func() bool {
					rows := w.stepRows(run, "a")
					mu.Lock()
					defer mu.Unlock()
					return len(rows) == 1 && rows[0]["outcome"] == nil && len(keys) == 1
				})
				if code := w.move(run, "compensate"); code != 422 { // a step sent with no answer refuses the move first (FlowSettle)
					t.Fatalf("compensate: %d", code)
				}
				w.sqlMove(run, fl.RunCompensating, 2) // the move, past its Hook: the driver's own resolution is the guard behind it
				if _, err := w.pool.Exec(t.Context(), `UPDATE flow_runs SET compensation_started = true WHERE id = $1`, run); err != nil {
					t.Fatal(err)
				}
				eventually(t, "the run is compensated", func() bool { _ = w.driveNow(run); return w.run(run)["status"] == fl.RunCompensated })
				// the test's driveNow and the outbox's delivery may both send a request under one key (no lock serialises two drives of a run):
				// what counts is the keys and the effects that landed, not the HTTP requests
				mu.Lock()
				if len(keys) < 2 || slices.ContainsFunc(keys, func(k string) bool { return k != run+":a:1" }) {
					t.Errorf("the step was sent under %v, want at least twice, under %s:a:1 alone", keys, run)
				}
				mu.Unlock()
				got := calls()
				if len(got) == 0 || slices.ContainsFunc(got, func(c undoCall) bool { return c != undoCall{w.outputOf(run, "a"), run + ":a:undo:2"} }) {
					t.Errorf("the undo %v, want the refund the resent step answered with, under %s:a:undo:2 alone", got, run)
				}
				var made, live int // one refund landed, the resent step's, and the undo deleted it
				if err := w.pool.QueryRow(t.Context(), `SELECT count(*), count(*) FILTER (WHERE deleted_at IS NULL) FROM refunds WHERE amount = 1`).Scan(&made, &live); err != nil || made != 1 || live != 0 {
					t.Errorf("refunds of 1: %d made, %d live (%v), want one made and none live", made, live, err)
				}
				if plan := w.run(run)["plan"]; !reflect.DeepEqual(plan, []any{"a"}) {
					t.Errorf("the plan %v", plan)
				}
			})
		})
	}
}

// TestCompensationStillPatchesPlanned: planned is a check of the Hook, not a HookSet field: the engine's PATCH of it still lands, and the plan with it.
func TestCompensationStillPatchesPlanned(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		_, _ = tapDeletes(t, true)
		w := newFlowWorld(t, mk)
		run := w.incidentAfter(reserve("a", 1))
		w.move(run, "compensate")
		w.until(run, fl.RunIncident)
		if r := w.run(run); r["planned"] != true || !reflect.DeepEqual(r["plan"], []any{"a"}) {
			t.Fatalf("the plan %v %v", r["planned"], r["plan"])
		}
	})
}

// TestRefusedUndoIsIncident: an undo the api refuses makes the run an incident again, with its plan; retry never goes forward from there; compensate
// again goes on from the plan as the next try (a new key), the step already undone stays undone, and the run ends compensated.
func TestRefusedUndoIsIncident(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		calls, allow := tapDeletes(t, true)
		w := newFlowWorld(t, mk)
		run := w.incidentAfter(reserve("a", 1), reserve("b", 2))
		w.move(run, "compensate")
		w.until(run, fl.RunIncident)
		if r := w.run(run); r["planned"] != true || !reflect.DeepEqual(r["plan"], []any{"b", "a"}) {
			t.Fatalf("the plan %v %v", r["planned"], r["plan"])
		}
		if rows := w.stepRows(run, "undo:b"); len(rows) != 1 || rows[0]["status"] != fl.StepFailed || w.stepRows(run, "undo:a") != nil {
			t.Fatalf("the refused undo: %v", rows)
		}
		if r := w.run(run); r["node"] != "b" || r["incident_code"] != fl.IncidentUndo {
			t.Errorf("the run says %v at %v", r["incident_code"], r["node"])
		}
		if code := w.move(run, "retry"); code < 400 || code >= 500 {
			t.Errorf("retry after the plan: %d, want a refusal", code)
		}
		allow()
		if code := w.move(run, "compensate"); code != 200 {
			t.Fatalf("compensate again: %d", code)
		}
		w.until(run, fl.RunCompensated)
		// compensate clears the incident's node and incident_code (mutant: the `rec["node"], rec[FieldIncidentCode] = nil, nil` of ActionCompensate removed in
		// internal/flow/hooks.go actionRun, which leaves "b" and "undo" on the run it compensated)
		if r := w.run(run); r["node"] != nil || r["incident_code"] != nil {
			t.Errorf("the compensated run still says %v at %v", r["incident_code"], r["node"])
		}
		var keys []string
		for _, c := range calls() {
			keys = append(keys, c.key)
		}
		if want := []string{run + ":b:undo:2", run + ":b:undo:3", run + ":a:undo:3"}; !slices.Equal(keys, want) {
			t.Errorf("the undos went under %v, want %v", keys, want)
		}
		if rows := w.stepRows(run, "undo:b"); len(rows) != 2 || rows[0]["status"] != fl.StepFailed || rows[1]["status"] != fl.StepCompleted {
			t.Errorf("the rows of the undo of b: %v", rows)
		}
		if w.liveRefunds(1)+w.liveRefunds(2) != 0 {
			t.Errorf("refunds are left: %v", w.refunds())
		}
	})
}

// TestUndoTheRulesRefuseIsARefusedRowAndAnIncident: the rules say no to the undo of a step (a deny row on the flow's delete of a refund): the
// undo is refused before it is sent (no DELETE reaches the api), its row `undo:a` is failed with not_allowed, the run is an incident of the code
// IncidentUndo at the step a, and what the step made is still there.
func TestUndoTheRulesRefuseIsARefusedRowAndAnIncident(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		calls, _ := tapDeletes(t, false)
		w := newFlowWorld(t, mk)
		paid := w.paidRefund()
		fid, vid := w.flow("undo-denied", defOf(reserve("a", 1), refused(paid)))
		deny := `{"key":"no-undo","when":{"all":[{"field":"$actor.id","eq":"` + fid + `"},{"field":"$request.action","eq":"delete"}]},"then":{"effect":"deny"}}`
		activate(t, w.app, "", Refund{}, strings.Replace(refundRows(fid), "[", "["+deny+",", 1))
		run := w.start(fid, vid, "bob", "", "k1")
		if got := w.ends(run); got != fl.RunIncident {
			t.Fatalf("%s: %v", got, w.steps(run))
		}
		if code := w.move(run, "compensate"); code != 200 {
			t.Fatalf("compensate: %d", code)
		}
		eventually(t, "the refused undo is the incident", func() bool {
			r := w.run(run)
			return r["status"] == fl.RunIncident && r["incident_code"] == fl.IncidentUndo
		})
		rows := w.stepRows(run, "undo:a")
		if len(rows) != 1 || rows[0]["status"] != fl.StepFailed || codeOf(rows[0]) != fl.IncidentNotAllowed {
			t.Errorf("the row of the undo: %v, want one failed with not_allowed", rows)
		}
		if r := w.run(run); r["node"] != "a" {
			t.Errorf("the incident is at %v, want a", r["node"])
		}
		if got := calls(); len(got) != 0 || w.liveRefunds(1) != 1 {
			t.Errorf("a DELETE was sent %v, or the refund is gone: %v", got, w.refunds())
		}
	})
}

// panicOnPlan makes the driver panic on its first write of a plan (the PATCH of a run that carries "planned"): the run is an incident with no plan.
func panicOnPlan(t *testing.T) {
	var mu sync.Mutex
	boomed := false
	tap(t, func(next http.Handler, w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		r.Body = io.NopCloser(bytes.NewReader(body))
		if r.Method == "PATCH" && strings.HasPrefix(r.URL.Path, "/flow_runs/") && bytes.Contains(body, []byte(`"planned"`)) {
			mu.Lock()
			first := !boomed
			boomed = true
			mu.Unlock()
			if first {
				panic("boom")
			}
		}
		next.ServeHTTP(w, r)
	})
}

// TestCompensateResumesAnUndoingIncident: a run that began to compensate and became an incident before its plan was made is refused a retry
// (`compensating`, as a planned one is) and goes on by compensate, on the same try: the record compensate makes is the one the old retry divert
// made (status compensating; try, compensation_started, plan, planned and node kept), no step after the delay is made, and the run ends compensated, its one
// completed step undone (compensate has a target, a step that declares compensate was sent).
func TestCompensateResumesAnUndoingIncident(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		panicOnPlan(t)
		w := newFlowWorld(t, mk)
		fid, vid := w.flow("hold", defOf(reserve("a", 1), `{"stepId":"hold","delay":"1h"}`, mkStep))
		w.rows(fid)
		run := w.start(fid, vid, "bob", "", "k1")
		w.aDone(run)
		if code := w.move(run, "compensate"); code != 200 {
			t.Fatalf("compensate: %d", code)
		}
		w.until(run, fl.RunIncident)
		was := w.run(run)
		if was["planned"] != false || was["compensation_started"] != true {
			t.Fatalf("the run is not an incident of a compensation with no plan: %v", was)
		}
		code, m := w.call("POST", "/flow_runs/"+run+"/retry", "", "If-Match", w.etag("/flow_runs/"+run))
		if code != 422 || !strings.Contains(toJSON(m["errors"]), `"code":"compensating"`) { // the Hook's refusal, as of a planned run
			t.Fatalf("retry of an incident of a compensation: %d %v", code, m)
		}
		code, m = w.call("POST", "/flow_runs/"+run+"/compensate", "", "If-Match", w.etag("/flow_runs/"+run))
		if code != 200 || m["status"] != fl.RunCompensating {
			t.Fatalf("compensate: %d, the run is %v", code, m["status"])
		}
		for _, k := range []string{"try", "compensation_started", "plan", "planned", "node"} {
			if !reflect.DeepEqual(m[k], was[k]) {
				t.Errorf("compensate changed %s: %v, the incident had %v", k, m[k], was[k])
			}
		}
		w.until(run, fl.RunCompensated)
		if rows := w.stepRows(run, "mk"); len(rows) != 0 || w.effects() != 0 || w.liveRefunds(1) != 0 || !reflect.DeepEqual(w.run(run)["plan"], []any{"a"}) {
			t.Errorf("the run went forward or left its refund: %v, %d effects, %d refunds, plan %v", rows, w.effects(), w.liveRefunds(1), w.run(run)["plan"])
		}
	})
}

// TestUndoingIsTheEnginesAlone: the mark of a compensation is written by the compensate move and by nothing else: a manual start that gives it is refused
// (400 generated), a client's PATCH or another move that carries it is refused, and the mark never goes back to false.
func TestUndoingIsTheEnginesAlone(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		fid, vid := w.flow("hand", `{"trigger":{"type":"refund.update"},"steps":[`+reserve("a", 1)+`,{"stepId":"hold","delay":"1h"}]}`) // a step that declares compensate: the move has a target
		w.rows(fid)
		w.activateVersion(vid)
		a, b := w.make("/refunds", `{"amount":7}`), w.make("/refunds", `{"amount":8}`)
		code, m := w.call("POST", "/flow_runs", `{"flow_version_id":"`+vid+`","record_id":"`+a+`","compensation_started":true}`)
		if code != 400 || !strings.Contains(toJSON(m["errors"]), "generated") {
			t.Fatalf("a manual start with compensation_started: %d %v", code, m)
		}
		if runs := w.runsOf(fid, 0); len(runs) != 0 {
			t.Fatalf("a refused start made a run: %v", runs)
		}
		code, m = w.call("POST", "/flow_runs", `{"flow_version_id":"`+vid+`","record_id":"`+b+`"}`)
		if code != 201 || m["compensation_started"] != false {
			t.Fatalf("a good start: %d %v", code, m)
		}
		run := m["id"].(string)
		w.aDone(run)
		path := "/flow_runs/" + run
		merge := func(body string) int {
			code, _, _ := hdo(t, "PATCH", w.base+path, body, "If-Match", w.etag(path), "Content-Type", "application/merge-patch+json")
			return code
		}
		if code := merge(`{"compensation_started":true}`); code == 200 {
			t.Errorf("a PATCH set the mark")
		}
		if code, _, _ := hdo(t, "POST", w.base+path+"/pause", `{"compensation_started":true}`, "If-Match", w.etag(path), "Content-Type", "application/json"); code == 200 && w.run(run)["compensation_started"] != false {
			t.Errorf("another move set the mark")
		}
		if w.run(run)["compensation_started"] != false {
			t.Fatalf("the mark is %v", w.run(run)["compensation_started"])
		}
		if w.run(run)["status"] == fl.RunPaused {
			w.mustMove(run, "resume")
		}
		if code := w.move(run, "compensate"); code != 200 || w.run(run)["compensation_started"] != true {
			t.Fatalf("compensate: %d, the mark is %v", code, w.run(run)["compensation_started"])
		}
		if code := merge(`{"compensation_started":false}`); code == 200 || w.run(run)["compensation_started"] != true {
			t.Errorf("the mark went back: %d %v", code, w.run(run)["compensation_started"])
		}
	})
}

// TestCompensateRefusedWhileOutcomeUnknown: a step whose outcome is unknown past its key window may have an effect, so it is never left out of a plan:
// compensate is refused (outcome_unknown), the run stays an incident on its try (and makes no refund), and terminate still ends it.
// Law: FlowSettle.move_needs_nothing_landed
func TestCompensateRefusedWhileOutcomeUnknown(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		tuneOf(t).FlowPoll.Set(40 * time.Millisecond)
		tuneOf(t).FlowKeyWindow.Set(time.Millisecond)
		t.Cleanup(func() { tuneOf(t).FlowPoll.Set(0); tuneOf(t).FlowKeyWindow.Set(0) })
		tap(t, func(next http.Handler, w http.ResponseWriter, r *http.Request) {
			if r.Method == "POST" && r.URL.Path == "/refunds" {
				w.WriteHeader(http.StatusServiceUnavailable) // never lands, never answers
				return
			}
			next.ServeHTTP(w, r)
		})
		w := newFlowWorld(t, mk)
		fid, vid := w.flow("unknown", defOf(reserve("a", 1)))
		w.rows(fid)
		run := w.start(fid, vid, "bob", "", "k1")
		w.until(run, fl.RunIncident)
		if rows := w.stepRows(run, "a"); len(rows) != 1 || rows[0]["status"] != fl.StepFailed || !strings.Contains(mustJSON(rows[0]["outcome"]), fl.IncidentOutcomeUnknown) {
			t.Fatalf("the step is not unknown: %v", rows)
		}
		if code, m := w.call("POST", "/flow_runs/"+run+"/compensate", "", "If-Match", w.etag("/flow_runs/"+run)); code != 422 || !strings.Contains(mustJSON(m), fl.IncidentOutcomeUnknown) {
			t.Fatalf("compensate: %d %v", code, m)
		}
		if r := w.run(run); r["status"] != fl.RunIncident || r["planned"] != false || r["try"] != float64(1) || r["compensation_started"] != false || w.liveRefunds(1) != 0 {
			t.Errorf("the run is %v with its plan %v, try %v: a step that may have an effect was left out", r["status"], r["plan"], r["try"])
		}
		if code := w.move(run, "terminate"); code != 200 || w.run(run)["status"] != fl.RunTerminated {
			t.Errorf("terminate: %d, the run is %v", code, w.run(run)["status"])
		}
	})
}

// stepCount is the number of rows the run has, read a page at a time.
func (w *flowWorld) stepCount(run string) (n int) {
	w.t.Helper()
	for cursor := ""; ; {
		_, page := w.call("GET", "/flow_steps?limit=200&flow_run_id="+run+"&cursor="+cursor, "")
		items, _ := page["items"].([]any)
		n += len(items)
		if cursor, _ = page["next"].(string); cursor == "" {
			return n
		}
	}
}

// writes is how many writes the rows of the run have had: the sum of the versions of the run and of its steps, which every write raises.
func (w *flowWorld) writes(run string) (n int64) {
	w.t.Helper()
	if err := w.pool.QueryRow(w.t.Context(), `SELECT (SELECT version FROM flow_runs WHERE id = $1) + (SELECT coalesce(sum(version), 0)::bigint FROM flow_steps WHERE flow_run_id = $1)`, run).Scan(&n); err != nil {
		w.t.Fatal(err)
	}
	return n
}

// whileMoving waits for done as long as the run moves: it fails only when no row of the run was written for pgtest.Patience. A run of 100 steps is
// some 300 writes forward and 400 to compensate, each after the driver read every row of the run again (two pages of them): on a loaded machine
// under -race the compensation took more than one Patience in all, though no write waited
// long. A run that stops moving still fails after one Patience, and one that keeps writing without end (a driver that makes undo or retry rows in a
// loop) fails at maxRunWrites or after ten Patiences in all, not at the package's timeout.
func (w *flowWorld) whileMoving(run, what string, done func() bool) {
	w.t.Helper()
	start := time.Now()
	last, since := w.writes(run), start
	for !done() {
		if n := w.writes(run); n != last {
			last, since = n, time.Now()
		} else if time.Since(since) > pgtest.Patience {
			w.t.Fatalf("never: %s (no write of the run for %s; the run %v)", what, pgtest.Patience, w.run(run))
		}
		if last > maxRunWrites || time.Since(start) > 10*pgtest.Patience {
			w.t.Fatalf("never: %s (the run keeps writing: %d writes in %s; the run %v)", what, last, time.Since(start).Round(time.Second), w.run(run))
		}
		time.Sleep(25 * time.Millisecond)
	}
}

// maxRunWrites is the most writes of a run's rows whileMoving waits through: about four times the 711 of the whole of
// TestCompensateWithMoreThanAPageOfRows.
const maxRunWrites = 3000

// TestCompensateWithMoreThanAPageOfRows: a run of 100 steps whose undo is refused twice has 201 rows (100 forward, 99 undone and 2 refused undos): more
// than the 200 a page holds. The driver and the plan read all of them, so the compensation ends compensated, each effect is undone once, and none is made again.
// Each wait lasts as long as the run moves (whileMoving), not a fixed time: the work grows with the square of the steps.
func TestCompensateWithMoreThanAPageOfRows(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		quickOutbox(t)
		calls, allow := tapDeletes(t, true)
		w := newFlowWorld(t, mk)
		var steps []string
		for i := 1; i <= 99; i++ {
			steps = append(steps, reserve("s"+strconv.Itoa(1000+i), 1))
		}
		fid, vid := w.flow("undo", defOf(append(steps, refused(w.paidRefund()))...))
		w.rows(fid)
		run := w.start(fid, vid, "bob", "", "k1")
		w.whileMoving(run, "the run is an incident", func() bool { return w.run(run)["status"] != fl.RunRunning })
		if r := w.run(run); r["status"] != fl.RunIncident {
			t.Fatalf("the run ended %v, want an incident", r["status"])
		}
		for _, n := range []int{2, 3} { // the first undo is refused under try 2, and under try 3
			if code := w.move(run, "compensate"); code != 200 {
				t.Fatalf("compensate: %d", code)
			}
			w.whileMoving(run, "the refused undo is an incident", func() bool {
				r := w.run(run)
				return r["try"] == float64(n) && r["status"] == fl.RunIncident && r["planned"] == true
			})
		}
		allow()
		if code := w.move(run, "compensate"); code != 200 {
			t.Fatalf("compensate: %d", code)
		}
		start := time.Now()
		w.whileMoving(run, "the run is compensated", func() bool { return w.run(run)["status"] == fl.RunCompensated })
		t.Logf("compensated in %s, %d writes of the run's rows", time.Since(start).Round(time.Millisecond), w.writes(run))
		if n := w.stepCount(run); n != 201 {
			t.Errorf("the run has %d rows, want 201", n)
		}
		keys := map[string]bool{} // a slow delivery is sent again under its key, and is no second undo
		for _, c := range calls() {
			keys[c.key] = true
		}
		if len(keys) != 101 {
			t.Errorf("%d undos asked for, want 101 (99, and the first refused twice)", len(keys))
		}
		if left := w.refunds(); len(left) != 1 {
			t.Errorf("%d refunds are left, want the paid one only", len(left))
		}
	})
}

// TestPlanSeesTheRowsPastTheFirstPage: a step refused 200 times (a retry makes a row each) and then completed has 200 failed rows before its completed
// one, which is on the second page. The plan reads the second page, so the step is undone; a plan made from the first page alone would leave it done.
func TestPlanSeesTheRowsPastTheFirstPage(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		quickOutbox(t)
		var keys []string
		allow := refuseSends(t, &keys)
		w := newFlowWorld(t, mk)
		run := w.incidentAfter(reserve("a", 1))    // refused: try 1
		long := func(what string, f func() bool) { // eventually, looking every 5 ms: 200 retries wait on it
			t.Helper()
			for end := time.Now().Add(pgtest.Patience); !f(); time.Sleep(5 * time.Millisecond) {
				if time.Now().After(end) {
					t.Fatalf("never: %s", what)
				}
			}
		}
		retry := func(try int) {
			t.Helper()
			if code := w.move(run, "retry"); code != 200 {
				t.Fatalf("retry: %d", code)
			}
			long("an incident at the new try", func() bool { r := w.run(run); return r["try"] == float64(try) && r["status"] == fl.RunIncident })
		}
		for try := 2; try <= 200; try++ {
			retry(try)
		}
		allow()
		retry(201) // a completes, the step after it is refused: 202 rows, the completed one the 201st
		if n := w.stepCount(run); n != 202 {
			t.Fatalf("the run has %d rows, want 202", n)
		}
		if code := w.move(run, "compensate"); code != 200 {
			t.Fatalf("compensate: %d", code)
		}
		long("the run is compensated", func() bool { return w.run(run)["status"] == fl.RunCompensated })
		if plan := w.run(run)["plan"]; !reflect.DeepEqual(plan, []any{"a"}) || w.liveRefunds(1) != 0 {
			t.Errorf("the plan %v, refunds %v: the step that completed was left out", plan, w.refunds())
		}
	})
}

// TestPlanRefusedWhileAStepIsUnknown: the Hook of the run refuses the plan while a call step has been sent and has no answer (step_unknown), whatever the
// driver does before it asks: the plan is never made from rows that leave out an effect that may be there. compensate itself is refused while such a
// step is left, so the run is made compensating past the move's Hook here: the plan's refusal is the guard behind it.
func TestPlanRefusedWhileAStepIsUnknown(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		tuneOf(t).FlowPoll.Set(time.Hour) // the driver sends once on each move and then waits
		t.Cleanup(func() { tuneOf(t).FlowPoll.Set(0) })
		tap(t, func(next http.Handler, w http.ResponseWriter, r *http.Request) {
			if r.Method == "POST" && r.URL.Path == "/refunds" {
				w.WriteHeader(http.StatusServiceUnavailable) // never lands, never answers
				return
			}
			next.ServeHTTP(w, r)
		})
		w := newFlowWorld(t, mk)
		fid, vid := w.flow("unknown", defOf(reserve("a", 1)))
		w.rows(fid)
		run := w.start(fid, vid, "bob", "", "k1")
		eventually(t, "the step is sent and unknown", func() bool { rows := w.stepRows(run, "a"); return len(rows) == 1 && rows[0][fl.FieldSentAt] != nil })
		if code := w.move(run, "compensate"); code != 422 { // a step sent with no answer refuses the move first (FlowSettle)
			t.Fatalf("compensate: %d", code)
		}
		if _, err := w.pool.Exec(t.Context(), `UPDATE flow_runs SET status = 'compensating', compensation_started = true, try = 2 WHERE id = $1`, run); err != nil { // the move, past its Hook
			t.Fatal(err)
		}
		engine := w.app.carry(t.Context())
		_, h, _ := apiReq(engine, w.app.engineAPI, "GET", "/flow_runs/"+run, "")
		code, _, b := apiReq(engine, w.app.engineAPI, "PATCH", "/flow_runs/"+run, `{"planned":true}`, "If-Match", h.Get("ETag"), "Content-Type", "application/merge-patch+json")
		if code != 422 || !strings.Contains(b, "step_unknown") || w.run(run)["planned"] != false {
			t.Errorf("the plan of a run with an unknown step: %d %s", code, b)
		}
	})
}

// TestOnlyAnUndoneStepBecomesCompensated: a step is `compensated` only when its undo is completed (its row is the answer to "was it undone"): the write is
// refused for a step whose undo has no completed row yet, and for a step that is not in the plan, though the run compensates and has its plan.
func TestOnlyAnUndoneStepBecomesCompensated(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		held, release := make(chan struct{}), make(chan struct{})
		var once sync.Once
		tap(t, func(next http.Handler, w http.ResponseWriter, r *http.Request) {
			if r.Method == "DELETE" {
				once.Do(func() { close(held); <-release })
			}
			next.ServeHTTP(w, r)
		})
		w := newFlowWorld(t, mk)
		run := w.incidentAfter(reserve("a", 1), `{"stepId":"plain","operationId":"create_refund","requestBody":{"amount":3}}`)
		w.move(run, "compensate")
		select {
		case <-held: // the plan is [a] and the undo of a is sent: its row is active
		case <-time.After(pgtest.Patience):
			t.Fatal("the undo was not sent")
		}
		engine := w.app.carry(t.Context())
		for _, node := range []string{"a", "plain"} { // the undo of a is not completed; plain is not in the plan
			id := w.stepRows(run, node)[0]["id"].(string)
			_, h, _ := apiReq(engine, w.app.engineAPI, "GET", "/flow_steps/"+id, "")
			code, _, b := apiReq(engine, w.app.engineAPI, "PATCH", "/flow_steps/"+id, `{"status":"compensated"}`, "If-Match", h.Get("ETag"), "Content-Type", "application/merge-patch+json")
			if code != 422 || !strings.Contains(b, "not_undone") || w.stepRows(run, node)[0]["status"] != fl.StepCompleted {
				t.Errorf("%s made compensated: %d %s", node, code, b)
			}
		}
		close(release)
		w.until(run, fl.RunCompensated)
	})
}

// flowAcrossWait is a flow of the trial scenario 17: reserve, wait for the refund of the input to be paid, then a step the api refuses.
func flowAcrossWait(w *flowWorld, extra ...string) (rec, run string) {
	paid := w.paidRefund()
	steps := append([]string{reserve("reserve", 1)}, extra...)
	steps = append(steps, `{"stepId":"approval","wait":{"record":{"resource":"refund","id":"$input.id"},"until":`+paidUntil+`,"timeout":"1h"}}`, refused(paid))
	rec = w.refund(`{"amount":100}`)
	_, run = w.waitOn(`{"trigger":{"type":"refund.patch"},"steps":[`+strings.Join(steps, ",")+`]}`, rec)
	return rec, run
}

// TestCompensateAcrossWait (scenario 17): reserve, wait for the payment, the shipment is refused, compensate: the reservation is released once. The
// wait is not undone and is not in the plan.
func TestCompensateAcrossWait(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		quickPoll(t)
		calls, _ := tapDeletes(t, false)
		w := newFlowWorld(t, mk)
		rec, run := flowAcrossWait(w)
		eventually(t, "the run waits", func() bool { return w.waitStatus(run) == fl.WaitWaiting })
		w.pay(rec)
		w.until(run, fl.RunIncident) // the step after the wait is refused
		if code := w.move(run, "compensate"); code != 200 {
			t.Fatalf("compensate: %d", code)
		}
		w.until(run, fl.RunCompensated)
		if got := calls(); len(got) != 1 || got[0].id != w.outputOf(run, "reserve") || w.liveRefunds(1) != 0 {
			t.Errorf("the reservation was released %v times: %v", got, w.refunds())
		}
		if plan := w.run(run)["plan"]; !reflect.DeepEqual(plan, []any{"reserve"}) || w.waitStatus(run) != fl.WaitMatched {
			t.Errorf("the plan %v, the wait %v", plan, w.waitStatus(run))
		}
	})
}

// TestCompensateWhileWaiting: compensate of a run that waits cancels its wait in the same write and undoes the steps before it; an approval that comes
// later wakes nothing. A step with no `compensate` call is not in the plan.
func TestCompensateWhileWaiting(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		quickPoll(t)
		calls, _ := tapDeletes(t, false)
		w := newFlowWorld(t, mk)
		rec, run := flowAcrossWait(w, `{"stepId":"plain","operationId":"create_refund","requestBody":{"amount":3}}`)
		eventually(t, "the run waits", func() bool { return w.waitStatus(run) == fl.WaitWaiting })
		if code := w.move(run, "compensate"); code != 200 {
			t.Fatalf("compensate: %d", code)
		}
		if ws := w.waitStatus(run); ws != fl.WaitCancelled {
			t.Fatalf("the wait is %v", ws)
		}
		w.until(run, fl.RunCompensated)
		w.pay(rec)
		time.Sleep(500 * time.Millisecond)
		if got := w.run(run)["status"]; got != fl.RunCompensated || w.waitStatus(run) != fl.WaitCancelled || len(w.stepRows(run, "boom")) != 0 {
			t.Errorf("a later approval changed the run %v, its wait %v", got, w.waitStatus(run))
		}
		if plan := w.run(run)["plan"]; !reflect.DeepEqual(plan, []any{"reserve"}) || len(calls()) != 1 || w.liveRefunds(3) != 1 || w.liveRefunds(1) != 0 {
			t.Errorf("the plan %v, the undos %v, refunds %v", plan, calls(), w.refunds())
		}
	})
}

// TestWaitNeverInUndoPlan: the plan holds the completed steps that have an undo call and nothing else: not the wait, not a step with no `compensate`,
// not a step that was refused.
func TestWaitNeverInUndoPlan(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		quickPoll(t)
		w := newFlowWorld(t, mk)
		rec, run := flowAcrossWait(w, `{"stepId":"plain","operationId":"create_refund","requestBody":{"amount":3}}`)
		eventually(t, "the run waits", func() bool { return w.waitStatus(run) == fl.WaitWaiting })
		w.pay(rec)
		w.until(run, fl.RunIncident)
		w.move(run, "compensate")
		w.until(run, fl.RunCompensated)
		if plan := w.run(run)["plan"]; !reflect.DeepEqual(plan, []any{"reserve"}) {
			t.Errorf("the plan %v holds more than the reservation (the wait, a step with no undo, the refused step)", plan)
		}
		if rows := w.stepRows(run, "undo:approval"); len(rows) != 0 {
			t.Errorf("the wait was undone: %v", rows)
		}
	})
}

// TestLateForwardAfterPlanRefused: a forward call that meets a run whose plan is made is refused and makes nothing, and keeps nothing under its
// Idempotency-Key (the same key under a token that takes it is applied); so is the token of an undo while the run runs, and the undo of a step that is not
// in the plan.
func TestLateForwardAfterPlanRefused(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		held, release := make(chan struct{}), make(chan struct{})
		var once sync.Once
		tap(t, func(next http.Handler, w http.ResponseWriter, r *http.Request) {
			if r.Method == "DELETE" {
				once.Do(func() { close(held); <-release })
			}
			next.ServeHTTP(w, r)
		})
		w := newFlowWorld(t, mk)
		fid, vid := w.flow("hold", defOf(reserve("a", 1), `{"stepId":"hold","delay":"1h"}`))
		w.rows(fid)
		live, run := w.start(fid, vid, "bob", recA, "live"), w.start(fid, vid, "bob", recB, "comp") // two runs of one flow, so one account keeps the keys
		send := func(run, key, node, idem string) (int, string) {
			code, _, b := apiReq(runCtx(w, fid, run, key, node), w.app.engineAPI, "POST", "/refunds", `{"amount":41}`, "Idempotency-Key", idem)
			return code, b
		}
		if code, b := send(live, fl.KeyKindUndo, "a", "undo-while-running"); code != 422 || !strings.Contains(b, "run_not_running") {
			t.Fatalf("an undo key while the run runs: %d %s", code, b)
		}
		// a run that compensates with its plan, held at its first undo
		eventually(t, "the step is done", func() bool {
			rows := w.stepRows(run, "a")
			return len(rows) == 1 && rows[0]["status"] == fl.StepCompleted
		})
		w.move(run, "compensate")
		select {
		case <-held:
		case <-time.After(pgtest.Patience):
			t.Fatal("the undo was not sent")
		}
		for _, c := range []struct{ key, node string }{{fl.KeyKindForward, "zzz"}, {fl.KeyKindUndo, "zzz"}} { // the plan is made: no forward call, no undo of a step it has not
			if code, b := send(run, c.key, c.node, "late-"+c.key); code != 422 || !strings.Contains(b, "run_not_running") {
				t.Errorf("%s of %s while the plan is made: %d %s", c.key, c.node, code, b)
			}
		}
		if w.liveRefunds(41) != 0 {
			t.Errorf("a refused token made a refund: %v", w.refunds())
		}
		// nothing was kept under those keys: each, sent again under a token that takes it, is applied (the undo of the step of the plan; a forward call of the run that runs)
		if code, b := send(run, fl.KeyKindUndo, "a", "undo-while-running"); code != 201 {
			t.Errorf("the key of the refused undo under a token that takes it: %d %s", code, b)
		}
		if code, b := send(live, fl.KeyKindForward, "zzz", "late-"+fl.KeyKindForward); code != 201 {
			t.Errorf("the key of the refused forward call under a token that takes it: %d %s", code, b)
		}
		close(release)
		w.until(run, fl.RunCompensated)
		if w.liveRefunds(41) != 2 {
			t.Errorf("the two sends that were taken made %d refunds: %v", w.liveRefunds(41), w.refunds())
		}
	})
}

// Parked is a resource whose create can be held inside its transaction, to see what the transaction of an operation keeps from the run.
type Parked struct{ Schema }

func (Parked) Fields() []Field { return []Field{String("note").MaxLen(20).Default("")} }

// ledgerHold, while set, makes the create of a ledger whose note is "hold" wait inside its transaction: it says it is there and waits to be let go.
var ledgerHold struct {
	sync.Mutex
	in, out chan struct{}
}

func (Parked) Hook() Hook {
	return func(_ context.Context, req Request, rec map[string]any) error {
		if req.Op == OpCreate && rec["note"] == "hold" {
			ledgerHold.Lock()
			in, out := ledgerHold.in, ledgerHold.out
			ledgerHold.Unlock()
			if in != nil {
				close(in)
				<-out
			}
		}
		return nil
	}
}

func init() { rowsOf[reflect.TypeOf(Parked{})] = "[" + allowRow + "]" }

// TestCompensateRefusedWhileACallIsInFlight: a call in flight was stamped sent before it left, so a compensate asked while it is held inside its
// transaction is refused (outcome_unknown, FlowSettle); once the call is answered, compensate plans it: the step is completed and its undo is the
// plan. Nothing the call made is left out of the plan. The order of a move against a call's transaction (FOR SHARE) is held by TestPauseVsSend.
// Law: FlowSettle.compensate_unknown_pays_twice
//
//testhygiene:serial writes ledgerHold, package state other tests share
func TestCompensateRefusedWhileACallIsInFlight(t *testing.T) {
	onPostgres(t, func(t *testing.T, mk appMaker) {
		in, out := make(chan struct{}), make(chan struct{})
		ledgerHold.Lock()
		ledgerHold.in, ledgerHold.out = in, out
		ledgerHold.Unlock()
		t.Cleanup(func() { ledgerHold.Lock(); ledgerHold.in = nil; ledgerHold.Unlock() })
		w := worldOf(t, mk, []Interface{Parked{}}, owned, withOpenFlowRules(), asAnnUnlessOwner)
		a := w.app
		fid, vid := w.flow("ledger", defOf(`{"stepId":"lg","operationId":"create_parked","requestBody":{"note":"hold"},"outputs":{"rid":"$response.body#/id"},`+
			`"compensate":{"operationId":"delete_parked","parameters":{"id":"$steps.lg.rid"}}}`, `{"stepId":"hold","delay":"1h"}`))
		activate(t, a, "", Parked{}, refundRows(fid))
		run := w.start(fid, vid, "bob", "", "k1")
		select {
		case <-in:
		case <-time.After(pgtest.Patience):
			t.Fatal("the call did not reach its transaction")
		}
		done := make(chan int, 1)
		go func() { done <- w.move(run, "compensate") }()
		var code int
		select {
		case code = <-done:
			close(out)
		case <-time.After(700 * time.Millisecond): // it may wait for the call's transaction: its answer is the same
			close(out)
			code = <-done
		}
		if code != 422 {
			t.Fatalf("compensate over a call in flight: %d", code)
		}
		eventually(t, "the call is answered", func() bool {
			rows := w.stepRows(run, "lg")
			return len(rows) == 1 && rows[0]["status"] == fl.StepCompleted
		})
		w.mustMove(run, "compensate")
		w.until(run, fl.RunCompensated)
		if rows := w.stepRows(run, "lg"); len(rows) != 1 || rows[0]["status"] != fl.StepCompensated {
			t.Errorf("the step the call made: %v", rows)
		}
		_, page := w.call("GET", "/parkeds", "")
		if items, _ := page["items"].([]any); len(items) != 0 {
			t.Errorf("the ledger the call made was not undone: %v", items)
		}
	})
}

// ---- flow_compensate_nothing ----

// `compensate` with nothing to undo (docs/flow.md "Compensate"): a run in which no step that declares `compensate` was sent or applied is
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

// TestCompensateCompletedStepWithNoUndoIsNoTarget: a step that completed and declares no compensate is no target: compensate is 422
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

// ---- flow_incident_why ----

// An incident run says why (docs/flow.md, "An incident"): the run keeps the step it stopped at (node) and the code (why), and a call refused before
// it was sent leaves a failed row of its step.

// noReadsRows lets a person do everything and the flow make and pay, but never read: its read of the record of a call is refused.
func noReadsRows(grant string) string {
	return `[{"key":"people","when":{"field":"$request.kind","eq":"person"},"then":{"effect":"allow"}},` +
		`{"key":"flow","when":{"all":[{"field":"$actor.id","eq":"` + grant + `"},{"field":"$request.action","in":["create","pay"]}]},"then":{"effect":"allow"}}]`
}

// refusedRow is the one failed row a call refused before it was sent leaves, with its code and no effect.
func refusedRow(t *testing.T, w *flowWorld, run, node, code string) {
	t.Helper()
	rows := w.stepRows(run, node)
	if len(rows) != 1 || rows[0]["status"] != fl.StepFailed || rows[0]["try"] != float64(1) || codeOf(rows[0]) != code {
		t.Fatalf("the rows of %s: %v, want one failed row with %s", node, rows, code)
	}
	if out, _ := rows[0]["outcome"].(map[string]any); len(out) != 1 || out["no"].(map[string]any)["status"] == nil {
		t.Errorf("the outcome keeps %v", out)
	}
}

func says(t *testing.T, w *flowWorld, run, node, why string) {
	t.Helper()
	if r := w.run(run); r["status"] != fl.RunIncident || r["node"] != nilIfEmpty(node) || r["incident_code"] != why {
		t.Errorf("the run says %v at %v (status %v), want %s at %q", r["incident_code"], r["node"], r["status"], why, node)
	}
}

func nilIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// TestIncidentNotAllowedSaysWhy (the trial's Case B): the rules refuse the call: the run is an incident at the step with why not_allowed, the step has
// ONE failed row, try 1, and nothing was sent. The retry clears both, makes try 2 (the failed row stays), and with the rules restored the run is done.
func TestIncidentNotAllowedSaysWhy(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		w.rows("")
		fid, vid := w.flow("refund", defOf(mkStep))
		run := w.start(fid, vid, "bob", "", "k1")
		if got := w.ends(run); got != fl.RunIncident {
			t.Fatalf("%s", got)
		}
		says(t, w, run, "mk", fl.IncidentNotAllowed)
		refusedRow(t, w, run, "mk", fl.IncidentNotAllowed)
		if n := len(w.refunds()); n != 0 {
			t.Errorf("%d refunds were made", n)
		}
		w.rows(fid)
		if code := w.move(run, "retry"); code != 200 {
			t.Fatalf("retry: %d", code)
		}
		eventually(t, "the run is done", func() bool { return w.run(run)["status"] == fl.RunCompleted })
		rows := w.stepRows(run, "mk")
		if len(rows) != 2 || rows[0]["status"] != fl.StepFailed || rows[1]["try"] != float64(2) || rows[1]["status"] != fl.StepCompleted {
			t.Errorf("the rows of the step: %v", rows)
		}
		if r := w.run(run); r["node"] != nil || r["incident_code"] != nil {
			t.Errorf("the retry left %v at %v", r["incident_code"], r["node"])
		}
	})
}

// TestIncidentReadRefusedSaysWhy: the account of the run may not read the record the call acts on: why is read_refused, one failed row, nothing sent.
func TestIncidentReadRefusedSaysWhy(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		id := w.make("/refunds", `{"amount":40}`)
		fid, vid := w.flow("refund", defOf(payStep(id)))
		activate(t, w.app, "", Refund{}, noReadsRows(fid))
		run := w.start(fid, vid, "bob", "", "k1")
		if got := w.ends(run); got != fl.RunIncident {
			t.Fatalf("%s: %v", got, w.steps(run))
		}
		says(t, w, run, "pay", fl.IncidentReadRefused)
		refusedRow(t, w, run, "pay", fl.IncidentReadRefused)
		if _, m := w.call("GET", "/refunds/"+id, ""); m["status"] != "open" {
			t.Errorf("the refund is %v", m["status"])
		}
	})
}

// TestIncidentOfASentRefusalSaysItsCode: a call that was sent and refused 409 precondition_failed, with no `expect`: why is that code.
func TestIncidentOfASentRefusalSaysItsCode(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		tapPay(t, http.StatusConflict, "precondition_failed")
		w := newFlowWorld(t, mk)
		fid, vid := w.flow("refund", defT(stepMk, stepPayMk))
		w.rows(fid)
		run := w.startIn(map[string]any{"amount": 1}, fid, vid, "bob", "", "k1")
		if got := w.ends(run); got != fl.RunIncident {
			t.Fatalf("%s: %v", got, w.steps(run))
		}
		says(t, w, run, "pay", "precondition_failed")
		if statusOf(w, run, "mk") != fl.StepCompleted {
			t.Errorf("rows %v", w.steps(run))
		}
	})
}

// TestIncidentOfTheEnginesOwnReasons: a `when`, a value and an `end` that cannot be computed say their constant and the step.
func TestIncidentOfTheEnginesOwnReasons(t *testing.T) {
	t.Parallel()
	look := `{"stepId":"look","when":{"field":"$steps.hold.hs","eq":"open"},"operationId":"create_refund","requestBody":{"amount":3}}`
	pay := `{"stepId":"pay","operationId":"pay_refund","parameters":{"id":"$steps.hold.hid"}}`
	fin := `{"stepId":"fin","operationId":"create_refund","requestBody":{"amount":3},"end":{"field":"$steps.hold.hs","eq":"open"}}`
	for _, c := range []struct{ name, def, node, why string }{
		{"when", defT(stepHold, look), "look", fl.IncidentWhen},
		{"value", defT(stepHold, pay), "pay", fl.IncidentValue},
		{"end", defT(stepHold, fin), "fin", fl.IncidentEnd},
	} {
		t.Run(c.name, func(t *testing.T) {
			onPostgres(t, func(t *testing.T, mk appMaker) {
				w := newFlowWorld(t, mk)
				fid, vid := w.flow("refund", c.def)
				w.rows(fid)
				run := w.startIn(map[string]any{"amount": 50}, fid, vid, "bob", "", "k1")
				if got := w.ends(run); got != fl.RunIncident {
					t.Fatalf("%s: %v", got, w.steps(run))
				}
				says(t, w, run, c.node, c.why)
			})
		})
	}
}

// TestIncidentOfTheDriverHasNoNode: a driver that panics for a run makes it an incident with why driver and no step.
func TestIncidentOfTheDriverHasNoNode(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		tap(t, func(next http.Handler, w http.ResponseWriter, r *http.Request) {
			if r.Method == "GET" && strings.HasPrefix(r.URL.Path, "/flow_steps") {
				panic("the driver fails")
			}
			next.ServeHTTP(w, r)
		})
		w := newFlowWorld(t, mk)
		fid, vid := w.flow("refund", defOf(mkStep))
		w.rows(fid)
		run := w.start(fid, vid, "bob", "", "k1")
		if got := w.ends(run); got != fl.RunIncident {
			t.Fatalf("%s", got)
		}
		says(t, w, run, "", fl.IncidentDriver)
	})
}

// TestARefusedCallIsNeverKept: a save refuses `expect` of a code of a call refused before it was sent (the list of codes a step may expect is closed),
// and a row of such a call is never "kept" whatever `expect` lists, so a flow never walks past a call the rules refused.
func TestARefusedCallIsNeverKept(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		fid := w.make("/flows", `{"name":"refund"}`)
		body := `{"flow_id":"` + fid + `","definition":` + defOf(`{"stepId":"mk","operationId":"create_refund","requestBody":{"amount":40},"expect":["not_allowed"]}`) + `}`
		if code, m := w.call("POST", "/flow_versions", body); code != 422 || !strings.Contains(toJSON(m), "bad_code") {
			t.Errorf("a save that expects not_allowed: %d %v", code, m)
		}
		for _, gone := range []string{"stale_record", "not_dead"} { // core no longer answers either, so a step may not expect it
			if code, m := w.call("POST", "/flow_versions", strings.Replace(body, "not_allowed", gone, 1)); code != 422 || !strings.Contains(toJSON(m), "bad_code") {
				t.Errorf("a save that expects %s: %d %v", gone, code, m)
			}
		}
	}) // a row of such a call is never kept: internal/flow TestARefusedCallIsNeverKept
}

// TestNoClientWritesWhyOrNode: a patch or a move that writes node or why is refused; the engine's rows are the only writer.
func TestNoClientWritesWhyOrNode(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		w.rows("")
		fid, vid := w.flow("refund", defOf(mkStep))
		run := w.start(fid, vid, "bob", "", "k1")
		if got := w.ends(run); got != fl.RunIncident {
			t.Fatalf("%s", got)
		}
		for _, body := range []string{`{"incident_code":"mine"}`, `{"node":"elsewhere"}`} {
			if code, _ := w.call("PATCH", "/flow_runs/"+run, body, "If-Match", w.etag("/flow_runs/"+run), "Content-Type", "application/merge-patch+json"); code < 400 {
				t.Errorf("patch %s: %d", body, code)
			}
		}
		says(t, w, run, "mk", fl.IncidentNotAllowed)
	})
}

// TestTerminateKeepsWhy: a terminated run keeps the pair, the record of why it ended.
func TestTerminateKeepsWhy(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		w.rows("")
		fid, vid := w.flow("refund", defOf(mkStep))
		run := w.start(fid, vid, "bob", "", "k1")
		if got := w.ends(run); got != fl.RunIncident {
			t.Fatalf("%s", got)
		}
		if code := w.move(run, "terminate"); code != 200 {
			t.Fatalf("terminate: %d", code)
		}
		if r := w.run(run); r["status"] != fl.RunTerminated || r["node"] != "mk" || r["incident_code"] != fl.IncidentNotAllowed {
			t.Errorf("the terminated run: %v", r)
		}
	})
}

// TestStepHookAdmitsOnlyTheRefusalCodes: the engine may make a failed row of a call refused before it was sent; a failed create with any other code, or
// with a code of the list and no status, is refused.
func TestStepHookAdmitsOnlyTheRefusalCodes(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		fid, vid := w.flow("refund", defOf(mkStep))
		tuneOf(t).FlowStopped.Store(true)
		t.Cleanup(func() { tuneOf(t).FlowStopped.Store(false) })
		run := w.start(fid, vid, "bob", "", "k1")
		ctx := w.app.carry(t.Context())
		for i, c := range []struct {
			no   string
			want int
		}{
			{`{"status":403,"code":"not_allowed"}`, 201},
			{`{"status":403,"code":"anything_else"}`, 422},
			{`{"code":"not_allowed"}`, 422},
			{`{"status":403,"code":"not_allowed","note":"x"}`, 422},
			// the row of the target's table that refused, and the match's mark with it
			{`{"status":403,"code":"not_allowed","row":"locked"}`, 201},
			{`{"status":403,"code":"not_allowed","row":"locked","expected":true}`, 201},
			{`{"status":403,"code":"not_allowed","row":"locked","row_title":"Đã khóa","expected":true}`, 201},
			{`{"status":403,"code":"not_allowed","row":"locked","row_title":""}`, 422},
			{`{"status":403,"code":"not_allowed","row":"locked","row_title":7}`, 422},
			{`{"status":403,"code":"not_allowed","row_title":"Đã khóa"}`, 422},
			{`{"status":403,"code":"read_refused","row":"locked"}`, 422},
			{`{"status":403,"code":"not_allowed","row":""}`, 422},
			{`{"status":403,"code":"not_allowed","expected":true}`, 422},
			{`{"status":403,"code":"not_allowed","row":"locked","expected":false}`, 422},
		} {
			body := `{"flow_run_id":"` + run + `","node":"mk","try":` + itoa(i+1) + `,"status":"failed","outcome":{"no":` + c.no + `},` + decidedNow + `}`
			if code, _, b := apiReq(ctx, w.app.engineAPI, "POST", "/flow_steps", body); code != c.want {
				t.Errorf("%s: %d %s, want %d", c.no, code, b, c.want)
			}
		}
	})
}

// ---- flow_pause ----

// quickOutbox makes the runner of the outbox look for rows every 20 milliseconds, so that a row that is due is delivered at once.
func quickOutbox(t *testing.T) {
	t.Helper()
	old := tuneOf(t).tuneOutbox.Load()
	tune(t, func(r *outbox.Runner) { r.Poll = 20 * time.Millisecond })
	t.Cleanup(func() { tuneOf(t).tuneOutbox.Store(old) })
}

// The pause and the resume of a run, also one that waits: a paused run sends nothing and settles nothing, and resume goes on from the rows.

// waiting makes a run of a flow that waits for a refund (made here) to be paid, and answers both once the wait is made.
func waiting(t *testing.T, w *flowWorld, timeout string) (rec, run string) {
	t.Helper()
	rec = w.refund(`{"amount":100}`)
	_, run = w.waitOn(waitDef(paidUntil, timeout), rec)
	eventually(t, "the run waits", func() bool { return w.waitStatus(run) == fl.WaitWaiting })
	return rec, run
}

// mustMove asks the move of the run and fails the test when it is refused.
func (w *flowWorld) mustMove(run, name string) {
	w.t.Helper()
	if code := w.move(run, name); code != 200 {
		w.t.Fatalf("%s: %d", name, code)
	}
}

// moveRows notes the outbox rows the handler is given for the moves of runs (one row, whatever the number of its deliveries) by the name of the move.
func moveRows(t *testing.T) func() map[string]int {
	t.Helper()
	was := tuneOf(t).tuneOutbox.Load()
	var mu sync.Mutex
	rows := map[string]string{} // the id of the row (the event) to its move
	tune(t, func(r *outbox.Runner) {
		if was != nil {
			(*was)(r)
		}
		deliver := r.Handle
		r.Handle = func(ctx context.Context, m model.Message) error {
			if m.Resource == model.ResFlowRun && m.Action != "" {
				mu.Lock()
				rows[m.ID] = m.Action
				mu.Unlock()
			}
			return deliver(ctx, m)
		}
	})

	t.Cleanup(func() { tuneOf(t).tuneOutbox.Store(was) })
	return func() map[string]int {
		mu.Lock()
		defer mu.Unlock()
		out := map[string]int{}
		for _, move := range rows {
			out[move]++
		}
		return out
	}
}

// hideWakes makes the lookup of the waits of a written record (the wake) find none, so that only the run's own poll settles a wait.
func hideWakes(t *testing.T) {
	tap(t, func(next http.Handler, wr http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" && r.URL.Path == "/flow_waits" && r.URL.Query().Get("record_id") != "" {
			wr.Header().Set("Content-Type", "application/json")
			_, _ = wr.Write([]byte(`{"items":[]}`))
			return
		}
		next.ServeHTTP(wr, r)
	})
}

// TestPauseWhileWaiting: a run that waits is paused; the approval that comes meanwhile settles nothing (the wait stays waiting); resume settles it
// from the stored state and the step after the wait is sent once.
func TestPauseWhileWaiting(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		quickPoll(t)
		quickOutbox(t)
		moves := moveRows(t)
		w := newFlowWorld(t, mk)
		rec, run := waiting(t, w, "1h")
		w.mustMove(run, "pause")
		if r := w.run(run); r["status"] != fl.RunPaused || r["paused_at"] == nil {
			t.Fatalf("the paused run: %v", r)
		}
		w.pay(rec)
		time.Sleep(600 * time.Millisecond) // the wake and several polls
		if w.waitStatus(run) != fl.WaitWaiting || w.run(run)["status"] != fl.RunPaused || len(w.steps(run)) != 0 || w.effects() != 0 {
			t.Fatalf("a paused run settled: the wait %v, the run %v, steps %v, %d effects", w.waits(run), w.run(run)["status"], w.steps(run), w.effects())
		}
		w.mustMove(run, "resume")
		if r := w.run(run); r["paused_at"] != nil {
			t.Errorf("resume keeps paused_at: %v", r["paused_at"])
		}
		if got := w.ends(run); got != fl.RunCompleted {
			t.Fatalf("%s: %v %v", got, w.steps(run), w.waits(run))
		}
		if ws := w.waits(run); len(ws) != 1 || ws[0]["status"] != fl.WaitMatched || w.effects() != 1 {
			t.Errorf("the wait %v, %d effects", ws, w.effects())
		}
		if got := moves(); got[fl.ActionResume] != 1 || got[fl.ActionPause] != 0 { // a resume leaves one row to drive the run from; a pause leaves none
			t.Errorf("the rows of the moves: %v", got)
		}
	})
}

// TestPauseVsSend (witness pause_send_resume_once): a pause that commits before the send reaches the operation's transaction, while it is in it, or
// after it, leaves the effect made once whatever the order: a send that meets the paused run is refused, kept as no answer, and sent again under the
// same Idempotency-Key after resume.
//
//testhygiene:serial writes ledgerHold, package state other tests share
func TestPauseVsSend(t *testing.T) {
	for _, c := range []struct {
		at     string
		before int // the effects while the run is paused
		sends  int
	}{{"before the operation", 0, 2}, {"after the operation", 1, 1}} {
		t.Run(c.at, func(t *testing.T) {
			onPostgres(t, func(t *testing.T, mk appMaker) {
				quickPoll(t)
				var mu sync.Mutex
				var run string
				var world *flowWorld
				var fired bool
				var keys []string
				tap(t, func(next http.Handler, wr http.ResponseWriter, r *http.Request) {
					if r.Method != "POST" || r.URL.Path != "/refunds" {
						next.ServeHTTP(wr, r)
						return
					}
					mu.Lock()
					keys = append(keys, r.Header.Get("Idempotency-Key"))
					first := !fired
					fired = true
					id, w := run, world
					mu.Unlock()
					if first && c.at == "before the operation" {
						w.mustMove(id, "pause")
					}
					next.ServeHTTP(wr, r)
					if first && c.at == "after the operation" {
						w.mustMove(id, "pause")
					}
				})
				w := newFlowWorld(t, mk)
				rec := w.refund(`{"amount":100}`)
				_, id := w.waitOn(waitDef(paidUntil, "1h"), rec)
				mu.Lock()
				run, world = id, w
				mu.Unlock()
				eventually(t, "the run waits", func() bool { return w.waitStatus(id) == fl.WaitWaiting })
				w.pay(rec)
				w.until(id, fl.RunPaused)
				time.Sleep(600 * time.Millisecond)
				if n := w.effects(); n != c.before {
					t.Errorf("%d effects while paused, want %d", n, c.before)
				}
				rows := w.stepRows(id, "mk")
				if len(rows) != 1 || (c.before == 0) != (rows[0]["outcome"] == nil) {
					t.Errorf("the step row: %v", rows)
				}
				w.mustMove(id, "resume")
				w.until(id, fl.RunCompleted)
				if n := w.effects(); n != 1 {
					t.Errorf("%d effects after resume", n)
				}
				mu.Lock()
				defer mu.Unlock()
				if len(keys) != c.sends || keys[0] != id+":mk:1" || keys[len(keys)-1] != keys[0] {
					t.Errorf("the keys of the sends: %v", keys)
				}
			})
		})
	}
	t.Run("during the operation", func(t *testing.T) {
		onPostgres(t, func(t *testing.T, mk appMaker) {
			in, out := make(chan struct{}), make(chan struct{})
			ledgerHold.Lock()
			ledgerHold.in, ledgerHold.out = in, out
			ledgerHold.Unlock()
			t.Cleanup(func() { ledgerHold.Lock(); ledgerHold.in = nil; ledgerHold.Unlock() })
			var kmu sync.Mutex
			var sentKeys []string
			tap(t, func(next http.Handler, wr http.ResponseWriter, r *http.Request) {
				if r.Method == "POST" && r.URL.Path == "/parkeds" {
					kmu.Lock()
					sentKeys = append(sentKeys, r.Header.Get("Idempotency-Key"))
					kmu.Unlock()
				}
				next.ServeHTTP(wr, r)
			})
			w := worldOf(t, mk, []Interface{Parked{}}, owned, withOpenFlowRules(), asAnnUnlessOwner)
			a := w.app
			fid, vid := w.flow("ledger", defOf(`{"stepId":"lg","operationId":"create_parked","requestBody":{"note":"hold"},"outputs":{"pid":"$response.body#/id"}}`))
			activate(t, a, "", Parked{}, refundRows(fid))
			run := w.start(fid, vid, "bob", "", "k1")
			select {
			case <-in:
			case <-time.After(pgtest.Patience):
				t.Fatal("the call did not reach its transaction")
			}
			done := make(chan int, 1)
			go func() { done <- w.move(run, "pause") }()
			var code int
			blocked := false
			select {
			case code = <-done:
			case <-time.After(700 * time.Millisecond):
				blocked = true
			}
			if strings.HasSuffix(t.Name(), "postgres") && !blocked {
				t.Errorf("the pause did not wait for the call that reads the run")
			}
			close(out)
			if blocked {
				code = <-done
			}
			if code != 200 {
				t.Fatalf("pause: %d", code)
			}
			w.until(run, fl.RunPaused)
			eventually(t, "the step is answered", func() bool { r := w.stepRows(run, "lg"); return len(r) == 1 && r[0]["status"] == fl.StepCompleted })
			ledgers := func() int {
				_, page := w.call("GET", "/parkeds", "")
				items, _ := page["items"].([]any)
				return len(items)
			}
			if n := ledgers(); n != 1 {
				t.Errorf("%d ledgers while paused", n)
			}
			// the answer of the call that was in the operation when the pause came is the one the step keeps, under the key of the step
			_, page := w.call("GET", "/parkeds", "")
			made, _ := page["items"].([]any)
			kept := w.stepRows(run, "lg")
			if len(made) != 1 || len(kept) != 1 || !strings.Contains(mustJSON(kept[0]["outcome"]), made[0].(map[string]any)["id"].(string)) {
				t.Errorf("the step keeps %v, the ledger is %v", kept, made)
			}
			w.mustMove(run, "resume")
			w.until(run, fl.RunCompleted)
			if n := ledgers(); n != 1 {
				t.Errorf("%d ledgers after resume", n)
			}
			kmu.Lock()
			defer kmu.Unlock()
			if len(sentKeys) != 1 || sentKeys[0] != run+":lg:1" {
				t.Errorf("the keys of the sends: %v", sentKeys)
			}
		})
	})
}

// TestPauseVsTimer: the wake of an approval and the polls that come while the run is paused settle nothing, and no row of the run is asked again:
// after the one pending look, the driver reads the run no more (the wait's own row looks at the wait alone).
func TestPauseVsTimer(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		quickPoll(t)
		quickOutbox(t)
		tuneOf(t).FlowPoll.Set(100 * time.Millisecond) // a row that asked to be delivered again would be, within the window
		t.Cleanup(func() { tuneOf(t).FlowPoll.Set(0) })
		var mu sync.Mutex
		var run string
		reads := 0
		tap(t, func(next http.Handler, wr http.ResponseWriter, r *http.Request) {
			mu.Lock()
			if r.Method == "GET" && run != "" && r.URL.Path == "/flow_runs/"+run {
				reads++
			}
			mu.Unlock()
			next.ServeHTTP(wr, r)
		})
		w := newFlowWorld(t, mk)
		rec, id := waiting(t, w, "1h")
		mu.Lock()
		run = id
		mu.Unlock()
		w.mustMove(id, "pause")
		w.pay(rec) // a wake
		time.Sleep(400 * time.Millisecond)
		mu.Lock()
		n0 := reads
		mu.Unlock()
		time.Sleep(600 * time.Millisecond) // six polls, had the row been asked again
		mu.Lock()
		n1 := reads
		mu.Unlock()
		if n1 != n0 {
			t.Errorf("the run was read %d times more while paused", n1-n0)
		}
		if w.waitStatus(id) != fl.WaitWaiting || w.run(id)["status"] != fl.RunPaused || len(w.steps(id)) != 0 {
			t.Errorf("the wait %v, the run %v, steps %v", w.waits(id), w.run(id)["status"], w.steps(id))
		}
	})
}

// TestResumePastDeadline: a wait whose deadline passed while the run was paused is not timed out by the pause: at resume the record decides, as it is
// then. Not approved: timeout and the incident wait_timeout. Approved while paused: matched, whatever the clock says.
func TestResumePastDeadline(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name    string
		approve bool
		ends    string
		wait    string
	}{{"not approved", false, fl.RunIncident, fl.WaitTimedOut}, {"approved while paused", true, fl.RunCompleted, fl.WaitMatched}} {
		t.Run(c.name, func(t *testing.T) {
			onPostgres(t, func(t *testing.T, mk appMaker) {
				quickPoll(t)
				w := newFlowWorld(t, mk)
				rec, run := waiting(t, w, "1s")
				w.mustMove(run, "pause")
				if c.approve {
					w.pay(rec)
				}
				waitUntil(t, time.Now().Add(time.Second)) // the deadline of the wait (1s from when it was made) has passed
				w.quiet()
				if w.waitStatus(run) != fl.WaitWaiting || w.run(run)["status"] != fl.RunPaused {
					t.Fatalf("the wait %v, the run %v", w.waits(run), w.run(run)["status"])
				}
				w.mustMove(run, "resume")
				if got := w.ends(run); got != c.ends || w.waitStatus(run) != c.wait {
					t.Fatalf("%s, the wait %v", got, w.waits(run))
				}
				if c.ends == fl.RunIncident && codeOf(w.steps(run)["approval"]) != fl.IncidentWaitTimeout {
					t.Errorf("the steps %v", w.steps(run))
				}
			})
		})
	}
}

// TestResumeKeepsWaiting: a pause keeps the stored end of a wait: after resume the wait goes on with the deadline
// it had, and the wait's own row looks again at min(deadline, t0 + k·P), so with a P longer than the wait the incident comes at the deadline, not P
// after the resume.
func TestResumeKeepsWaiting(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		const p = time.Minute
		tuneOf(t).FlowWaitPoll.Set(p)
		t.Cleanup(func() { tuneOf(t).FlowWaitPoll.Set(0) })
		w := newFlowWorld(t, mk)
		_, run := waiting(t, w, "5s") // long enough that the resume below comes before the deadline on a loaded machine
		d0 := w.waits(run)[0]["deadline"]
		w.mustMove(run, "pause")
		time.Sleep(500 * time.Millisecond)
		w.mustMove(run, "resume")
		resumed := time.Now()
		if ws := w.waits(run); len(ws) != 1 || ws[0]["deadline"] != d0 || ws[0]["status"] != fl.WaitWaiting || w.run(run)["status"] != fl.RunRunning {
			t.Fatalf("after resume: the waits %v (deadline was %v), the run %v", ws, d0, w.run(run)["status"])
		}
		if got := w.ends(run); got != fl.RunIncident || w.waitStatus(run) != fl.WaitTimedOut {
			t.Fatalf("%s, the wait %v", got, w.waits(run))
		}
		if d := time.Since(resumed); d >= p/2 {
			t.Errorf("the wait ended %v after the resume: its deadline was 5s after it was made, the poll is %v", d, p)
		}
	})
}

// TestResumeWhileOwnRowLooks: the wait's own row looks while the run is paused and, its deadline ahead, settles nothing and asks to look again; no
// wake finds the wait (the lookup of the wake finds none), so the approval that comes after the resume is settled by that row within P.
func TestResumeWhileOwnRowLooks(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		tuneOf(t).FlowWaitPoll.Set(300 * time.Millisecond)
		t.Cleanup(func() { tuneOf(t).FlowWaitPoll.Set(0) })
		quickOutbox(t)
		hideWakes(t)
		w := newFlowWorld(t, mk)
		rec, run := waiting(t, w, "1h")
		w.mustMove(run, "pause")
		waitUntil(t, time.Now().Add(300*time.Millisecond)) // the wait's own row has come due while the run is paused ...
		w.quiet()                                          // ... and its look settled nothing and asked to look again, P later
		w.mustMove(run, "resume")
		time.Sleep(200 * time.Millisecond)
		w.pay(rec)
		if got := w.ends(run); got != fl.RunCompleted || w.effects() != 1 {
			t.Fatalf("%s: %v %v, %d effects", got, w.steps(run), w.waits(run), w.effects())
		}
	})
}

// TestPauseKeepsDeadline: a pause and a resume write nothing to the wait: its deadline and its kind are what they were, for a wait that has a
// duration (a pause keeps the stored end) and for one that has an instant.
func TestPauseKeepsDeadline(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{fl.DeadlineDuration, fl.DeadlineInstant} {
		t.Run(kind, func(t *testing.T) { pauseKeepsDeadline(t, kind) })
	}
}

func pauseKeepsDeadline(t *testing.T, kind string) {
	onPostgres(t, func(t *testing.T, mk appMaker) {
		quickPoll(t)
		var w *flowWorld
		var run string
		if kind == fl.DeadlineDuration {
			w = newFlowWorld(t, mk)
			_, run = waiting(t, w, "1h")
		} else {
			w = deadlineWorld(t, mk)
			_, run, _ = w.promiseRun(promiseWait(`,"deadline":"$input.promised_at"`), `{"note":"x","promised_at":"`+fromNow(time.Hour)+`"}`)
			eventually(t, "the run waits", func() bool { return w.waitStatus(run) == fl.WaitWaiting })
		}
		before := w.waits(run)[0]
		w.mustMove(run, "pause")
		if now := w.waits(run)[0]; !reflect.DeepEqual(now, before) {
			t.Errorf("the pause changed the wait: %v, was %v", now, before)
		}
		time.Sleep(300 * time.Millisecond)
		w.mustMove(run, "resume")
		time.Sleep(300 * time.Millisecond)
		if now := w.waits(run)[0]; now["deadline"] != before["deadline"] || now["deadline_kind"] != kind || now["version"] != before["version"] {
			t.Errorf("the wait after resume: %v, was %v", now, before)
		}
	})
}

// TestResumeDueDelay (FlowMoves2 `paused_sends_nothing`): the delay of a run that came due while it was paused ends at resume (its timer is the instant
// of its row), and nothing was sent while paused. The pause commits after the driver read the run running and before its write of the end of the delay
// (the tap holds that write until the pause is in): the write meets the paused run and ends nothing. Mutant: the run's status check of delayOver
// (internal/flow/steps.go) removed ends the delay while paused.
func TestResumeDueDelay(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		at, release := make(chan struct{}), make(chan struct{})
		var held sync.Once
		tap(t, func(next http.Handler, wr http.ResponseWriter, r *http.Request) {
			if r.Method == "PATCH" && strings.HasPrefix(r.URL.Path, "/flow_steps/") { // the first is the end of the delay: the driver read the run running
				held.Do(func() { close(at); <-release })
			}
			next.ServeHTTP(wr, r)
		})
		w := newFlowWorld(t, mk)
		free := sync.OnceFunc(func() { close(release) })
		t.Cleanup(free) // before the app stops: a test that fails early never leaves the driver held
		fid, vid := w.flow("slow", defOf(delayed, mkStep))
		w.rows(fid)
		run := w.start(fid, vid, "bob", "", "k1")
		select {
		case <-at:
		case <-time.After(pgtest.Patience):
			t.Fatal("the driver did not come to the end of the delay")
		}
		w.mustMove(run, "pause")
		free()
		w.quiet()
		if w.run(run)["status"] != fl.RunPaused || w.effects() != 0 || w.stepRows(run, "wait")[0]["status"] != fl.StepActive || len(w.stepRows(run, "mk")) != 0 {
			t.Fatalf("a paused run went on: %v %v", w.run(run)["status"], w.steps(run))
		}
		w.mustMove(run, "resume")
		if got := w.ends(run); got != fl.RunCompleted || w.effects() != 1 {
			t.Fatalf("%s: %v, %d effects", got, w.steps(run), w.effects())
		}
	})
}

// TestTerminateFromPaused: terminate of a paused run that waits ends it and cancels its wait in the same write; neither a later approval nor a resume
// changes anything.
func TestTerminateFromPaused(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		quickPoll(t)
		w := newFlowWorld(t, mk)
		rec, run := waiting(t, w, "1h")
		w.mustMove(run, "pause")
		w.mustMove(run, "terminate")
		if got, ws := w.run(run)["status"], w.waitStatus(run); got != fl.RunTerminated || ws != fl.WaitCancelled {
			t.Fatalf("the run is %v, its wait %v", got, ws)
		}
		w.pay(rec)
		if code := w.move(run, "resume"); code != 422 { // the hook refuses a status no move leads to: see TestPauseRefusedStates
			t.Errorf("resume of a terminated run: %d", code)
		}
		time.Sleep(600 * time.Millisecond)
		if got, ws := w.run(run)["status"], w.waitStatus(run); got != fl.RunTerminated || ws != fl.WaitCancelled || len(w.steps(run)) != 0 || w.effects() != 0 {
			t.Errorf("a later approval changed the run %v, its wait %v, steps %v, effects %d", got, ws, w.steps(run), w.effects())
		}
	})
}

// TestCompensateFromPaused: compensate of a paused run that waits cancels its wait and undoes the steps before it once.
func TestCompensateFromPaused(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		quickPoll(t)
		calls, _ := tapDeletes(t, false)
		w := newFlowWorld(t, mk)
		_, run := flowAcrossWait(w)
		eventually(t, "the run waits", func() bool { return w.waitStatus(run) == fl.WaitWaiting })
		w.mustMove(run, "pause")
		w.mustMove(run, "compensate")
		if ws := w.waitStatus(run); ws != fl.WaitCancelled {
			t.Fatalf("the wait is %v", ws)
		}
		w.until(run, fl.RunCompensated)
		if got := calls(); len(got) != 1 || got[0].id != w.outputOf(run, "reserve") || w.liveRefunds(1) != 0 {
			t.Errorf("the reservation was released %v times: %v", got, w.refunds())
		}
	})
}

// TestPausedIsLive: a paused run still holds the record of its flow: a second trigger makes no run; the record is free once the run is terminated.
func TestPausedIsLive(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		quickPoll(t)
		w := newFlowWorld(t, mk)
		rec := w.refund(`{"amount":100}`)
		fid, vid := w.flow("approve", waitDef(paidUntil, "1h"))
		w.rows(fid)
		in := map[string]any{"id": rec}
		run := w.startIn(in, fid, vid, "bob", rec, "k1")
		eventually(t, "the run waits", func() bool { return w.waitStatus(run) == fl.WaitWaiting })
		w.mustMove(run, "pause")
		if second := w.startIn(in, fid, vid, "bob", rec, "k2"); second != "" {
			t.Fatalf("a second run for the record while the first is paused: %s", second)
		}
		w.mustMove(run, "terminate")
		if third := w.startIn(in, fid, vid, "bob", rec, "k3"); third == "" {
			t.Errorf("the record stays held by a terminated run")
		}
	})
}

// TestPauseResumeScopes: who may pause and who may resume are rows of the table of flow_runs, one for each move: with no row a move is 403. The
// Hook of the run writes paused_at with the move, so the rule is asked for the move and for the plain patch it also is (core's rule for a move
// that changes another field); a row that names the move names `patch` too.
func TestPauseResumeScopes(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newAuthWorld(t, mk)
		fid, vid := w.flow("hold", defOf(`{"stepId":"hold","delay":"1h"}`))
		run := w.start(fid, vid, "bob", "", "k1") // the engine makes it before the table of runs is narrowed
		activate(t, w.app, "", flowRun{}, `[{"key":"reads","when":{"field":"$request.action","in":["get","list"]},"then":{"effect":"allow"}},`+
			`{"key":"eve-pauses","when":{"all":[{"field":"$actor.id","eq":"eve"},{"field":"$request.action","in":["pause","patch"]}]},"then":{"effect":"allow"}},`+
			`{"key":"carol-resumes","when":{"all":[{"field":"$actor.id","eq":"carol"},{"field":"$request.action","in":["resume","patch"]}]},"then":{"effect":"allow"}}]`)
		move := func(who, name string) int {
			code, _, _ := w.as(who, "POST", "/flow_runs/"+run+"/"+name, "", "If-Match", w.etag("/flow_runs/"+run))
			return code
		}
		for _, c := range []struct {
			who, move string
			want      int
		}{{"carol:person", "pause", 403}, {"eve:person", "pause", 200}, {"eve:person", "resume", 403}, {"carol:person", "resume", 200}} {
			if got := move(c.who, c.move); got != c.want {
				t.Errorf("%s asks %s: %d, want %d", c.who, c.move, got, c.want)
			}
		}
	})
}

// TestPatchRowCannotWriteServerFields: a move of a run needs a row for the move and, because its Hook writes paused_at or the try, a row for the plain
// patch too. That patch row opens no field: with it a client cannot write the status (core asks for the move too), the try, the plan, the mark of a
// compensation or paused_at, with a move or without; the body of a move is ignored, and the fields stay what the engine made them. A plain
// patch the row allows meets the Hook first (422: only the engine writes a run), as the guard of a HookSet field answers after the rule.
func TestPatchRowCannotWriteServerFields(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newAuthWorld(t, mk)
		fid, vid := w.flow("hold", defOf(`{"stepId":"hold","delay":"1h"}`))
		run := w.start(fid, vid, "bob", "", "k1")
		by := func(who string, actions string) string {
			return `{"key":"` + who + `","when":{"all":[{"field":"$actor.id","eq":"` + who + `"},{"field":"$request.action","in":[` + actions + `]}]},"then":{"effect":"allow"}}`
		}
		activate(t, w.app, "", flowRun{}, `[{"key":"reads","when":{"field":"$request.action","in":["get","list"]},"then":{"effect":"allow"}},`+
			by("pat", `"patch","update"`)+`,`+by("eve", `"pause","patch"`)+`,`+by("carol", `"resume","patch"`)+`]`)
		path := "/flow_runs/" + run
		write := func(who, method, body string) int {
			kind := "application/merge-patch+json"
			if method == "PUT" {
				kind = "application/json"
			}
			code, _, b := w.as(who+":person", method, path, body, "If-Match", w.etag(path), "Content-Type", kind)
			if code == 200 {
				t.Errorf("%s %s by %s was accepted: %s", method, body, who, b)
			}
			return code
		}
		unchanged := func(status string) {
			t.Helper()
			r := w.run(run)
			if r["status"] != status || r["try"] != float64(1) || r["planned"] != false || r["plan"] != nil || r["compensation_started"] != false || (r["paused_at"] != nil) != (status == fl.RunPaused) {
				t.Errorf("the run is not what the engine made it: %v", r)
			}
		}
		for _, c := range []struct {
			who, method, body string
			want              int
		}{
			{"pat", "PATCH", `{"status":"paused"}`, 403}, {"pat", "PATCH", `{"try":7}`, 422},
			{"pat", "PATCH", `{"paused_at":"2000-01-01T00:00:00Z"}`, 422}, {"pat", "PATCH", `{"planned":true,"plan":["hold"]}`, 422}, {"pat", "PATCH", `{"compensation_started":true}`, 422},
			{"pat", "PUT", `{"status":"running","try":9}`, 422},
			{"eve", "PATCH", `{"status":"paused","try":9}`, 400}, {"eve", "PATCH", `{"status":"paused","paused_at":"2000-01-01T00:00:00Z"}`, 400},
			{"eve", "PATCH", `{"status":"paused","compensation_started":true}`, 400},
		} {
			if got := write(c.who, c.method, c.body); got != c.want {
				t.Errorf("%s %s by %s: %d, want %d", c.method, c.body, c.who, got, c.want)
			}
		}
		unchanged(fl.RunRunning)
		if code, _, b := w.as("eve:person", "POST", path+"/pause", `{"paused_at":"2000-01-01T00:00:00Z","try":5,"compensation_started":true}`, "If-Match", w.etag(path)); code != 400 {
			t.Fatalf("pause with a body: %d %s", code, b)
		}
		unchanged(fl.RunRunning)
		if code, _, b := w.as("eve:person", "POST", path+"/pause", "", "If-Match", w.etag(path)); code != 200 {
			t.Fatalf("pause: %d %s", code, b)
		}
		if r := w.run(run); r["paused_at"] == nil || strings.HasPrefix(r["paused_at"].(string), "2000") {
			t.Errorf("the body of a move set paused_at: %v", r["paused_at"])
		}
		unchanged(fl.RunPaused)
		for _, c := range []struct {
			body string
			want int
		}{{`{"status":"running","paused_at":null,"try":3}`, 400}, {`{"status":"compensating"}`, 403}} {
			if got := write("carol", "PATCH", c.body); got != c.want {
				t.Errorf("PATCH %s by carol: %d, want %d", c.body, got, c.want)
			}
		}
		if got := write("pat", "PATCH", `{"status":"running"}`); got != 403 { // a paused run is not resumed by the row of a patch
			t.Errorf("PATCH status running by pat: %d, want 403", got)
		}
		unchanged(fl.RunPaused)
	})
}

// TestPauseRefusedStates: a run that is not running is not paused, and a run that is not paused is not resumed, never a 409, and the run is as it
// was. Where the write is no declared move (incident to paused) the Hook of the run refuses it, 422 hook_refused, and its fault names the state the
// run is in; where it is another declared move (incident to running is retry) the route's own check does, 400 invalid_record with the fault action_refused.
func TestPauseRefusedStates(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		release := make(chan struct{})
		tap(t, func(next http.Handler, wr http.ResponseWriter, r *http.Request) { // an undo that does not end, so that the run stays compensating
			if r.Method == "DELETE" {
				<-release
			}
			next.ServeHTTP(wr, r)
		})
		t.Cleanup(func() { close(release) })
		paid := w.paidRefund()
		inc, incV := w.flow("inc", defOf(refused(paid)))
		dn, dnV := w.flow("dn", defOf(delayed))
		ps, psV := w.flow("ps", defOf(`{"stepId":"hold","delay":"1h"}`))
		cp, cpV := w.flow("cp", defOf(reserve("a", 1), `{"stepId":"hold","delay":"1h"}`))
		activate(t, w.app, "", Refund{}, `[{"key":"people","when":{"field":"$request.kind","eq":"person"},"then":{"effect":"allow"}},`+
			`{"key":"flows","when":{"field":"$actor.id","in":["`+inc+`","`+cp+`"]},"then":{"effect":"allow"}}]`)
		incident, done, paused, compensating := w.start(inc, incV, "bob", "", "k1"), w.start(dn, dnV, "bob", "", "k2"), w.start(ps, psV, "bob", "", "k3"), w.start(cp, cpV, "bob", "", "k4")
		if got := w.ends(incident); got != fl.RunIncident {
			t.Fatalf("%s: %v", got, w.steps(incident))
		}
		if got := w.ends(done); got != fl.RunCompleted {
			t.Fatalf("%s: %v", got, w.steps(done))
		}
		w.mustMove(paused, "pause")
		eventually(t, "the hold starts", func() bool { return len(w.stepRows(compensating, "hold")) == 1 })
		w.mustMove(compensating, "compensate")
		for _, c := range []struct {
			run, move string
			code      int
			text      string
			state     string // what the fault says of the run
		}{
			{incident, "pause", 422, `"code":"hook_refused"`, "that is incident cannot become paused"},
			{done, "pause", 422, `"code":"hook_refused"`, "that is completed cannot become paused"},
			{paused, "pause", 0, "", ""}, // a paused run stays paused: no state changes, so there is nothing to name
			{compensating, "pause", 422, `"code":"hook_refused"`, "that is compensating cannot become paused"},
			{incident, "resume", 400, `"code":"action_refused"`, ""},
			{done, "resume", 422, `"code":"hook_refused"`, "that is completed cannot become running"},
			{compensating, "resume", 422, `"code":"hook_refused"`, "that is compensating cannot become running"},
		} {
			was := w.run(c.run)["status"]
			code, _, b := hdo(t, "POST", w.base+"/flow_runs/"+c.run+"/"+c.move, "", "If-Match", w.etag("/flow_runs/"+c.run))
			if c.code == 0 { // a pause of a paused run: the write changes nothing, so it is the engine's alone
				c.code, c.text = 422, `"code":"hook_refused"`
			}
			if code != c.code || !strings.Contains(b, c.text) || !strings.Contains(b, c.state) || w.run(c.run)["status"] != was {
				t.Errorf("%s of a run %v: %d %s", c.move, was, code, b)
			}
		}
		rn, rnV := w.flow("rn", defOf(`{"stepId":"hold","delay":"1h"}`))
		running := w.start(rn, rnV, "bob", "", "k5")
		if code, _, b := hdo(t, "POST", w.base+"/flow_runs/"+running+"/resume", "", "If-Match", w.etag("/flow_runs/"+running)); code != 422 || w.run(running)["status"] != fl.RunRunning {
			t.Errorf("resume of a running run: %d %s", code, b)
		}
	})
}

// TestRefusedWriteTellsAStrangerNothing: a caller the table of flow_runs refuses (it may read the run and nothing else) is answered 403 whatever it asks and
// whatever state the run is in: the Hook of the run does not say, before the rule, that the move is no move of the state the run is in. The answer
// to a resume or a retry of a running run is that of a pause of it.
func TestRefusedWriteTellsAStrangerNothing(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newAuthWorld(t, mk)
		fid, vid := w.flow("hold", defOf(`{"stepId":"hold","delay":"1h"}`))
		run := w.start(fid, vid, "bob", "", "k1")
		activate(t, w.app, "", flowRun{}, `[{"key":"reads","when":{"field":"$request.action","in":["get","list"]},"then":{"effect":"allow"}}]`)
		ask := func(name string) (int, string) {
			code, _, b := w.as("mallory:person", "POST", "/flow_runs/"+run+"/"+name, "", "If-Match", w.etag("/flow_runs/"+run))
			return code, b
		}
		want, wantBody := ask("pause")
		if want != 403 {
			t.Fatalf("the pause of a stranger: %d %s", want, wantBody)
		}
		for _, name := range []string{"resume", "retry"} {
			if code, b := ask(name); code != want || strings.Contains(b, "running") || strings.Contains(b, "hook_refused") {
				t.Errorf("%s of a running run by a stranger: %d %s, the pause says %d", name, code, b, want)
			}
		}
		if code, _, b := w.as("mallory:person", "PATCH", "/flow_runs/"+run, `{"status":"incident"}`, "If-Match", w.etag("/flow_runs/"+run), "Content-Type", "application/merge-patch+json"); code != want || strings.Contains(b, "hook_refused") {
			t.Errorf("a patch of the status by a stranger: %d %s", code, b)
		}
	})
}

// TestARefusedMoveOfARunTellsNothingOfItsSteps: the Hook of a run refuses a retry of a run whose step has an outcome no read can find (422
// outcome_unknown) to a caller the table lets retry it; a caller the table refuses (it may read the run) is answered by the table, 403, and learns
// nothing of the steps of a run it may not move.
func TestARefusedMoveOfARunTellsNothingOfItsSteps(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		tuneOf(t).FlowPoll.Set(40 * time.Millisecond)
		tuneOf(t).FlowKeyWindow.Set(2500 * time.Millisecond)
		t.Cleanup(func() { tuneOf(t).FlowPoll.Set(0); tuneOf(t).FlowKeyWindow.Set(0) })
		tap(t, func(next http.Handler, w http.ResponseWriter, r *http.Request) {
			if r.Method != "POST" || r.URL.Path != "/refunds" {
				next.ServeHTTP(w, r)
				return
			}
			w.WriteHeader(http.StatusServiceUnavailable) // never lands, never answers
		})
		w := newFlowWorld(t, mk)
		fid, vid := w.flow("refund", defOf(mkStep))
		w.rows(fid)
		run := w.start(fid, vid, "bob", "", "k1")
		if got := w.ends(run); got != fl.RunIncident {
			t.Fatalf("%s: %v", got, w.steps(run))
		}
		retry := func() (int, string) {
			code, _, b := hdo(t, "POST", w.base+"/flow_runs/"+run+"/retry", "", "If-Match", w.etag("/flow_runs/"+run))
			return code, b
		}
		if code, b := retry(); code != 422 || !strings.Contains(b, "outcome_unknown") {
			t.Fatalf("a caller the table lets retry is told why it cannot: %d %s", code, b)
		}
		activate(t, w.app, "", flowRun{}, `[{"key":"reads","when":{"field":"$request.action","in":["get","list"]},"then":{"effect":"allow"}}]`)
		if code, b := retry(); code != 403 || strings.Contains(b, "outcome_unknown") || strings.Contains(b, "hook_refused") {
			t.Errorf("a caller the table refuses a retry: %d %s, want the 403 of the table and nothing of the steps", code, b)
		}
	})
}

// TestNonMoveWriteOfARunIsNeverLetThroughByTheHooksOwnQuestion: a client's write of a run that is no move is the engine's alone, whatever the table
// says of a question the Hook rebuilt. The row below allows a patch only through the agent bot ($actor.via): the question the Hook asked once
// dropped the agent, got a no, and the Hook returned nil, so the table's own answer to the whole request (a yes) let the write of the try through.
// Now the try is HookSet, and the guard of a HookSet field answers after the table: the caller the table refuses gets its 403, the agent
// it allows the Hook's 422 (only the engine writes a run), and the try stays.
func TestNonMoveWriteOfARunIsNeverLetThroughByTheHooksOwnQuestion(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newAuthWorld(t, mk)
		fid, vid := w.flow("hold", defOf(`{"stepId":"hold","delay":"1h"}`))
		run := w.start(fid, vid, "bob", "", "k1")
		activate(t, w.app, "", flowRun{}, `[{"key":"reads","when":{"field":"$request.action","in":["get","list"]},"then":{"effect":"allow"}},`+
			`{"key":"through-bot","when":{"all":[{"field":"$request.action","in":["patch","update"]},{"field":"$actor.via","has":"bot"}]},"then":{"effect":"allow"}}]`)
		was := w.run(run)["try"]
		whole := w.run(run) // an update (PUT) is the whole record, with the try as the client would have it
		whole["try"] = 9
		put, _ := json.Marshal(whole)
		for _, m := range []struct{ method, body, ctype string }{{"PATCH", `{"try":9}`, "application/merge-patch+json"}, {"PUT", string(put), "application/json"}} {
			for who, want := range map[string]int{"ann:agent:bot": 422, "mallory:person": 403} {
				code, _, b := w.as(who, m.method, "/flow_runs/"+run, m.body, "If-Match", w.etag("/flow_runs/"+run), "Content-Type", m.ctype)
				if code != want || w.run(run)["try"] != was {
					t.Errorf("%s %ss the try of a run: %d %s, want %d and the try %v, it is %v", who, m.method, code, b, want, was, w.run(run)["try"])
				}
			}
		}
	})
}

// TestResumeKeepsTheRunsChain: who resumes is never in the run: the run's calls are the flow's account through the chain of its starter. An agent that
// resumes a run a person started does not make a row `$actor.via has bot` fire on its calls; the agent that started the run still does, whoever resumes.
func TestResumeKeepsTheRunsChain(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		quickPoll(t)
		quickOutbox(t)
		for _, c := range []struct{ maker, mover, ends string }{{"ann:person", "ann:agent:bot", fl.RunCompleted}, {"ann:agent:bot", "ann:person", fl.RunIncident}} {
			w := newAuthWorld(t, mk)
			pays := tapPays(t)
			fid, _ := w.setUp(cbDef(cbWait, cbPay), noBotPays)
			rec := w.chargeback(c.maker, 150)
			run := w.theRun(fid)
			w.parked(run)
			for _, name := range []string{"pause", "resume"} {
				if code, _, b := w.as(c.mover, "POST", "/flow_runs/"+run+"/"+name, "", "If-Match", w.etag("/flow_runs/"+run)); code != 200 {
					t.Fatalf("%s by %s: %d %s", name, c.mover, code, b)
				}
				if name == "pause" {
					if code, _, b := w.approve("carol:person", rec, ""); code != 200 {
						t.Fatalf("approve: %d %s", code, b)
					}
					time.Sleep(400 * time.Millisecond) // the wait's own row looks while the run is paused and settles nothing: only the resume runs it again
				}
			}
			if got := w.ends(run); got != c.ends || (c.ends == fl.RunIncident) != (pays.count() == 0) {
				t.Errorf("%s starts, %s resumes: the run is %s (want %s), %d pays: %v", c.maker, c.mover, got, c.ends, pays.count(), w.steps(run))
			}
		}
	})
}

// ---- flow_sendrace ----

// The tests of a send that other drives record while one drive is between its read of the row and its write:
// the Hook of the step refuses the stale write bad_send before the version check would answer 412, and the driver reads the rows again and goes on
// from the fresh row; the run is never made an incident for it.

// sendRace drives the run as one delivery (driveSafe) whose first write that records a send of node is held after the drive read the row and before
// the write reaches the api, while two other drives each record a send of that row. One recorded send would leave the held write the same sends as
// the row (the Hook takes it as no send and the version answers 412): two make it stale. It answers the held write's answer and the drive's error.
func sendRace(t *testing.T, w *flowWorld, run, node string) (string, error) {
	t.Helper()
	in, out := make(chan struct{}), make(chan struct{})
	var once, open sync.Once
	t.Cleanup(func() { open.Do(func() { close(out) }) })
	var answer string
	api := http.HandlerFunc(func(wr http.ResponseWriter, req *http.Request) {
		held := false
		if req.Method == "PATCH" && strings.HasPrefix(req.URL.Path, "/flow_steps/") {
			b, _ := io.ReadAll(req.Body)
			req.Body = io.NopCloser(bytes.NewReader(b))
			if strings.Contains(string(b), fl.FieldSends) {
				once.Do(func() { held = true })
			}
		}
		if held {
			close(in)
			<-out
		}
		w.app.engineAPI.ServeHTTP(wr, req)
		if rec, ok := wr.(*httptest.ResponseRecorder); ok && held {
			answer = fmt.Sprintf("%d %s", rec.Code, rec.Body.String())
		}
	})
	var err error
	done := make(chan struct{})
	go func() {
		defer close(done)
		err = (&driver.Runner{Engine: w.app.flow, Ctx: w.app.carry(t.Context()), API: api, ID: run}).DriveSafe()
	}()
	select {
	case <-in:
	case <-done:
		t.Fatalf("the drive ended before it recorded a send: %v, the steps %v", err, w.steps(run))
	case <-time.After(pgtest.Patience):
		t.Fatal("the drive never recorded a send")
	}
	rows := w.stepRows(run, node)
	for i := range 2 {
		other := &driver.Runner{Engine: w.app.flow, Ctx: w.app.carry(t.Context()), API: w.app.engineAPI, ID: run}
		if got, again, err := other.Sent(rows[len(rows)-1]); got == nil || again || err != nil {
			t.Fatalf("drive %d's send: %v %v %v", i, got, again, err)
		}
	}
	open.Do(func() { close(out) })
	select {
	case <-done:
	case <-time.After(pgtest.Patience):
		t.Fatal("the held drive did not end")
	}
	return answer, err
}

// stale fails the test unless the held write was refused bad_send, the drive read the rows again with no error, and node's row has the three sends.
func stale(t *testing.T, w *flowWorld, run, node, answer string, err error) {
	t.Helper()
	if !strings.HasPrefix(answer, "422 ") || !strings.Contains(answer, `"code":"`+fl.FaultBadSend+`"`) || err != nil {
		t.Fatalf("the held send: answered %s, the drive %v; want 422 bad_send, read again", answer, err)
	}
	if rows := w.stepRows(run, node); len(rows) != 1 || rows[0]["status"] != fl.StepCompleted || rows[0][fl.FieldSends] != float64(3) {
		t.Errorf("the rows of %s: %v; want one, completed, sent three times", node, rows)
	}
}

// T1: two drives record the send of a step while a third is held between its read and its write: the third is refused bad_send, reads the rows
// again, sends under the same key, and the run is done, never an incident `driver`. One refund is made.
func TestSendRaceReadsAgain(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		tuneOf(t).FlowStopped.Store(true)
		t.Cleanup(func() { tuneOf(t).FlowStopped.Store(false) })
		w := newFlowWorld(t, mk)
		fid, vid := w.flow("send", defOf(reserve("a", 1)))
		w.rows(fid)
		run := w.start(fid, vid, "bob", "", "k1")
		answer, err := sendRace(t, w, run, "a")
		if r := w.run(run); r["status"] != fl.RunCompleted {
			t.Fatalf("the run is %v (%v): %v", r["status"], r["incident_code"], w.steps(run))
		}
		stale(t, w, run, "a", answer, err)
		if n := w.liveRefunds(1); n != 1 {
			t.Errorf("%d refunds of 1, want one", n)
		}
	})
}

// T2 (the undo rows share sent): the same overlap on the send of an undo: the held drive reads again and the run is compensated, the refund the
// step made deleted.
func TestSendRaceUndoReadsAgain(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		tuneOf(t).FlowStopped.Store(true)
		t.Cleanup(func() { tuneOf(t).FlowStopped.Store(false) })
		w := newFlowWorld(t, mk)
		paid := w.paidRefund()
		fid, vid := w.flow("undo", defOf(reserve("a", 1), refused(paid)))
		w.rows(fid)
		run := w.start(fid, vid, "bob", "", "k1")
		if err := w.driveNow(run); err != nil || w.run(run)["status"] != fl.RunIncident {
			t.Fatalf("the run is %v: %v", w.run(run)["status"], err)
		}
		if code := w.move(run, "compensate"); code != 200 {
			t.Fatalf("compensate: %d", code)
		}
		answer, err := sendRace(t, w, run, "undo:a")
		if r := w.run(run); r["status"] != fl.RunCompensated {
			t.Fatalf("the run is %v (%v): %v", r["status"], r["incident_code"], w.steps(run))
		}
		stale(t, w, run, "undo:a", answer, err)
		if n := w.liveRefunds(1); n != 0 {
			t.Errorf("%d refunds of 1 live, want none", n)
		}
	})
}

// ---- flow_settle ----

// The settle of a step whose outcome is unknown (docs/flow.md, "Settle", FlowSettle) and the record of its sends: a send is stamped on the row, by
// the database's clock, before it leaves; past the window of its key the step is unknown, and a person who looked at the target says it landed or
// did not. z0 takes the landed bit alone: the outputs it stores are its own read.

// settleLanding is L in these tests: the deadline of a send is half of it.
const settleLanding = 2 * time.Second

// sendsLost answers every POST /refunds with 503 and notes its key: sendsLostOf the creates of refunds.
func sendsLost(t *testing.T, first bool) (keys func() []string, allow func()) {
	return sendsLostOf(t, first, func(r *http.Request) bool { return r.Method == "POST" && r.URL.Path == "/refunds" })
}

// paySend is a request of the action pay of a refund.
func paySend(r *http.Request) bool {
	return r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/pay")
}

// sendsLostOf answers every request lost says with 503 and notes its key; the first lands first when first is set (its answer is lost), the others
// never arrive, until the returned function lets them through.
func sendsLostOf(t *testing.T, first bool, lost func(*http.Request) bool) (keys func() []string, allow func()) {
	var mu sync.Mutex
	var got []string
	pass := false
	tap(t, func(next http.Handler, w http.ResponseWriter, r *http.Request) {
		if !lost(r) {
			next.ServeHTTP(w, r)
			return
		}
		mu.Lock()
		got = append(got, r.Header.Get("Idempotency-Key"))
		lands, through := first && len(got) == 1, pass
		mu.Unlock()
		if through {
			next.ServeHTTP(w, r)
			return
		}
		if lands {
			next.ServeHTTP(httptest.NewRecorder(), r)
		}
		w.WriteHeader(http.StatusServiceUnavailable)
	})
	return func() []string { mu.Lock(); defer mu.Unlock(); return slices.Clone(got) }, func() { mu.Lock(); pass = true; mu.Unlock() }
}

// unknownRun starts a run of the definition under a window of its key shorter than L, so the first send that gets no answer makes the step unknown
// at the next try to send it, and waits for the run to be an incident with the step unknown.
func (w *flowWorld) unknownRun(name, def, node string) (run string, row map[string]any) {
	w.t.Helper()
	fid, vid := w.flow(name, def)
	w.rows(fid)
	run = w.start(fid, vid, "bob", "", "k1")
	w.until(run, fl.RunIncident)
	rows := w.stepRows(run, node)
	if len(rows) != 1 || codeOf(rows[0]) != fl.IncidentOutcomeUnknown || rows[0][fl.FieldSends] != float64(1) || rows[0][fl.FieldSentAt] == nil || rows[0][fl.FieldSentAt] != rows[0][fl.FieldLastSentAt] {
		w.t.Fatalf("the step is not unknown after one send: %v", rows)
	}
	return run, rows[0]
}

// settleWindows makes the window of a key shorter than L (one try to send again is past it) and L settleLanding.
func settleWindows(t *testing.T) {
	tuneOf(t).FlowPoll.Set(40 * time.Millisecond)
	tuneOf(t).FlowKeyWindow.Set(300 * time.Millisecond)
	tuneOf(t).FlowSendDeadline.Set(settleLanding / 2)
	t.Cleanup(func() { tuneOf(t).FlowPoll.Set(0); tuneOf(t).FlowKeyWindow.Set(0); tuneOf(t).FlowSendDeadline.Set(0) })
}

// settle asks the settle of the run as ann with the claim.
func (w *flowWorld) settle(run, claim string) (int, map[string]any) {
	w.t.Helper()
	return w.call("POST", "/flow_runs/"+run+"/settle", `{"settlement":`+claim+`}`, "If-Match", w.etag("/flow_runs/"+run))
}

// landedAfter waits until no request of the row can land: its last send + L, on the database's clock, which is this host's.
func landedAfter(t *testing.T, row map[string]any) {
	t.Helper()
	last, err := time.Parse(time.RFC3339Nano, driver.Str(row, fl.FieldLastSentAt))
	if err != nil {
		t.Fatalf("the row has no last send: %v", row)
	}
	waitUntil(t, last.Add(settleLanding+100*time.Millisecond))
}

// payStep is the step a that pays the refund rid, keeping its id and its status; undo, when set, is its compensate.
func payA(rid, undo string) string {
	s := `{"stepId":"a","operationId":"pay_refund","parameters":{"id":"` + rid + `"},"outputs":{"rid":"$response.body#/id","st":"$response.body#/status"}`
	if undo != "" {
		s += `,"compensate":` + undo
	}
	return s + "}"
}

// okOf is the outputs the latest row of node keeps.
func (w *flowWorld) okOf(run, node string) map[string]any {
	rows := w.stepRows(run, node)
	o, _ := rows[len(rows)-1]["outcome"].(map[string]any)
	ok, _ := o["ok"].(map[string]any)
	return ok
}

// TestSettleNotLandedRetriesUnderTheNextKey (FlowSettle settle_not_landed_retries_once, settle_before_landing_pays_twice, two_settles_one_wins):
// a settle before the last send + L is refused (a request may still land); after it "not landed" makes the step a definite no that
// records who said it, the run stays an incident, a second settle is refused, and retry sends the step under the next try's key: one effect.
// Law: FlowSettle.settle_not_landed_retries_once
func TestSettleNotLandedRetriesUnderTheNextKey(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		settleWindows(t)
		keys, allow := sendsLost(t, false)
		w := newFlowWorld(t, mk)
		run, row := w.unknownRun("lost", defOf(mkStep), "mk")
		if code, m := w.settle(run, `{"node":"mk","landed":false}`); code != 422 || !strings.Contains(mustJSON(m), "in_flight") {
			t.Fatalf("a settle before the last send + L: %d %v", code, m)
		}
		if code, m := w.retry(run); code != 422 || !strings.Contains(mustJSON(m), fl.IncidentOutcomeUnknown) {
			t.Fatalf("retry of an unknown step: %d %v", code, m)
		}
		landedAfter(t, row)
		if code, m := w.settle(run, `{"node":"mk","landed":false}`); code != 200 {
			t.Fatalf("settle: %d %v", code, m)
		}
		st := w.stepRows(run, "mk")[0]
		if codeOf(st) != fl.IncidentNotLanded || st["status"] != fl.StepFailed || st[fl.FieldSettledBy] != "ann" || st[fl.FieldSettledKind] != "person" || st[fl.FieldSettledAt] == nil || w.run(run)["status"] != fl.RunIncident {
			t.Fatalf("the step %v, the run %v", st, w.run(run)["status"])
		}
		if code, m := w.settle(run, `{"node":"mk","landed":true}`); code != 422 || !strings.Contains(mustJSON(m), "not_unknown") || codeOf(w.stepRows(run, "mk")[0]) != fl.IncidentNotLanded {
			t.Fatalf("a second settle: %d %v", code, m)
		}
		allow()
		if code, m := w.retry(run); code != 200 {
			t.Fatalf("retry: %d %v", code, m)
		}
		w.until(run, fl.RunCompleted)
		if got, want := keys(), []string{run + ":mk:1", run + ":mk:2"}; !slices.Equal(got, want) || w.effects() != 1 {
			t.Errorf("keys %v, want %v; %d effects", got, want, w.effects())
		}
	})
}

// retry asks the retry of the run as ann.
func (w *flowWorld) retry(run string) (int, map[string]any) {
	return w.call("POST", "/flow_runs/"+run+"/retry", "", "If-Match", w.etag("/flow_runs/"+run))
}

// TestSettleLandedReadsTheRecordAgain (FlowSettle settle_landed_continues, settle_outputs_observed): the pay of a refund landed
// and its answer was lost; "landed" carries each output the step declares and no other (or none: TestASettleWithNoOutputsReadsTheRecord), and its id must be the refund's. z0 stores what its own read
// of the refund shows now, never the claim (a status claimed "open" is stored "paid"), and the run goes on by itself: the driver moves it from
// incident to running by retry, its own write, and drives it from the next step. The step is not sent again.
// Law: FlowSettle.settle_outputs_observed
func TestSettleLandedReadsTheRecordAgain(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		settleWindows(t)
		keys, allow := sendsLostOf(t, true, paySend)
		w := newFlowWorld(t, mk)
		rid, other := w.make("/refunds", `{"amount":40}`), w.make("/refunds", `{"amount":7}`)
		run, row := w.unknownRun("landed", defOf(payA(rid, ""), `{"stepId":"b","operationId":"create_refund","requestBody":{"amount":41}}`), "a")
		landedAfter(t, row)
		for _, bad := range []string{`{"node":"a","landed":true,"outputs":{}}`, `{"node":"a","landed":true,"outputs":{"rid":"` + rid + `"}}`,
			`{"node":"a","landed":true,"outputs":{"rid":"` + other + `","st":"paid"}}`, `{"node":"a","landed":true,"outputs":{"rid":"` + rid + `","st":"paid","more":1}}`,
			`{"node":"b","landed":true,"outputs":{}}`} {
			if code, m := w.settle(run, bad); code != 422 {
				t.Errorf("%s: %d %v", bad, code, m)
			}
		}
		allow()
		if code, m := w.settle(run, `{"node":"a","landed":true,"outputs":{"rid":"`+rid+`","st":"open"}}`); code != 200 {
			t.Fatalf("settle: %d %v", code, m)
		}
		if st, ok := w.stepRows(run, "a")[0], w.okOf(run, "a"); st["status"] != fl.StepCompleted || ok["rid"] != rid || ok["st"] != "paid" {
			t.Fatalf("the step %v keeps %v, want the refund as it is", st, ok)
		}
		w.until(run, fl.RunCompleted)
		if got := keys(); !slices.Equal(got, []string{run + ":a:1"}) || w.liveRefunds(41) != 1 || w.run(run)["try"] != float64(2) {
			t.Errorf("pays %v, refunds %v, the run %v", got, w.refunds(), w.run(run))
		}
	})
}

// TestASettleWithNoOutputsReadsTheRecord (FlowSettle absent_is_the_right_claim): the claim of a page, which asks a person whether it was done and nothing
// else: null is as good as nothing, the step keeps what z0 reads of the refund, and the run goes on.
// Law: FlowSettle.absent_is_the_right_claim
func TestASettleWithNoOutputsReadsTheRecord(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		settleWindows(t)
		keys, allow := sendsLostOf(t, true, paySend)
		w := newFlowWorld(t, mk)
		for i, claim := range []string{`{"node":"a","landed":true}`, `{"node":"a","landed":true,"outputs":null}`} {
			rid := w.make("/refunds", `{"amount":40}`)
			fid, vid := w.flow(fmt.Sprint("bare", i), defOf(payA(rid, "")))
			w.rows(fid)
			run := w.start(fid, vid, "bob", "", fmt.Sprint("k", i))
			w.until(run, fl.RunIncident)
			landedAfter(t, w.stepRows(run, "a")[0])
			if code, m := w.settle(run, claim); code != 200 {
				t.Fatalf("%s: %d %v", claim, code, m)
			}
			w.until(run, fl.RunCompleted)
			if ok := w.okOf(run, "a"); ok["rid"] != rid || len(ok) != 2 {
				t.Errorf("%s: the step keeps %v", claim, ok)
			}
		}
		allow()
		if n := len(keys()); n != 2 {
			t.Errorf("%d sends, want one for each run", n)
		}
	})
}

// TestARetryNeverReopensASettledStep (FlowSettle settle_landed_continues): a driver that stops between the settle and its move leaves the
// run an incident and the step completed; a person's retry then goes on from the next step and never sends the settled one again (it would pay
// twice).
// Law: FlowSettle.settle_landed_continues
func TestARetryNeverReopensASettledStep(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		settleWindows(t)
		keys, allow := sendsLostOf(t, true, paySend)
		w := newFlowWorld(t, mk)
		rid := w.make("/refunds", `{"amount":40}`)
		run, row := w.unknownRun("crash", defOf(payA(rid, ""), `{"stepId":"b","operationId":"create_refund","requestBody":{"amount":41}}`), "a")
		landedAfter(t, row)
		allow()
		tuneOf(t).FlowStopped.Store(true) // the driver stops before its move: the delivery of the settle moves nothing
		t.Cleanup(func() { tuneOf(t).FlowStopped.Store(false) })
		if code, m := w.settle(run, `{"node":"a","landed":true,"outputs":{"rid":"`+rid+`","st":"paid"}}`); code != 200 {
			t.Fatalf("settle: %d %v", code, m)
		}
		w.quiet()
		if r, st := w.run(run), w.stepRows(run, "a"); r["status"] != fl.RunIncident || len(st) != 1 || st[0]["status"] != fl.StepCompleted {
			t.Fatalf("after the settle and no move: the run %v, the step %v", r["status"], st)
		}
		tuneOf(t).FlowStopped.Store(false)
		if code, m := w.retry(run); code != 200 {
			t.Fatalf("retry: %d %v", code, m)
		}
		w.until(run, fl.RunCompleted)
		if got := keys(); !slices.Equal(got, []string{run + ":a:1"}) || w.liveRefunds(41) != 1 || len(w.stepRows(run, "a")) != 1 {
			t.Errorf("pays %v, refunds %v, rows of a %v", got, w.refunds(), w.stepRows(run, "a"))
		}
	})
}

// TestSettleLandedIsUndone (FlowSettle settle_committed_iff_effect): a step settled landed is in the plan of a compensation, whose
// undo reads the outputs z0 read: the effect is undone.
// Law: FlowSettle.settle_committed_iff_effect
func TestSettleLandedIsUndone(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		settleWindows(t)
		_, allow := sendsLostOf(t, true, paySend)
		w := newFlowWorld(t, mk)
		rid := w.make("/refunds", `{"amount":40}`)
		undo := `{"operationId":"delete_refund","parameters":{"id":"$steps.a.rid"}}`
		run, row := w.unknownRun("undone", defOf(payA(rid, undo), `{"stepId":"hold","delay":"1h"}`), "a")
		landedAfter(t, row)
		allow()
		if code, m := w.settle(run, `{"node":"a","landed":true,"outputs":{"rid":"`+rid+`","st":"paid"}}`); code != 200 {
			t.Fatalf("settle: %d %v", code, m)
		}
		w.until(run, fl.RunRunning) // the driver went on, to the hold
		eventually(t, "the run holds", func() bool { return len(w.stepRows(run, "hold")) == 1 })
		w.mustMove(run, "compensate")
		w.until(run, fl.RunCompensated)
		if n := w.liveRefunds(40); n != 0 {
			t.Errorf("%d refunds left", n)
		}
	})
}

// TestASettleNeverSteersTheFlow (FlowSettle ann_probe, blind_step_no_outputs): the flow makes a refund and pays
// the one it made. Its answer is lost. A create keeps no key z0 can read back, so z0 cannot tell which refund the call made: Ann's claim that it
// made the victim's is refused, and so is any landed claim while a later step reads the step's output. The victim is never paid.
// Law: FlowSettle.ann_probe
func TestASettleNeverSteersTheFlow(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		settleWindows(t)
		_, allow := sendsLost(t, true)
		w := newFlowWorld(t, mk)
		victim := w.make("/refunds", `{"amount":7}`)
		run, row := w.unknownRun("steer", defOf(reserve("a", 40), `{"stepId":"pay","operationId":"pay_refund","parameters":{"id":"$steps.a.rid"}}`), "a")
		landedAfter(t, row)
		allow()
		for _, claim := range []string{`{"node":"a","landed":true,"outputs":{"rid":"` + victim + `"}}`, `{"node":"a","landed":true}`} {
			if code, m := w.settle(run, claim); code != 422 || !strings.Contains(mustJSON(m), "bad_claim") {
				t.Errorf("%s: %d %v", claim, code, m)
			}
		}
		if _, v := w.call("GET", "/refunds/"+victim, ""); v["status"] != "open" || codeOf(w.stepRows(run, "a")[0]) != fl.IncidentOutcomeUnknown || w.run(run)["status"] != fl.RunIncident {
			t.Errorf("the victim %v, the step %v, the run %v", v["status"], w.stepRows(run, "a"), w.run(run)["status"])
		}
	})
}

// TestSettleAnItem (FlowSettle blind_step_no_outputs): the step of an item of an each is settled by its node; its create keeps no
// output z0 can read back and none is read, so landed is taken with no outputs (and refused with some), the engine's retry goes on from the next
// item, and the create is not sent again.
// Law: FlowSettle.blind_step_no_outputs
func TestSettleAnItem(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		settleWindows(t)
		keys, allow := sendsLost(t, true)
		w := eachWorld(t, mk, "10")
		w.eachRows("b", 20)
		run := w.eachRun(eachDef("b", itemMk), "k1")
		w.until(run, fl.RunIncident)
		node := fl.ItemNode("e", 0, "mk")
		rows := w.stepRows(run, node)
		if len(rows) != 1 || codeOf(rows[0]) != fl.IncidentOutcomeUnknown {
			t.Fatalf("the item is not unknown: %v", rows)
		}
		landedAfter(t, rows[0])
		allow()
		if code, m := w.settle(run, `{"node":"`+node+`","landed":true,"outputs":{"rid":"x"}}`); code != 422 {
			t.Errorf("a create's outputs claimed: %d %v", code, m)
		}
		if code, m := w.settle(run, `{"node":"`+node+`","landed":true}`); code != 200 {
			t.Fatalf("settle: %d %v", code, m)
		}
		w.until(run, fl.RunCompleted)
		if got := keys(); !slices.Equal(got, []string{run + ":e:0:mk:1"}) || w.liveRefunds(20) != 1 || len(w.stepRows(run, node)) != 1 {
			t.Errorf("keys %v, refunds %v, rows %v", got, w.refunds(), w.stepRows(run, node))
		}
	})
}

// undoUnknown runs a step whose undo makes a refund of 1, compensates it, and loses the answer of the undo's first send (which lands when lands): the
// run is an incident outcome_unknown at undo:a (rev1832-exp3).
func undoUnknown(t *testing.T, mk appMaker, lands bool) (w *flowWorld, run string, keys func() []string, allow func()) {
	t.Helper()
	settleWindows(t)
	keys, allow = sendsLostOf(t, lands, func(r *http.Request) bool {
		return r.Method == "POST" && r.URL.Path == "/refunds" && strings.Contains(bodyOf(r), `"amount":1}`)
	})
	w = newFlowWorld(t, mk)
	fid, vid := w.flow("undo", defOf(`{"stepId":"a","operationId":"create_refund","requestBody":{"amount":40},"compensate":{"operationId":"create_refund","requestBody":{"amount":1}}}`,
		`{"stepId":"hold","delay":"1h"}`))
	w.rows(fid)
	run = w.start(fid, vid, "bob", "", "k1")
	eventually(t, "the run holds", func() bool { return len(w.stepRows(run, "hold")) == 1 })
	w.mustMove(run, "compensate")
	w.until(run, fl.RunIncident)
	if r, rows := w.run(run), w.stepRows(run, fl.UndoPrefix+"a"); r["incident_code"] != fl.IncidentOutcomeUnknown || r["node"] != fl.UndoPrefix+"a" || len(rows) != 1 || codeOf(rows[0]) != fl.IncidentOutcomeUnknown {
		t.Fatalf("the run %v, the undo %v", r, rows)
	}
	return w, run, keys, allow
}

// sqlMove writes the run's status and try as a move would, but past its Hook: what a move's check leaves to the guard of the next row.
func (w *flowWorld) sqlMove(run, status string, try int) {
	w.t.Helper()
	if _, err := w.pool.Exec(w.t.Context(), `UPDATE flow_runs SET status = $2, try = $3, node = NULL, incident_code = NULL WHERE id = $1`, run, status, try); err != nil {
		w.t.Fatal(err)
	}
}

// driveNow drives the run once, through the test's tap, as a delivery would.
func (w *flowWorld) driveNow(run string) error {
	return (&driver.Runner{Engine: w.app.flow, Ctx: w.app.carry(w.t.Context()), API: w.app.flow.Tapped(w.app.engineAPI), ID: run}).Drive()
}

// TestAnUnknownUndoIsSettledLanded (FlowSettle compensate_unknown_pays_twice, move_needs_nothing_landed): the
// undo landed and its answer was lost; compensate is refused, and with that check bypassed the driver never makes the undo again over it (an incident
// outcome_unknown, nothing sent under the next key). Settled landed, compensate ends the run compensated with no send: one refund of 1.
// Law: FlowSettle.compensate_unknown_pays_twice
func TestAnUnknownUndoIsSettledLanded(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w, run, keys, allow := undoUnknown(t, mk, true)
		if code, m := w.call("POST", "/flow_runs/"+run+"/compensate", "", "If-Match", w.etag("/flow_runs/"+run)); code != 422 || !strings.Contains(mustJSON(m), fl.IncidentOutcomeUnknown) {
			t.Fatalf("compensate over an unknown undo: %d %v", code, m)
		}
		w.sqlMove(run, fl.RunCompensating, 3)
		if err := w.driveNow(run); err != nil {
			t.Fatal(err)
		}
		if r := w.run(run); r["status"] != fl.RunIncident || r["incident_code"] != fl.IncidentOutcomeUnknown || len(w.stepRows(run, fl.UndoPrefix+"a")) != 1 {
			t.Fatalf("the driver over an unknown undo: the run %v, the undo %v", r, w.stepRows(run, fl.UndoPrefix+"a"))
		}
		landedAfter(t, w.stepRows(run, fl.UndoPrefix+"a")[0])
		allow()
		if code, m := w.settle(run, `{"node":"undo:a","landed":true,"outputs":{"x":1}}`); code != 422 {
			t.Errorf("an undo's outputs: %d %v", code, m)
		}
		if code, m := w.settle(run, `{"node":"undo:a","landed":true}`); code != 200 {
			t.Fatalf("settle: %d %v", code, m)
		}
		w.quiet() // the engine's retry is refused: a run that began to compensate goes on by compensate alone
		w.mustMove(run, "compensate")
		w.until(run, fl.RunCompensated)
		if got := keys(); !slices.Equal(got, []string{run + ":a:undo:2"}) || w.liveRefunds(1) != 1 {
			t.Errorf("undo keys %v, refunds %v", got, w.refunds())
		}
	})
}

// TestAnUnknownUndoIsSettledNotLanded (FlowSettle settle_not_landed_retries_once): the undo's request was lost; settled not landed,
// compensate makes the undo again under the next try's key, once.
// Law: FlowSettle.settle_then_move
func TestAnUnknownUndoIsSettledNotLanded(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w, run, keys, allow := undoUnknown(t, mk, false)
		if code := w.move(run, "compensate"); code != 422 {
			t.Fatalf("compensate over an unknown undo: %d", code)
		}
		landedAfter(t, w.stepRows(run, fl.UndoPrefix+"a")[0])
		allow()
		if code, m := w.settle(run, `{"node":"undo:a","landed":false}`); code != 200 {
			t.Fatalf("settle: %d %v", code, m)
		}
		w.mustMove(run, "compensate")
		w.until(run, fl.RunCompensated)
		if got := keys(); !slices.Equal(got, []string{run + ":a:undo:2", run + ":a:undo:3"}) || w.liveRefunds(1) != 1 {
			t.Errorf("undo keys %v, refunds %v", got, w.refunds())
		}
	})
}

// TestAMoveNeverReopensASentTry (FlowSettle move_needs_nothing_landed, inflight_move_pays_twice): step mk
// was sent at try 1, the request landed and its answer was lost, and the run became an incident for another reason (a fault of the driver) while the
// row is still active. Past the window, retry and compensate are refused. With that check bypassed (the run's try raised past the move's Hook), the
// row of try 2 is refused where it is made and the driver turns that into an incident outcome_unknown; the driver itself never makes try 2 over the
// row once it is unknown. Nothing is sent under run:mk:2; settled landed, the run is done with one effect.
// Law: FlowSettle.move_needs_nothing_landed
func TestAMoveNeverReopensASentTry(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		settleWindows(t)
		t.Cleanup(func() { tuneOf(t).FlowStopped.Store(false) })
		var mu sync.Mutex
		var keys []string
		tap(t, func(next http.Handler, w http.ResponseWriter, r *http.Request) {
			if r.Method != "POST" || r.URL.Path != "/refunds" {
				next.ServeHTTP(w, r)
				return
			}
			mu.Lock()
			keys = append(keys, r.Header.Get("Idempotency-Key"))
			first := len(keys) == 1
			mu.Unlock()
			if first { // it lands, its answer is lost, and the driver stops: the row stays active, sent
				next.ServeHTTP(httptest.NewRecorder(), r)
				tuneOf(t).FlowStopped.Store(true)
			}
			w.WriteHeader(http.StatusServiceUnavailable)
		})
		w := newFlowWorld(t, mk)
		fid, vid := w.flow("inflight", defOf(mkStep))
		w.rows(fid)
		run := w.start(fid, vid, "bob", "", "k1")
		eventually(t, "the step is sent", func() bool { rows := w.stepRows(run, "mk"); return len(rows) == 1 && rows[0][fl.FieldSentAt] != nil })
		w.quiet()
		engine := w.app.carry(t.Context())
		_, h, _ := apiReq(engine, w.app.engineAPI, "GET", "/flow_runs/"+run, "")
		if code, _, b := apiReq(engine, w.app.engineAPI, "PATCH", "/flow_runs/"+run, `{"status":"incident","incident_code":"driver"}`, "If-Match", h.Get("ETag"), "Content-Type", "application/merge-patch+json"); code != 200 {
			t.Fatalf("the driver's incident: %d %s", code, b)
		}
		row := w.stepRows(run, "mk")[0]
		landedAfter(t, row) // past the window of its key too
		for _, move := range []string{"retry", "compensate"} {
			if code, m := w.call("POST", "/flow_runs/"+run+"/"+move, "", "If-Match", w.etag("/flow_runs/"+run)); code != 422 || !strings.Contains(mustJSON(m), fl.IncidentOutcomeUnknown) {
				t.Errorf("%s over a step sent with no answer: %d %v", move, code, m)
			}
		}
		w.sqlMove(run, fl.RunRunning, 2)
		r := &driver.Runner{Engine: w.app.flow, Ctx: engine, API: w.app.engineAPI, ID: run}
		if again, err := r.MakeRow(map[string]any{"flow_run_id": run, "node": "mk", "try": 2, "status": fl.StepActive, fl.FieldDecidedAt: model.TimeText(time.Now())}); again || err != nil {
			t.Fatalf("the row of try 2: %v %v", again, err)
		}
		if got, rows := w.run(run), w.stepRows(run, "mk"); got["status"] != fl.RunIncident || got["incident_code"] != fl.IncidentOutcomeUnknown || got["node"] != "mk" || len(rows) != 1 || rows[0]["status"] != fl.StepActive {
			t.Fatalf("after the row of try 2 was refused: the run %v, the rows %v", got, rows)
		}
		w.sqlMove(run, fl.RunRunning, 2)
		if err := w.driveNow(run); err != nil {
			t.Fatal(err)
		}
		if got, rows := w.run(run), w.stepRows(run, "mk"); got["status"] != fl.RunIncident || got["incident_code"] != fl.IncidentOutcomeUnknown || len(rows) != 1 || codeOf(rows[0]) != fl.IncidentOutcomeUnknown {
			t.Fatalf("the driver over the unknown row: the run %v, the rows %v", got, rows)
		}
		tuneOf(t).FlowStopped.Store(false)
		if code, m := w.settle(run, `{"node":"mk","landed":true}`); code != 200 {
			t.Fatalf("settle: %d %v", code, m)
		}
		w.until(run, fl.RunCompleted)
		mu.Lock()
		defer mu.Unlock()
		if !slices.Equal(keys, []string{run + ":mk:1"}) || w.effects() != 1 {
			t.Errorf("keys %v, %d effects", keys, w.effects())
		}
	})
}

// TestATryFencesItsCall (FlowSettle): a call takes effect only while its step row is of its run and node and active. A request of a try that
// was answered, of a try settled "not landed" while the next try runs, with the row of another node or of another run, is refused (422
// run_not_running) by z0's own api and makes nothing; the call of an active row is applied.
// Law: FlowSettle.settle_not_landed_retries_once
func TestATryFencesItsCall(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		settleWindows(t)
		keys, allow := sendsLost(t, false)
		w := newFlowWorld(t, mk)
		run, row := w.unknownRun("fence", defOf(mkStep, `{"stepId":"hold","delay":"1h"}`), "mk")
		landedAfter(t, row)
		if code, m := w.settle(run, `{"node":"mk","landed":false}`); code != 200 {
			t.Fatalf("settle: %d %v", code, m)
		}
		allow()
		if code, m := w.retry(run); code != 200 {
			t.Fatalf("retry: %d %v", code, m)
		}
		eventually(t, "the run holds", func() bool { return len(w.stepRows(run, "hold")) == 1 })
		fid := driver.Str(w.run(run), "flow_id")
		other := w.start(fid, driver.Str(w.run(run), "flow_version_id"), "bob", recB, "k2")
		eventually(t, "the other run holds", func() bool { return len(w.stepRows(other, "hold")) == 1 })
		rows := w.stepRows(run, "mk")
		if len(rows) != 2 || codeOf(rows[0]) != fl.IncidentNotLanded || rows[1]["status"] != fl.StepCompleted {
			t.Fatalf("the rows of mk: %v", rows)
		}
		live := runCtx(w, fid, run, fl.KeyKindForward, "zz") // an active row made for the node zz of the run
		var zz string
		_ = w.pool.QueryRow(t.Context(), `SELECT id::text FROM flow_steps WHERE flow_run_id = $1 AND node = 'zz'`, run).Scan(&zz)
		send := func(ctx context.Context, key string) int {
			code, _, _ := apiReq(ctx, w.app.engineAPI, "POST", "/refunds", `{"amount":40}`, "Idempotency-Key", key)
			return code
		}
		before := w.effects()
		for i, c := range []struct {
			name, run, node, row string
		}{
			{"the try settled not landed", run, "mk", driver.Str(rows[0], "id")},
			{"the try answered", run, "mk", driver.Str(rows[1], "id")},
			{"another node's row", run, "yy", zz},
			{"another run's row", other, "zz", zz},
		} {
			_, auth := runCall(map[string]any{"id": c.run, "flow_id": fid, "started_by": "bob"}, fl.KeyKindForward, c.node, c.row)
			if code := send(WithAuthority(w.app.carry(t.Context()), auth), "stray-"+strconv.Itoa(i)); code != 422 {
				t.Errorf("%s: %d, want 422 run_not_running", c.name, code)
			}
		}
		if w.effects() != before {
			t.Errorf("a stray call made a refund: %d, was %d", w.effects(), before)
		}
		if code := send(live, "live"); code != 201 || w.effects() != before+1 {
			t.Errorf("the call of an active row: %d", code)
		}
		var mine []string
		for _, k := range keys() {
			if strings.HasPrefix(k, run) {
				mine = append(mine, k)
			}
		}
		if !slices.Equal(mine, []string{run + ":mk:1", run + ":mk:2"}) {
			t.Errorf("the driver's keys %v", keys())
		}
	})
}

// TestSettleIsARowOfTheTable: settle is judged by the table of flow_runs, $request.action settle: no row names it, 403; a row that asks
// for the kind of an agent refuses a person; one that asks for a person lets her. No kind is z0's own.
// Law: FlowSettle.settle_is_read_reopen
func TestSettleIsARowOfTheTable(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		settleWindows(t)
		sendsLost(t, false)
		w := newFlowWorld(t, mk)
		run, row := w.unknownRun("rows", defOf(mkStep), "mk")
		landedAfter(t, row)
		rows := func(kind string) string {
			r := `[{"key":"reads","when":{"field":"$request.action","in":["get","list"]},"then":{"effect":"allow"}},` +
				`{"key":"engine","when":{"field":"$request.handler","eq":"z0_flow"},"then":{"effect":"allow"}}`
			if kind != "" {
				r += `,{"key":"settle","when":{"all":[{"field":"$request.action","eq":"settle"},{"field":"$request.kind","eq":"` + kind + `"}]},"then":{"effect":"allow"}}`
			}
			return r + "]"
		}
		for _, c := range []struct {
			kind string
			want int
		}{{"", 403}, {"agent", 403}, {"person", 200}} {
			activate(t, w.app, "", flowRun{}, rows(c.kind))
			if code, m := w.settle(run, `{"node":"mk","landed":false}`); code != c.want {
				t.Errorf("rows for %q: %d %v, want %d", c.kind, code, m, c.want)
			}
		}
	})
}

// TestARowNeverSentIsSentAtResume (FlowSettle unsent_has_no_effect, settle_landed_on_unsent): a row made just before a pause is never sent,
// and a pause longer than the window of its key does not make it unknown: at resume it is sent as a first send, its send stamped before it leaves.
// Law: FlowSettle.unsent_has_no_effect
func TestARowNeverSentIsSentAtResume(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		tuneOf(t).FlowPoll.Set(40 * time.Millisecond)
		tuneOf(t).FlowKeyWindow.Set(300 * time.Millisecond)
		t.Cleanup(func() { tuneOf(t).FlowPoll.Set(0); tuneOf(t).FlowKeyWindow.Set(0) })
		var mu sync.Mutex
		var w *flowWorld
		var run string
		var stamped []bool // at each send that reaches the api: the row says it was sent
		paused := false
		tap(t, func(next http.Handler, wr http.ResponseWriter, r *http.Request) {
			body, _ := io.ReadAll(r.Body)
			r.Body = io.NopCloser(bytes.NewReader(body))
			mu.Lock()
			world, id, first := w, run, !paused && r.Method == "POST" && r.URL.Path == "/flow_steps" && bytes.Contains(body, []byte(`"mk"`))
			paused = paused || first
			mu.Unlock()
			if r.Method == "POST" && r.URL.Path == "/refunds" {
				var n int
				err := world.pool.QueryRow(r.Context(), `SELECT count(*) FROM flow_steps WHERE flow_run_id = $1 AND node = 'mk' AND sends = 1 AND sent_at IS NOT NULL AND last_sent_at = sent_at`, id).Scan(&n)
				mu.Lock()
				stamped = append(stamped, err == nil && n == 1)
				mu.Unlock()
			}
			next.ServeHTTP(wr, r)
			if first { // the row is made: the run is paused before its send
				if code := world.move(id, "pause"); code != 200 {
					t.Errorf("pause: %d", code)
				}
			}
		})
		world := newFlowWorld(t, mk)
		fid, vid := world.flow("paused", defOf(delayed, mkStep))
		world.rows(fid)
		id := world.start(fid, vid, "bob", "", "k1")
		mu.Lock()
		w, run = world, id
		mu.Unlock()
		world.until(id, fl.RunPaused)
		st := world.stepRows(id, "mk")
		if len(st) != 1 || st[0]["status"] != fl.StepActive || st[0][fl.FieldSends] != nil || st[0][fl.FieldSentAt] != nil {
			t.Fatalf("the row of the paused step: %v", st)
		}
		waitUntil(t, time.Now().Add(500*time.Millisecond)) // longer than the window of the key
		world.mustMove(id, "resume")
		world.until(id, fl.RunCompleted)
		mu.Lock()
		defer mu.Unlock()
		if st := world.stepRows(id, "mk"); len(st) != 1 || st[0]["status"] != fl.StepCompleted || world.effects() != 1 || !slices.Equal(stamped, []bool{true}) {
			t.Errorf("the step %v, %d effects, stamped before each send %v", st, world.effects(), stamped)
		}
	})
}

func TestSettlementKeepsExplicitNullInAnOutput(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		settleWindows(t)
		_, allow := sendsLostOf(t, true, func(r *http.Request) bool {
			return r.Method == "PATCH" && strings.HasPrefix(r.URL.Path, "/bookings/")
		})
		w := termWorld(t, mk)
		id := w.make("/bookings", `{"qty":1,"meta":{"x":null}}`)
		step := `{"stepId":"change","operationId":"patch_booking","parameters":{"id":"` + id + `"},"requestBody":{"qty":2},"outputs":{"meta":"$response.body#/meta","due":"$response.body#/due"}}`
		fid, vid := w.flowOf("settled", step)
		run := w.startIn(map[string]any{"amount": 1}, fid, vid, "bob", "", "settle")
		w.until(run, fl.RunIncident)
		row := w.steps(run)["change"]
		if codeOf(row) != fl.IncidentOutcomeUnknown {
			t.Fatalf("expected a lost answer: %v", row)
		}
		landedAfter(t, row)
		allow()
		if code, m := w.settle(run, `{"node":"change","landed":true}`); code != 200 {
			t.Fatalf("settle: %d %v", code, m)
		}
		if got := mustJSON(w.steps(run)["change"]["outcome"]); got != `{"ok":{"meta":{"x":null}}}` {
			t.Errorf("settlement changed the output: %s", got)
		}
	})
}
