// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	fl "github.com/agentum-cloud/z0/internal/flow"
)

// The tests of the wait step (docs/flow-engine-draft.md §5 items 6 to 11). The record waited for is a refund: `paidUntil` is TRUE once it is paid
// (a move, which never goes back), `noteOK` while its note says ok (which goes back and forth, for the tests of the level).
const (
	paidUntil = `{"field":"status","eq":"paid"}`
	noteOK    = `{"field":"note","eq":"ok"}`
)

// waitDef is a flow that waits for the refund of its input and then makes a refund of its own (the effect that must happen once or not at all).
func waitDef(until, timeout string) string {
	t := ""
	if timeout != "" {
		t = `,"timeout":"` + timeout + `"`
	}
	return `{"trigger":{"type":"refund.patch"},"steps":[{"stepId":"approval","wait":{"record":{"resource":"refund","id":"$input.id"},"until":` + until + t + `}},` + mkStep + `]}`
}

// quickPoll makes P of the polls 100 milliseconds for the test.
func quickPoll(t *testing.T) {
	t.Helper()
	flowWaitPollTest = 100 * time.Millisecond
	t.Cleanup(func() { flowWaitPollTest = 0 })
}

// refund makes a refund with the body and answers its id.
func (w *flowWorld) refund(body string) string { return w.make("/refunds", body) }

// etag is the version of the record at path.
func (w *flowWorld) etag(path string) string {
	w.t.Helper()
	_, h, _ := hdo(w.t, "GET", w.base+path, "")
	return h.Get("ETag")
}

// patch merges body into the refund and fails the test when it is refused.
func (w *flowWorld) patch(id, body string) {
	w.t.Helper()
	code, _, b := hdo(w.t, "PATCH", w.base+"/refunds/"+id, body, "If-Match", w.etag("/refunds/"+id), "Content-Type", "application/merge-patch+json")
	if code != 200 {
		w.t.Fatalf("PATCH /refunds/%s %s: %d %s", id, body, code, b)
	}
}

// pay is the move that makes `paidUntil` TRUE.
func (w *flowWorld) pay(id string) {
	w.t.Helper()
	if code, _, b := hdo(w.t, "POST", w.base+"/refunds/"+id+"/pay", "", "If-Match", w.etag("/refunds/"+id)); code != 200 {
		w.t.Fatalf("pay: %d %s", code, b)
	}
}

// waitOn makes a flow of the definition (the flow may do all the refund table says), and a run of it for the refund.
func (w *flowWorld) waitOn(def, refund string) (fid, run string) {
	w.t.Helper()
	fid, vid := w.flow("approve", def)
	w.rows(fid)
	return fid, w.startIn(map[string]any{"id": refund}, fid, vid, "bob", refund, "k-"+refund)
}

// waits are the rows of flow_waits of the run.
func (w *flowWorld) waits(run string) []map[string]any {
	_, page := w.call("GET", "/flow_waits?flow_run_id="+run, "")
	items, _ := page["items"].([]any)
	var out []map[string]any
	for _, x := range items {
		out = append(out, x.(map[string]any))
	}
	return out
}

// eventually waits up to ten seconds for f.
func eventually(t *testing.T, what string, f func() bool) {
	t.Helper()
	for range 400 {
		if f() {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("never: %s", what)
}

func (w *flowWorld) waitStatus(run string) string {
	if ws := w.waits(run); len(ws) == 1 {
		s, _ := ws[0]["status"].(string)
		return s
	}
	return ""
}

func codeOf(row map[string]any) string {
	b, _ := json.Marshal(row["outcome"])
	var o struct {
		No struct{ Code string }
	}
	_ = json.Unmarshal(b, &o)
	return o.No.Code
}

// TestMatchedAtRegistration: a record approved before the run reaches the wait is seen by the registration, in its own transaction: the wait is made
// matched, the run does not park, and the next step is made once.
func TestMatchedAtRegistration(t *testing.T) {
	onBothStores(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		rec := w.refund(`{"amount":100}`)
		w.pay(rec)
		_, run := w.waitOn(waitDef(paidUntil, "1h"), rec)
		if got := w.ends(run); got != fl.RunDone {
			t.Fatalf("%s: %v %v", got, w.steps(run), w.waits(run))
		}
		ws := w.waits(run)
		if len(ws) != 1 || ws[0]["status"] != fl.WaitMatched || ws[0]["woken_by"] != nil || ws[0]["deadline_kind"] != fl.DeadlineDuration || ws[0]["version"] != float64(1) { // version 1: made matched, never settled
			t.Errorf("the wait: %v", ws)
		}
		st := w.steps(run)
		if st["approval"]["status"] != fl.StepCompleted || st["mk"]["status"] != fl.StepCompleted {
			t.Errorf("the steps: %v", st)
		}
		if b, _ := json.Marshal(st["approval"]["outcome"]); string(b) != `{"ok":{"outcome":"matched"}}` {
			t.Errorf("the outcome of the wait: %s", b)
		}
		if n := len(w.refunds()); n != 2 { // the one waited for and the effect, once
			t.Errorf("%d refunds", n)
		}
	})
}

// TestTimeoutIsIncidentNoSend: a wait that is not matched by its deadline ends in timeout, the run is an incident (wait_timeout, kept on the row of
// the step), and what follows the wait is never sent.
func TestTimeoutIsIncidentNoSend(t *testing.T) {
	onBothStores(t, func(t *testing.T, mk appMaker) {
		quickPoll(t)
		w := newFlowWorld(t, mk)
		rec := w.refund(`{"amount":100}`)
		_, run := w.waitOn(waitDef(paidUntil, "1s"), rec)
		if got := w.ends(run); got != fl.RunIncident {
			t.Fatalf("%s: %v %v", got, w.steps(run), w.waits(run))
		}
		st := w.steps(run)
		if w.waitStatus(run) != fl.WaitTimeout || st["approval"]["status"] != fl.StepFailed || codeOf(st["approval"]) != fl.IncidentWaitTimeout || st["mk"] != nil {
			t.Errorf("the wait %v, the steps %v", w.waits(run), st)
		}
		if n := len(w.refunds()); n != 1 {
			t.Errorf("%d refunds", n)
		}
	})
}

// TestTimeoutOnlyIfNotTrue: an approval that commits between the timer and the settle wins: at the settle `until` is TRUE, and TRUE is matched
// whatever the clock says.
func TestTimeoutOnlyIfNotTrue(t *testing.T) {
	onBothStores(t, func(t *testing.T, mk appMaker) {
		quickPoll(t)
		var w *flowWorld
		var rec string
		var once sync.Once
		tap(t, func(next http.Handler, wr http.ResponseWriter, r *http.Request) {
			if r.Method == "PATCH" && strings.HasPrefix(r.URL.Path, "/flow_waits/") && w != nil {
				_, ws := w.call("GET", "/flow_waits?limit=10", "")
				items, _ := ws["items"].([]any)
				if len(items) == 1 {
					d, _ := time.Parse(time.RFC3339Nano, items[0].(map[string]any)["deadline"].(string))
					if !time.Now().Before(d) {
						once.Do(func() { w.pay(rec) }) // the timer is due, the approval commits just before the settle
					}
				}
			}
			next.ServeHTTP(wr, r)
		})
		w = newFlowWorld(t, mk)
		rec = w.refund(`{"amount":100}`)
		_, run := w.waitOn(waitDef(paidUntil, "1s"), rec)
		if got := w.ends(run); got != fl.RunDone {
			t.Fatalf("%s: %v %v", got, w.steps(run), w.waits(run))
		}
		if w.waitStatus(run) != fl.WaitMatched || len(w.refunds()) != 2 {
			t.Errorf("the wait %v, %d refunds", w.waits(run), len(w.refunds()))
		}
	})
}

// TestLevelNotEdge: the wait is on the state of the record when it is settled, not on what was written: an approval that is taken back before the
// settle leaves the run waiting.
func TestLevelNotEdge(t *testing.T) {
	onBothStores(t, func(t *testing.T, mk appMaker) {
		quickPoll(t)
		var closed atomic.Bool
		open := make(chan struct{})
		tap(t, func(next http.Handler, wr http.ResponseWriter, r *http.Request) {
			if closed.Load() && strings.HasPrefix(r.URL.Path, "/flow_waits") {
				<-open
			}
			next.ServeHTTP(wr, r)
		})
		w := newFlowWorld(t, mk)
		rec := w.refund(`{"amount":100,"note":"x"}`)
		_, run := w.waitOn(waitDef(noteOK, "1h"), rec)
		eventually(t, "the wait is made", func() bool { return w.waitStatus(run) == fl.WaitWaiting })
		closed.Store(true)
		time.Sleep(300 * time.Millisecond) // a delivery that was past the gate ends
		w.patch(rec, `{"note":"ok"}`)
		w.patch(rec, `{"note":"x"}`)
		close(open)
		time.Sleep(time.Second)
		if s, _ := w.run(run)["status"].(string); s != fl.RunRunning || w.waitStatus(run) != fl.WaitWaiting || len(w.refunds()) != 1 {
			t.Fatalf("approved and taken back: the run %v, the wait %v, %d refunds", w.run(run)["status"], w.waits(run), len(w.refunds()))
		}
		w.patch(rec, `{"note":"ok"}`)
		if got := w.ends(run); got != fl.RunDone || len(w.refunds()) != 2 {
			t.Fatalf("%s: %v", got, w.steps(run))
		}
	})
}

// TestUndeterminedKeepsWaiting: a condition on a field that is NULL is not TRUE: the run goes on waiting, sends nothing, and the deadline ends it.
func TestUndeterminedKeepsWaiting(t *testing.T) {
	onBothStores(t, func(t *testing.T, mk appMaker) {
		quickPoll(t)
		w := newFlowWorld(t, mk)
		rec := w.refund(`{"amount":100}`) // no note: NULL
		_, run := w.waitOn(waitDef(noteOK, "2s"), rec)
		eventually(t, "the wait is made", func() bool { return w.waitStatus(run) == fl.WaitWaiting })
		time.Sleep(700 * time.Millisecond)
		if s, _ := w.run(run)["status"].(string); s != fl.RunRunning || w.waitStatus(run) != fl.WaitWaiting {
			t.Fatalf("the run %v, the wait %v", w.run(run)["status"], w.waits(run))
		}
		if got := w.ends(run); got != fl.RunIncident || codeOf(w.steps(run)["approval"]) != fl.IncidentWaitTimeout || len(w.refunds()) != 1 {
			t.Fatalf("%s: %v", got, w.steps(run))
		}
	})
}

// TestStepRowAfterMatch: the row of the step that follows a wait is made when the wait has ended, so a wait longer than the window of the key does
// not use the window up: the send is made, lost, made again under the same key, once.
func TestStepRowAfterMatch(t *testing.T) {
	onBothStores(t, func(t *testing.T, mk appMaker) {
		quickPoll(t)
		flowPoll, flowKeyWindow = 50*time.Millisecond, 1500*time.Millisecond
		t.Cleanup(func() { flowPoll, flowKeyWindow = 10*time.Second, 23*time.Hour })
		var mu sync.Mutex
		var keys []string
		lost := false
		tap(t, func(next http.Handler, wr http.ResponseWriter, r *http.Request) {
			if r.Method != "POST" || r.URL.Path != "/refunds" {
				next.ServeHTTP(wr, r)
				return
			}
			mu.Lock()
			keys = append(keys, r.Header.Get("Idempotency-Key"))
			first := !lost
			lost = true
			mu.Unlock()
			if first {
				next.ServeHTTP(httptest.NewRecorder(), r) // it lands
				wr.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			next.ServeHTTP(wr, r)
		})
		w := newFlowWorld(t, mk)
		rec := w.refund(`{"amount":100}`)
		_, run := w.waitOn(waitDef(paidUntil, "1h"), rec)
		time.Sleep(2500 * time.Millisecond) // longer than the window of the key
		w.pay(rec)
		if got := w.ends(run); got != fl.RunDone {
			t.Fatalf("%s: %v", got, w.steps(run))
		}
		mu.Lock()
		defer mu.Unlock()
		if len(keys) != 2 || keys[0] != keys[1] || keys[0] != run+":mk:1" || codeOf(w.steps(run)["mk"]) == "outcome_unknown" || len(w.refunds()) != 2 {
			t.Errorf("keys %v, step %v, %d refunds", keys, w.steps(run)["mk"], len(w.refunds()))
		}
	})
}

// TestWaitSurvivesRestart: the row of the wait is the state: a second runner (another delivery of the run, as after a restart) finds it, registers
// nothing and waits; the approval then ends the one wait and the run goes on once.
func TestWaitSurvivesRestart(t *testing.T) {
	onBothStores(t, func(t *testing.T, mk appMaker) {
		quickPoll(t)
		w := newFlowWorld(t, mk)
		rec := w.refund(`{"amount":100}`)
		_, run := w.waitOn(waitDef(paidUntil, "1h"), rec)
		eventually(t, "the wait is made", func() bool { return w.waitStatus(run) == fl.WaitWaiting })
		second := &flowRunner{e: w.app.flow, ctx: w.app.carry(t.Context()), api: w.app.engineAPI, id: run}
		if err := second.drive(); err == nil {
			t.Error("the second runner did not wait")
		}
		if n := len(w.waits(run)); n != 1 || len(w.steps(run)) != 0 {
			t.Fatalf("the second runner made rows: %v %v", w.waits(run), w.steps(run))
		}
		w.pay(rec)
		if got := w.ends(run); got != fl.RunDone || len(w.refunds()) != 2 || len(w.waits(run)) != 1 {
			t.Fatalf("%s: %v", got, w.steps(run))
		}
	})
}

// TestPollSettlesWithinP: with no wake (the lookup of the waits of a written record answers none), the run's own row looks again within P and
// settles the wait: a poll settle leaves woken_by empty.
func TestPollSettlesWithinP(t *testing.T) {
	onBothStores(t, func(t *testing.T, mk appMaker) {
		flowWaitPollTest = 300 * time.Millisecond
		t.Cleanup(func() { flowWaitPollTest = 0 })
		tap(t, func(next http.Handler, wr http.ResponseWriter, r *http.Request) {
			if r.Method == "GET" && r.URL.Path == "/flow_waits" && r.URL.Query().Get("target_id") != "" { // the wake's lookup
				wr.Header().Set("Content-Type", "application/json")
				_, _ = wr.Write([]byte(`{"items":[]}`))
				return
			}
			next.ServeHTTP(wr, r)
		})
		w := newFlowWorld(t, mk)
		rec := w.refund(`{"amount":100}`)
		_, run := w.waitOn(waitDef(paidUntil, "1h"), rec)
		eventually(t, "the wait is made", func() bool { return w.waitStatus(run) == fl.WaitWaiting })
		t0 := time.Now()
		w.pay(rec)
		if got := w.ends(run); got != fl.RunDone {
			t.Fatalf("%s: %v", got, w.steps(run))
		}
		if d := time.Since(t0); d > 3*time.Second {
			t.Errorf("settled after %v, P is 300ms", d)
		}
		if ws := w.waits(run); len(ws) != 1 || ws[0]["status"] != fl.WaitMatched || ws[0]["woken_by"] != nil {
			t.Errorf("the wait: %v", ws)
		}
	})
}

// TestWaitDeadlineIsAbsoluteAndBounded: a wait that names no timeout gets the setting's (7 days), stored as an instant of the database's clock,
// kind duration; the setting itself cannot exceed 90 days.
func TestWaitDeadlineIsAbsoluteAndBounded(t *testing.T) {
	onBothStores(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		rec := w.refund(`{"amount":100}`)
		_, run := w.waitOn(waitDef(paidUntil, ""), rec)
		eventually(t, "the wait is made", func() bool { return w.waitStatus(run) == fl.WaitWaiting })
		d, err := time.Parse(time.RFC3339Nano, w.waits(run)[0]["deadline"].(string))
		if err != nil || time.Until(d) < 7*24*time.Hour-time.Minute || time.Until(d) > 7*24*time.Hour+time.Minute {
			t.Errorf("deadline %v (%v)", w.waits(run)[0]["deadline"], err)
		}
		if flowWaitTimeout.Max != 90*24*time.Hour || flowWaitPoll.Min != 10*time.Second || flowWaitPoll.Max != time.Hour {
			t.Errorf("bounds %v %v %v", flowWaitTimeout.Max, flowWaitPoll.Min, flowWaitPoll.Max)
		}
	})
}

// engineWait is a request to flow_waits of the wait of the run through the api of the engine's handler: the status and the body.
func (w *flowWorld) engineWait(run, method, body string) (int, string) {
	w.t.Helper()
	ws := w.waits(run)
	if len(ws) != 1 {
		w.t.Fatalf("waits %v", ws)
	}
	id := ws[0]["id"].(string)
	ctx := w.app.carry(w.t.Context())
	_, h, _ := apiReq(ctx, w.app.engineAPI, "GET", "/flow_waits/"+id, "")
	code, _, b := apiReq(ctx, w.app.engineAPI, method, "/flow_waits/"+id, body, "If-Match", h.Get("ETag"), "Content-Type", "application/merge-patch+json")
	return code, b
}

// TestSettleOnlyFromWaiting: a wait that has ended is not settled again, whatever the write says.
func TestSettleOnlyFromWaiting(t *testing.T) {
	onBothStores(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		rec := w.refund(`{"amount":100}`)
		w.pay(rec)
		_, run := w.waitOn(waitDef(paidUntil, "1h"), rec)
		if got := w.ends(run); got != fl.RunDone {
			t.Fatalf("%s", got)
		}
		for _, body := range []string{`{"woken_by":null}`, `{"status":"timeout"}`} {
			if code, b := w.engineWait(run, "PATCH", body); code != 422 || !strings.Contains(b, "not_waiting") {
				t.Errorf("%s: %d %s", body, code, b)
			}
		}
		if w.waitStatus(run) != fl.WaitMatched {
			t.Errorf("the wait: %v", w.waits(run))
		}
	})
}

// TestLatePollAfterMatchKeepsMatched: a wait that matched stays matched: the record taken back and the deadline gone by, a late poll finds the
// wait ended, and the exit is the one.
func TestLatePollAfterMatchKeepsMatched(t *testing.T) {
	onBothStores(t, func(t *testing.T, mk appMaker) {
		quickPoll(t)
		w := newFlowWorld(t, mk)
		rec := w.refund(`{"amount":100,"note":"x"}`)
		_, run := w.waitOn(waitDef(noteOK, "1s"), rec)
		eventually(t, "the wait is made", func() bool { return w.waitStatus(run) == fl.WaitWaiting })
		w.patch(rec, `{"note":"ok"}`)
		if got := w.ends(run); got != fl.RunDone {
			t.Fatalf("%s: %v", got, w.steps(run))
		}
		w.patch(rec, `{"note":"x"}`)
		time.Sleep(1200 * time.Millisecond) // past the deadline
		if code, b := w.engineWait(run, "PATCH", `{"woken_by":null}`); code != 422 || !strings.Contains(b, "not_waiting") {
			t.Errorf("a late settle: %d %s", code, b)
		}
		if st := w.steps(run); w.waitStatus(run) != fl.WaitMatched || st["approval"]["status"] != fl.StepCompleted || len(w.refunds()) != 2 {
			t.Errorf("the wait %v, the steps %v, %d refunds", w.waits(run), st, len(w.refunds()))
		}
	})
}

// TestRegistrationReadRefused: a run that may not read the record it waits for has no wait: the registration is refused before `until` is judged,
// the step is failed wait_read_refused, the run an incident, and nothing is sent.
func TestRegistrationReadRefused(t *testing.T) {
	onBothStores(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		rec := w.refund(`{"amount":100}`)
		w.pay(rec) // `until` is TRUE: only the refusal can stop the run
		fid, vid := w.flow("approve", waitDef(paidUntil, "1h"))
		deny := `{"key":"noread","when":{"all":[{"field":"$request.action","eq":"get"},{"field":"$actor.id","eq":"` + fid + `"}]},"then":{"effect":"deny"}}`
		activate(t, w.app, "", Refund{}, `[`+deny+`,`+refundRows(fid)[1:])
		run := w.startIn(map[string]any{"id": rec}, fid, vid, "bob", rec, "k1")
		if got := w.ends(run); got != fl.RunIncident {
			t.Fatalf("%s: %v", got, w.steps(run))
		}
		st := w.steps(run)
		if len(w.waits(run)) != 0 || st["approval"]["status"] != fl.StepFailed || codeOf(st["approval"]) != fl.IncidentWaitReadRefused || st["mk"] != nil || len(w.refunds()) != 1 {
			t.Errorf("waits %v, steps %v, %d refunds", w.waits(run), st, len(w.refunds()))
		}
	})
}

// TestWaitRecordGone: a record that is deleted while a run waits for it ends the wait gone and the run in an incident (wait_record_gone).
func TestWaitRecordGone(t *testing.T) {
	onBothStores(t, func(t *testing.T, mk appMaker) {
		quickPoll(t)
		w := newFlowWorld(t, mk)
		rec := w.refund(`{"amount":100}`)
		_, run := w.waitOn(waitDef(paidUntil, "1h"), rec)
		eventually(t, "the wait is made", func() bool { return w.waitStatus(run) == fl.WaitWaiting })
		if code, _, b := hdo(t, "DELETE", w.base+"/refunds/"+rec, "", "If-Match", w.etag("/refunds/"+rec)); code != 204 && code != 200 {
			t.Fatalf("DELETE: %d %s", code, b)
		}
		if got := w.ends(run); got != fl.RunIncident {
			t.Fatalf("%s: %v", got, w.steps(run))
		}
		if w.waitStatus(run) != fl.WaitGone || codeOf(w.steps(run)["approval"]) != fl.IncidentWaitRecordGone {
			t.Errorf("the wait %v, the steps %v", w.waits(run), w.steps(run))
		}
	})
}
