// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	fl "github.com/agentum-cloud/z0/internal/flow"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/outbox"
	"github.com/agentum-cloud/z0/pgtest"
)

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
// patch the row allows meets the Hook first (422: only the engine writes a run), as the guard of a HookSet field answers after the rule (D235).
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
// Now the try is HookSet, and the guard of a HookSet field answers after the table (D235): the caller the table refuses gets its 403, the agent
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
