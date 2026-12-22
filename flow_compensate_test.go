// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"bytes"
	"context"
	"encoding/json"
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
	"github.com/agentum-cloud/z0/pgtest"
)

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

// aDone waits for the step `a` of the run to be completed: the run has a step that compensate can undo (18.42).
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
				// the test's driveNow and the outbox's delivery may both send a request under one key (no lock serialises two drives of a run, L1):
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
		if r := w.run(run); r["node"] != "b" || r["incident_code"] != fl.IncidentUndo { // 18.38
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
		// F11: compensate clears the incident's node and incident_code (mutant X: the `rec["node"], rec[FieldIncidentCode] = nil, nil` of ActionCompensate removed in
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

// TestUndoTheRulesRefuseIsARefusedRowAndAnIncident (F13): the rules say no to the undo of a step (a deny row on the flow's delete of a refund): the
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
// completed step undone (18.42: compensate has a target, a step that declares compensate was sent).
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
// under -race the compensation took more than one Patience in all (nightly 2026-12-18, "never: the run is compensated"), though no write waited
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
		if got := calls(); len(got) != 101 {
			t.Errorf("%d undo calls, want 101 (99, and the first refused twice)", len(got))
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
