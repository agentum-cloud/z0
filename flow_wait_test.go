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
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	fl "github.com/agentum-cloud/z0/internal/flow"
	"github.com/agentum-cloud/z0/internal/flow/driver"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/outbox"
	"github.com/agentum-cloud/z0/pgtest"
)

// The tests of the wait step (docs/flow.md, "Waiting"). The record waited for is a refund: `paidUntil` is TRUE once it is paid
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
	tuneOf(t).FlowWaitPoll.Set(100 * time.Millisecond)
	t.Cleanup(func() { tuneOf(t).FlowWaitPoll.Set(0) })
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

// eventually waits for f, up to pgtest.Patience.
func eventually(t *testing.T, what string, f func() bool) {
	t.Helper()
	for end := time.Now().Add(pgtest.Patience); !f(); time.Sleep(25 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("never: %s", what)
		}
	}
}

// waitUntil waits for the wall clock to reach at, for an instant of the database that the app's own clock must have passed.
func waitUntil(t *testing.T, at time.Time) {
	t.Helper()
	eventually(t, "the clock reaches "+at.Format(time.RFC3339Nano), func() bool { return !time.Now().Before(at) })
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
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		rec := w.refund(`{"amount":100}`)
		w.pay(rec)
		_, run := w.waitOn(waitDef(paidUntil, "1h"), rec)
		if got := w.ends(run); got != fl.RunCompleted {
			t.Fatalf("%s: %v %v", got, w.steps(run), w.waits(run))
		}
		ws := w.waits(run)
		if len(ws) != 1 || ws[0]["status"] != fl.WaitMatched || ws[0]["wake_event_id"] != nil || ws[0]["deadline_kind"] != fl.DeadlineDuration || ws[0]["version"] != float64(1) { // version 1: made matched, never settled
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
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		quickPoll(t)
		w := newFlowWorld(t, mk)
		rec := w.refund(`{"amount":100}`)
		_, run := w.waitOn(waitDef(paidUntil, "1s"), rec)
		if got := w.ends(run); got != fl.RunIncident {
			t.Fatalf("%s: %v %v", got, w.steps(run), w.waits(run))
		}
		st := w.steps(run)
		if w.waitStatus(run) != fl.WaitTimedOut || st["approval"]["status"] != fl.StepFailed || codeOf(st["approval"]) != fl.IncidentWaitTimeout || st["mk"] != nil {
			t.Errorf("the wait %v, the steps %v", w.waits(run), st)
		}
		if r := w.run(run); r["incident_code"] != fl.IncidentWaitTimeout || r["node"] != "approval" { // 18.38: the run says why
			t.Errorf("the run says %v at %v", r["incident_code"], r["node"])
		}
		if n := len(w.refunds()); n != 1 {
			t.Errorf("%d refunds", n)
		}
	})
}

// TestUntilIsJudgedOnWhatTheRunReads: `until` reads the record as the run's get shows it. The rows hide `status` from the flow, so a refund that is
// paid already is not seen paid: the condition is undetermined, the wait goes on to its deadline and ends in timeout. With the field shown it is
// matched at once (the control), so the mask is the only difference.
func TestUntilIsJudgedOnWhatTheRunReads(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		quickPoll(t)
		for _, c := range []struct{ shown, ends string }{{`["amount","note"]`, fl.RunIncident}, {`["amount","note","status"]`, fl.RunCompleted}} {
			w := newFlowWorld(t, mk)
			fid, vid := w.flow("approve", waitDef(paidUntil, "1s"))
			who := `{"field":"$actor.id","eq":"` + fid + `"}`
			doc := tableOf(`[{"key":"people","when":{"field":"$request.kind","eq":"person"},"then":{"effect":"allow"}},` +
				`{"key":"flow-reads","when":{"all":[` + who + `,{"field":"$request.action","in":["get","list"]}]},"then":{"effect":"allow","fields":` + c.shown + `}},` +
				`{"key":"flow-writes","when":{"all":[` + who + `,{"field":"$request.action","in":["create"]}]},"then":{"effect":"allow"}}]`)
			doc["outputs"] = []any{map[string]any{"name": "effect", "values": []string{"deny", "allow"}}, map[string]any{"name": "fields", "type": "list"}}
			activateTable(t, w.app, "", Refund{}, doc)
			rec := w.refund(`{"amount":100}`)
			w.pay(rec)
			run := w.startIn(map[string]any{"id": rec}, fid, vid, "bob", rec, "k-"+rec)
			if got := w.ends(run); got != c.ends {
				t.Errorf("status shown to the flow %v: the run is %s, want %s: %v %v", c.shown, got, c.ends, w.steps(run), w.waits(run))
			}
			if c.ends == fl.RunIncident && (w.waitStatus(run) != fl.WaitTimedOut || codeOf(w.steps(run)["approval"]) != fl.IncidentWaitTimeout) {
				t.Errorf("the wait %v, the steps %v", w.waits(run), w.steps(run))
			}
		}
	})
}

// TestTimeoutOnlyIfNotTrue: an approval that commits between the timer and the settle wins: at the settle `until` is TRUE, and TRUE is matched
// whatever the clock says.
func TestTimeoutOnlyIfNotTrue(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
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
		if got := w.ends(run); got != fl.RunCompleted {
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
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		quickPoll(t)
		var closed atomic.Bool
		var past atomic.Int32 // the requests to the waits that came before the gate closed and have not ended
		open := make(chan struct{})
		tap(t, func(next http.Handler, wr http.ResponseWriter, r *http.Request) {
			if strings.HasPrefix(r.URL.Path, "/flow_waits") {
				past.Add(1) // counted before the gate is looked at, so the test that closed it and then reads 0 has seen every one past it end
				if closed.Load() {
					past.Add(-1)
					<-open
				} else {
					defer past.Add(-1)
				}
			}
			next.ServeHTTP(wr, r)
		})
		w := newFlowWorld(t, mk)
		rec := w.refund(`{"amount":100,"note":"x"}`)
		_, run := w.waitOn(waitDef(noteOK, "1h"), rec)
		eventually(t, "the wait is made", func() bool { return w.waitStatus(run) == fl.WaitWaiting })
		closed.Store(true)
		eventually(t, "the requests past the gate end", func() bool { return past.Load() == 0 })
		w.patch(rec, `{"note":"ok"}`)
		w.patch(rec, `{"note":"x"}`)
		close(open)
		w.quiet() // the deliveries the gate held have settled
		if s, _ := w.run(run)["status"].(string); s != fl.RunRunning || w.waitStatus(run) != fl.WaitWaiting || len(w.refunds()) != 1 {
			t.Fatalf("approved and taken back: the run %v, the wait %v, %d refunds", w.run(run)["status"], w.waits(run), len(w.refunds()))
		}
		w.patch(rec, `{"note":"ok"}`)
		if got := w.ends(run); got != fl.RunCompleted || len(w.refunds()) != 2 {
			t.Fatalf("%s: %v", got, w.steps(run))
		}
	})
}

// TestUndeterminedKeepsWaiting: a condition on a field that is NULL is not TRUE: the run goes on waiting, sends nothing, and the deadline ends it.
func TestUndeterminedKeepsWaiting(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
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
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		quickPoll(t)
		tuneOf(t).FlowPoll.Set(50 * time.Millisecond)
		tuneOf(t).FlowKeyWindow.Set(1500 * time.Millisecond)
		tuneOf(t).FlowSendDeadline.Set(100 * time.Millisecond) // L = 200 ms: a send again is inside the window
		t.Cleanup(func() { tuneOf(t).FlowPoll.Set(0); tuneOf(t).FlowKeyWindow.Set(0); tuneOf(t).FlowSendDeadline.Set(0) })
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
		waitUntil(t, time.Now().Add(2500*time.Millisecond)) // longer than the window of the key
		w.pay(rec)
		if got := w.ends(run); got != fl.RunCompleted {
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
// nothing and ends without a RetryAt (the wait's own row looks at it); the approval then ends the one wait and the run goes on once.
func TestWaitSurvivesRestart(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		quickPoll(t)
		w := newFlowWorld(t, mk)
		rec := w.refund(`{"amount":100}`)
		_, run := w.waitOn(waitDef(paidUntil, "1h"), rec)
		eventually(t, "the wait is made", func() bool { return w.waitStatus(run) == fl.WaitWaiting })
		second := &driver.Runner{Engine: w.app.flow, Ctx: w.app.carry(t.Context()), API: w.app.engineAPI, ID: run}
		if err := second.Drive(); err != nil {
			t.Errorf("the second runner answered %v: a run that waits asks for no look of its own", err)
		}
		if n := len(w.waits(run)); n != 1 || len(w.steps(run)) != 0 {
			t.Fatalf("the second runner made rows: %v %v", w.waits(run), w.steps(run))
		}
		w.pay(rec)
		if got := w.ends(run); got != fl.RunCompleted || len(w.refunds()) != 2 || len(w.waits(run)) != 1 {
			t.Fatalf("%s: %v", got, w.steps(run))
		}
	})
}

// TestPollSettlesWithinP: with no wake (the lookup of the waits of a written record answers none), the wait's own row looks again within P and
// ends the wait: an end by a poll leaves wake_event_id empty. The bound is half the least P an app may set, at every race scale, so a P that is not
// the test's 300 ms (the setting's minimum of 10 s, or its default) fails.
func TestPollSettlesWithinP(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		tuneOf(t).FlowWaitPoll.Set(300 * time.Millisecond)
		t.Cleanup(func() { tuneOf(t).FlowWaitPoll.Set(0) })
		tap(t, func(next http.Handler, wr http.ResponseWriter, r *http.Request) {
			if r.Method == "GET" && r.URL.Path == "/flow_waits" && r.URL.Query().Get("record_id") != "" { // the wake's lookup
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
		if got := w.ends(run); got != fl.RunCompleted {
			t.Fatalf("%s: %v", got, w.steps(run))
		}
		if d := time.Since(t0); d > flowWaitPoll.Min/2 { // the wait's deadline is an hour
			t.Errorf("settled after %v, P is 300ms", d)
		}
		if ws := w.waits(run); len(ws) != 1 || ws[0]["status"] != fl.WaitMatched || ws[0]["wake_event_id"] != nil {
			t.Errorf("the wait: %v", ws)
		}
	})
}

// TestWaitDeadlineIsAbsoluteAndBounded: a wait that names no timeout gets the setting's (7 days), stored as an instant of the database's clock,
// kind duration; the setting itself cannot exceed 90 days.
func TestWaitDeadlineIsAbsoluteAndBounded(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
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
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		rec := w.refund(`{"amount":100}`)
		w.pay(rec)
		_, run := w.waitOn(waitDef(paidUntil, "1h"), rec)
		if got := w.ends(run); got != fl.RunCompleted {
			t.Fatalf("%s", got)
		}
		for _, body := range []string{`{"wake_event_id":null}`, `{"status":"timed_out"}`} {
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
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		quickPoll(t)
		w := newFlowWorld(t, mk)
		rec := w.refund(`{"amount":100,"note":"x"}`)
		_, run := w.waitOn(waitDef(noteOK, "1s"), rec)
		eventually(t, "the wait is made", func() bool { return w.waitStatus(run) == fl.WaitWaiting })
		w.patch(rec, `{"note":"ok"}`)
		if got := w.ends(run); got != fl.RunCompleted {
			t.Fatalf("%s: %v", got, w.steps(run))
		}
		w.patch(rec, `{"note":"x"}`)
		waitUntil(t, w.deadlineOfWait(run).Add(100*time.Millisecond)) // past the deadline
		if code, b := w.engineWait(run, "PATCH", `{"wake_event_id":null}`); code != 422 || !strings.Contains(b, "not_waiting") {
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
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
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

// TestReadAsRunAsksAsAllowedDoes: the read of a wait's registration (an app without WithAuth: the actor of the context) takes the principal as
// z0.Allowed does: a visitor keeps its mark, an empty actor that is no visitor reads nothing, and so does a read inside a question.
func TestReadAsRunAsksAsAllowedDoes(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name   string
		ctx    func() context.Context
		called bool
		actor  model.Actor
	}{
		{"visitor", func() context.Context { return model.WithActor(t.Context(), model.Actor{Anonymous: true}) }, true, model.Actor{Anonymous: true}},
		{"person", func() context.Context { return model.WithActor(t.Context(), model.Actor{ID: "ann"}) }, true, model.Actor{ID: "ann"}},
		{"no actor, no visitor", func() context.Context { return t.Context() }, false, model.Actor{}},
		{"an agent without a person", func() context.Context { return model.WithActor(t.Context(), model.Actor{Via: "bot"}) }, false, model.Actor{}},
		{"inside a question", func() context.Context {
			return model.WithQuestion(model.WithActor(t.Context(), model.Actor{ID: "ann"}))
		}, false, model.Actor{}},
	} {
		var got model.Actor
		called := false
		ctx := model.WithHooked(c.ctx(), &model.Hooked{Get: func(ctx context.Context, _, _ string) (map[string]any, bool, error) {
			called, got = true, model.ActorFrom(ctx)
			return map[string]any{"id": "r"}, true, nil
		}})
		_, found, err := readAsRun(ctx, "refund", "r", nil)
		if err != nil || called != c.called || found != c.called || got.ID != c.actor.ID || got.Anonymous != c.actor.Anonymous {
			t.Errorf("%s: read %v found %v actor %+v err %v, want read %v actor %+v", c.name, called, found, got, err, c.called, c.actor)
		}
	}
}

// TestWaitRecordGone: a record that is deleted while a run waits for it ends the wait gone and the run in an incident (wait_record_gone).
func TestWaitRecordGone(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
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

// The tests of the wake: a write of the record a run waits for wakes that run, whatever version is in force, through one row of the write's
// own; the poll of the wait's own row is the net under it, and the tests that name the wake keep P at its default of five minutes, so that only
// the wake can end a wait inside them.

// rowsFor lets a person do everything and each of the flows do what the refund table says of them: all of it.
func (w *flowWorld) rowsFor(flows ...string) {
	rows := `{"key":"people","when":{"field":"$request.kind","eq":"person"},"then":{"effect":"allow"}}`
	for i, f := range flows {
		rows += `,{"key":"flow` + string(rune('a'+i)) + `","when":{"field":"$actor.id","eq":"` + f + `"},"then":{"effect":"allow"}}`
	}
	activate(w.t, w.app, "", Refund{}, "["+rows+"]")
}

// runsOfVersion are the runs of the version.
func (w *flowWorld) runsOfVersion(version string) []map[string]any {
	_, page := w.call("GET", "/flow_runs?flow_version_id="+version, "")
	items, _ := page["items"].([]any)
	var out []map[string]any
	for _, x := range items {
		out = append(out, x.(map[string]any))
	}
	return out
}

// payQuiet is pay for a goroutine of a test: it answers the status and never stops the test.
func (w *flowWorld) payQuiet(id string) int {
	_, h, _ := hdo(w.t, "GET", w.base+"/refunds/"+id, "")
	req, _ := http.NewRequest("POST", w.base+"/refunds/"+id+"/pay", nil)
	req.Header.Set("If-Match", h.Get("ETag"))
	r, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0
	}
	_ = r.Body.Close()
	return r.StatusCode
}

// countLookups counts the waits lookups the wake makes for each record (GET /flow_waits with a record_id).
func countLookups(t *testing.T, mu *sync.Mutex, got map[string]int, then func(next http.Handler, wr http.ResponseWriter, r *http.Request)) {
	t.Helper()
	tap(t, func(next http.Handler, wr http.ResponseWriter, r *http.Request) {
		if id := r.URL.Query().Get("record_id"); r.Method == "GET" && r.URL.Path == "/flow_waits" && id != "" {
			mu.Lock()
			got[id]++
			mu.Unlock()
		}
		if then != nil {
			then(next, wr, r)
			return
		}
		next.ServeHTTP(wr, r)
	})
}

// TestNoLostWake: the record is written before, during and after the registration of the wait, by a writer and a run that start together (the
// order shifted at random), and every wait is matched, though P is five minutes: the registration reads the record and the write's Match reads
// the waits, each in its own SERIALIZABLE transaction, so one of them sees the other or the database aborts one and the retry does.
func TestNoLostWake(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		fid, vid := w.flow("approve", waitDef(paidUntil, "1h"))
		w.rows(fid)
		const n = 24
		recs, runs := make([]string, n), make([]string, n)
		var wg sync.WaitGroup
		for i := range n {
			recs[i] = w.refund(`{"amount":100}`)
			wg.Add(1)
			go func() {
				defer wg.Done()
				if i%2 == 0 {
					time.Sleep(time.Duration(i%6) * time.Millisecond)
				}
				if code := w.payQuiet(recs[i]); code != 200 {
					t.Errorf("pay %d: %d", i, code)
				}
			}()
			if i%2 == 1 {
				time.Sleep(time.Duration(i%6) * time.Millisecond)
			}
			runs[i] = w.startIn(map[string]any{"id": recs[i]}, fid, vid, "bob", recs[i], "k-"+recs[i])
		}
		wg.Wait()
		for i, run := range runs {
			if got := w.ends(run); got != fl.RunCompleted {
				t.Fatalf("run %d is %s: %v %v", i, got, w.steps(run), w.waits(run))
			}
			if s := w.waitStatus(run); s != fl.WaitMatched {
				t.Errorf("run %d: the wait is %q", i, s)
			}
		}
		if got := len(w.refunds()); got != 2*n {
			t.Errorf("%d refunds, want %d", got, 2*n)
		}
	})
}

// TestSettleOnce: the timer (the poll), the wake and the approval together, and the wake delivered again, end the wait once: one settle, one step row,
// one effect.
func TestSettleOnce(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		quickPoll(t)
		w := newFlowWorld(t, mk)
		rec := w.refund(`{"amount":100}`)
		_, run := w.waitOn(waitDef(paidUntil, "1h"), rec)
		eventually(t, "the wait is made", func() bool { return w.waitStatus(run) == fl.WaitWaiting })
		var wg sync.WaitGroup
		for range 4 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				r := &driver.Runner{Engine: w.app.flow, Ctx: w.app.carry(t.Context()), API: w.app.engineAPI, ID: run}
				for range 5 {
					_ = r.Wake(Event{ID: "redelivered", Resource: "refund", RecordID: rec})
					_ = r.Drive()
					time.Sleep(10 * time.Millisecond)
				}
			}()
		}
		w.pay(rec)
		wg.Wait()
		if got := w.ends(run); got != fl.RunCompleted {
			t.Fatalf("%s: %v", got, w.steps(run))
		}
		ws := w.waits(run)
		if len(ws) != 1 || ws[0]["status"] != fl.WaitMatched || ws[0]["version"] != float64(2) || len(w.steps(run)) != 2 || len(w.refunds()) != 2 {
			t.Errorf("the wait %v, the steps %v, %d refunds", ws, w.steps(run), len(w.refunds()))
		}
		(&driver.Runner{Engine: w.app.flow, Ctx: w.app.carry(t.Context()), API: w.app.engineAPI, ID: run}).Wake(Event{ID: "again", Resource: "refund", RecordID: rec}) //nolint:errcheck // nothing waits
		if n := len(w.refunds()); n != 2 {
			t.Errorf("a wake delivered after the end made %d refunds", n)
		}
	})
}

// TestCrashAfterSettle: the requests after the settle of the wait fail for a while: the row the settle left in its own transaction drives the run on
// once they answer, and does the next step, once.
func TestCrashAfterSettle(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		quickPoll(t)
		tuneOf(t).FlowPoll.Set(50 * time.Millisecond)
		t.Cleanup(func() { tuneOf(t).FlowPoll.Set(0) })
		var mu sync.Mutex
		settled, dead := false, 0
		tap(t, func(next http.Handler, wr http.ResponseWriter, r *http.Request) {
			mu.Lock()
			fail := settled && dead < 4
			if fail {
				dead++
			}
			mu.Unlock()
			if fail {
				wr.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			next.ServeHTTP(wr, r)
			if r.Method == "PATCH" && strings.HasPrefix(r.URL.Path, "/flow_waits/") {
				if rec, ok := wr.(*httptest.ResponseRecorder); ok && rec.Code == 200 {
					mu.Lock()
					settled = true
					mu.Unlock()
				}
			}
		})
		w := newFlowWorld(t, mk)
		rec := w.refund(`{"amount":100}`)
		_, run := w.waitOn(waitDef(paidUntil, "1h"), rec)
		eventually(t, "the wait is made", func() bool { return w.waitStatus(run) == fl.WaitWaiting })
		w.pay(rec)
		if got := w.ends(run); got != fl.RunCompleted || len(w.refunds()) != 2 || w.steps(run)["mk"]["status"] != fl.StepCompleted {
			t.Fatalf("%s: %v, %d refunds", got, w.steps(run), len(w.refunds()))
		}
		mu.Lock()
		defer mu.Unlock()
		if dead == 0 {
			t.Error("no request was made to fail: the crash was not made")
		}
	})
}

// TestStaleWakeOnLaterWait: a run waits twice for the same record in a row; a wake of the first delivered again while it waits the second settles
// the second by what the record is now: not yet, so it waits on, and the real write then ends it once.
func TestStaleWakeOnLaterWait(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		def := `{"trigger":{"type":"refund.patch"},"steps":[` +
			`{"stepId":"first","wait":{"record":{"resource":"refund","id":"$input.id"},"until":` + paidUntil + `,"timeout":"1h"}},` +
			`{"stepId":"second","wait":{"record":{"resource":"refund","id":"$input.id"},"until":{"field":"note","eq":"two"},"timeout":"1h"}},` + mkStep + `]}`
		w := newFlowWorld(t, mk)
		rec := w.refund(`{"amount":100}`)
		_, run := w.waitOn(def, rec)
		eventually(t, "the first wait is made", func() bool { return len(w.waits(run)) == 1 })
		w.pay(rec)
		eventually(t, "the second wait is made", func() bool { return len(w.waits(run)) == 2 })
		stale := &driver.Runner{Engine: w.app.flow, Ctx: w.app.carry(t.Context()), API: w.app.engineAPI, ID: run}
		_ = stale.Wake(Event{ID: "of-the-first", Resource: "refund", RecordID: rec})
		for _, x := range w.waits(run) {
			if x["node"] == "second" && (x["status"] != fl.WaitWaiting || x["version"] != float64(1)) {
				t.Fatalf("the stale wake changed the second wait: %v", x)
			}
		}
		w.patch(rec, `{"note":"two"}`)
		if got := w.ends(run); got != fl.RunCompleted || len(w.refunds()) != 2 || len(w.steps(run)) != 3 {
			t.Fatalf("%s: %v, %d refunds", got, w.steps(run), len(w.refunds()))
		}
	})
}

// TestWakeRetiredVersion: the wake does not look at which version is in force: a run of a version that was retired meanwhile wakes and ends, and the
// write that woke it starts the runs of the version in force only.
func TestWakeRetiredVersion(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		fid := w.make("/flows", `{"name":"versions","one_run_per_record":false}`)
		v1 := w.make("/flow_versions", `{"flow_id":"`+fid+`","definition":`+waitDef(paidUntil, "1h")+`}`)
		v2 := w.make("/flow_versions", `{"flow_id":"`+fid+`","definition":{"trigger":{"type":"refund.pay"},"steps":[{"stepId":"d","delay":"1h"}]}}`)
		w.rows(fid)
		rec := w.refund(`{"amount":100}`)
		w.activateVersion(v1)
		run := w.startIn(map[string]any{"id": rec}, fid, v1, "bob", rec, "k1")
		eventually(t, "the wait is made", func() bool { return w.waitStatus(run) == fl.WaitWaiting })
		w.activateVersion(v2) // v1 is retired
		w.pay(rec)
		if got := w.ends(run); got != fl.RunCompleted || len(w.refunds()) != 2 {
			t.Fatalf("%s: %v", got, w.steps(run))
		}
		eventually(t, "the run of v2", func() bool { return len(w.runsOfVersion(v2)) == 1 })
		if n := len(w.runsOfVersion(v1)); n != 1 {
			t.Errorf("%d runs of the retired version", n)
		}
	})
}

// TestWakeByAnotherFlow: the write that ends the wait is made by a run of another flow: the wake does not ask who wrote.
func TestWakeByAnotherFlow(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		rec := w.refund(`{"amount":100}`)
		f1, v1 := w.flow("waits", waitDef(paidUntil, "1h"))
		f2, v2 := w.flow("pays", defOf(payStep(rec)))
		w.rowsFor(f1, f2)
		run := w.startIn(map[string]any{"id": rec}, f1, v1, "bob", rec, "k1")
		eventually(t, "the wait is made", func() bool { return w.waitStatus(run) == fl.WaitWaiting })
		payer := w.startIn(nil, f2, v2, "bob", "", "k2")
		if got := w.ends(payer); got != fl.RunCompleted {
			t.Fatalf("the payer is %s: %v", got, w.steps(payer))
		}
		if got := w.ends(run); got != fl.RunCompleted || len(w.refunds()) != 2 {
			t.Fatalf("%s: %v", got, w.steps(run))
		}
	})
}

// TestOtherRecordNoWake: a write of a record nobody waits for leaves no wake row (no delivery looks at the waits); a write of the one waited for does.
func TestOtherRecordNoWake(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		var mu sync.Mutex
		got := map[string]int{}
		countLookups(t, &mu, got, nil)
		w := newFlowWorld(t, mk)
		rec := w.refund(`{"amount":100}`)
		other := w.refund(`{"amount":5}`)
		_, run := w.waitOn(waitDef(noteOK, "1h"), rec)
		eventually(t, "the wait is made", func() bool { return w.waitStatus(run) == fl.WaitWaiting })
		w.patch(other, `{"note":"ok"}`)
		w.patch(rec, `{"note":"x"}`)
		eventually(t, "the wake of the waited record", func() bool { mu.Lock(); defer mu.Unlock(); return got[rec] == 1 })
		time.Sleep(300 * time.Millisecond)
		mu.Lock()
		defer mu.Unlock()
		if got[other] != 0 || got[rec] != 1 {
			t.Errorf("lookups of the other record %d, of the waited one %d", got[other], got[rec])
		}
		if s, _ := w.run(run)["status"].(string); s != fl.RunRunning {
			t.Errorf("the run is %s", s)
		}
	})
}

// TestWakeRowNeverWaits: a wake that settles nothing (the record is still not what the wait wants) is delivered once and ends: it does not ask to be
// delivered again, though the retry delay is shortened to 50 ms.
func TestWakeRowNeverWaits(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		tuneOf(t).FlowPoll.Set(50 * time.Millisecond)
		old := tuneOf(t).tuneOutbox.Load()
		tune(t, func(r *outbox.Runner) { r.Poll = 20 * time.Millisecond }) // a row asked for again is delivered again within 70 ms
		t.Cleanup(func() { tuneOf(t).FlowPoll.Set(0); tuneOf(t).tuneOutbox.Store(old) })
		var mu sync.Mutex
		got := map[string]int{}
		countLookups(t, &mu, got, nil)
		w := newFlowWorld(t, mk)
		rec := w.refund(`{"amount":100,"note":"a"}`)
		_, run := w.waitOn(waitDef(noteOK, "1h"), rec)
		eventually(t, "the wait is made", func() bool { return w.waitStatus(run) == fl.WaitWaiting })
		w.patch(rec, `{"note":"b"}`)
		eventually(t, "the wake is delivered", func() bool { mu.Lock(); defer mu.Unlock(); return got[rec] >= 1 })
		w.quiet() // and not delivered again
		mu.Lock()
		defer mu.Unlock()
		if got[rec] != 1 {
			t.Errorf("the wake row was delivered %d times", got[rec])
		}
		if w.waitStatus(run) != fl.WaitWaiting {
			t.Errorf("the wait: %v", w.waits(run))
		}
	})
}

// TestTriggerAndWakeOnce: a write that starts a run of one flow and wakes a run of another does both, each once.
func TestTriggerAndWakeOnce(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		rec := w.refund(`{"amount":100}`)
		f1, v1 := w.flow("waits", waitDef(noteOK, "1h"))
		f2, v2 := w.flow("starts", `{"trigger":{"type":"refund.patch","criteria":{"field":"$input.note","eq":"ok"}},"steps":[`+mkStep+`]}`)
		w.rowsFor(f1, f2)
		w.activateVersion(v2)
		run := w.startIn(map[string]any{"id": rec}, f1, v1, "bob", rec, "k1")
		eventually(t, "the wait is made", func() bool { return w.waitStatus(run) == fl.WaitWaiting })
		w.patch(rec, `{"note":"ok"}`)
		if got := w.ends(run); got != fl.RunCompleted {
			t.Fatalf("the woken run is %s: %v", got, w.steps(run))
		}
		eventually(t, "the started run", func() bool { return len(w.runsOfVersion(v2)) == 1 && len(w.refunds()) == 3 })
		time.Sleep(500 * time.Millisecond)
		if n, r := len(w.runsOfVersion(v2)), len(w.refunds()); n != 1 || r != 3 {
			t.Errorf("%d started runs, %d refunds: want 1 and 3", n, r)
		}
	})
}

// TestEveryWriteLeavesWakeRow: three writes of the record, the first wake row still pending (the deliveries are held), leave three rows: an
// approval, its withdrawal and a second approval each have their own, none is dropped for the pending one.
func TestEveryWriteLeavesWakeRow(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		var mu sync.Mutex
		got := map[string]int{}
		var held atomic.Bool
		open := make(chan struct{})
		countLookups(t, &mu, got, func(next http.Handler, wr http.ResponseWriter, r *http.Request) {
			if held.Load() && strings.HasPrefix(r.URL.Path, "/flow_waits") {
				<-open
			}
			next.ServeHTTP(wr, r)
		})
		w := newFlowWorld(t, mk)
		rec := w.refund(`{"amount":100,"note":"x"}`)
		_, run := w.waitOn(waitDef(noteOK, "1h"), rec)
		eventually(t, "the wait is made", func() bool { return w.waitStatus(run) == fl.WaitWaiting })
		held.Store(true)
		w.patch(rec, `{"note":"ok"}`)
		w.patch(rec, `{"note":"x"}`)
		w.patch(rec, `{"note":"ok"}`)
		close(open)
		if got := w.ends(run); got != fl.RunCompleted {
			t.Fatalf("%s: %v", got, w.steps(run))
		}
		eventually(t, "three wake rows are delivered", func() bool { mu.Lock(); defer mu.Unlock(); return got[rec] == 3 }) // one for each write; a delivery that finds the wait over looks once and ends
		time.Sleep(300 * time.Millisecond)
		mu.Lock()
		defer mu.Unlock()
		if got[rec] != 3 {
			t.Errorf("%d wake rows delivered for three writes", got[rec])
		}
	})
}

// TestWakeSettleKeepsPollDeadline: a wake that settles nothing before the deadline writes nothing, and the wait's own row, which never moved, still
// ends the wait at the deadline, not P after the wake. The wake must be judged before the deadline: a machine too loaded for that in one timeout is
// given a longer one, so a late wake is never read as a fault.
func TestWakeSettleKeepsPollDeadline(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		const p = time.Minute // P: a wake that moved the wait's own row would end the wait a minute after it
		tuneOf(t).FlowWaitPoll.Set(p)
		old := tuneOf(t).tuneOutbox.Load()
		tune(t, func(r *outbox.Runner) { r.Poll = 20 * time.Millisecond })
		t.Cleanup(func() { tuneOf(t).FlowWaitPoll.Set(0); tuneOf(t).tuneOutbox.Store(old) })
		var judged atomic.Int32 // the status of the wake's write of the wait (its wake_event_id is not null); 0 until it is answered
		tap(t, func(next http.Handler, wr http.ResponseWriter, r *http.Request) {
			wake := false
			if r.Method == "PATCH" && strings.HasPrefix(r.URL.Path, "/flow_waits/") {
				b, _ := io.ReadAll(r.Body)
				r.Body = io.NopCloser(bytes.NewReader(b))
				wake = !strings.Contains(string(b), `"wake_event_id":null`)
			}
			next.ServeHTTP(wr, r)
			if rec, ok := wr.(*httptest.ResponseRecorder); ok && wake {
				judged.Store(int32(rec.Code))
			}
		})
		for _, timeout := range []time.Duration{2 * time.Second, 8 * time.Second, 20 * time.Second} {
			judged.Store(0)
			w := newFlowWorld(t, mk)
			rec := w.refund(`{"amount":100,"note":"x"}`)
			_, run := w.waitOn(waitDef(noteOK, timeout.String()), rec)
			eventually(t, "the wait is made", func() bool { return w.waitStatus(run) == fl.WaitWaiting })
			waitUntil(t, w.deadlineOfWait(run).Add(-timeout/2))
			woke := time.Now()
			w.patch(rec, `{"note":"y"}`) // a wake, before the deadline, that settles nothing
			eventually(t, "the wake is judged, or the wait ended before it", func() bool { return judged.Load() != 0 || w.waitStatus(run) != fl.WaitWaiting })
			if code := judged.Load(); code != http.StatusUnprocessableEntity { // the wake came after the deadline: it may end the wait in timeout, nothing else
				if s := w.waitStatus(run); code == http.StatusOK && s != fl.WaitTimedOut {
					t.Fatalf("a wake of a record that does not meet until ended the wait %s", s)
				}
				continue
			}
			if ws := w.waits(run); len(ws) != 1 || ws[0]["status"] != fl.WaitWaiting || ws[0]["version"] != float64(1) {
				t.Fatalf("the wake wrote to the wait: %v", ws)
			}
			if got := w.ends(run); got != fl.RunIncident || w.waitStatus(run) != fl.WaitTimedOut {
				t.Fatalf("%s: %v", got, w.waits(run))
			}
			if d := time.Since(woke); d >= p/2 {
				t.Errorf("the wait ended %v after the wake, its deadline was %v after it: the wake moved the wait's row by P", d, timeout/2)
			}
			return
		}
		t.Fatal("no wake was judged before the deadline of its wait, even of 20 s")
	})
}

// TestReadAsRunOutsideAHook: a masked read asked outside a hook (no getter on the context) is an error, and finds nothing.
func TestReadAsRunOutsideAHook(t *testing.T) {
	t.Parallel()
	if _, found, err := readAsRun(t.Context(), "refund", "r", nil); err == nil || found {
		t.Errorf("found %v, err %v", found, err)
	}
}
