// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	fl "github.com/agentum-cloud/z0/internal/flow"
	"github.com/agentum-cloud/z0/internal/flow/driver"
	"github.com/agentum-cloud/z0/internal/model"
)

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
// and its answer was lost; "landed" carries each output the step declares and no other, and its id must be the refund's. z0 stores what its own read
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
		for _, bad := range []string{`{"node":"a","landed":true}`, `{"node":"a","landed":true,"outputs":{"rid":"` + rid + `"}}`,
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
