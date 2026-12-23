// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"errors"
	"fmt"
	"net/http"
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

// The tests of the wait's own row (Lean FlowWait, "What PostgreSQL and the Go must do", items 1 to 8; item 7 is kept by the tests of
// flow_wait_test.go): a create that ends waiting leaves, in its own transaction, an outbox row of the wait's (tag poll), which looks at that wait
// alone and answers that wait's RetryAt or none; a settle out of waiting leaves the row that drives the run on (tag drive:<run>).

// twoWaits is a flow that waits for its refund twice: `first` until it is paid (listing wait_timeout in expect when expectFirst), then `second`
// until its note says two, each with its timeout, then makes a refund.
func twoWaits(first, second string, expectFirst bool) string {
	x := ""
	if expectFirst {
		x = `"expect":["wait_timeout"],`
	}
	return `{"trigger":{"type":"refund.patch"},"steps":[` +
		`{"stepId":"first",` + x + `"wait":{"record":{"resource":"refund","id":"$input.id"},"until":` + paidUntil + `,"timeout":"` + first + `"}},` +
		`{"stepId":"second","wait":{"record":{"resource":"refund","id":"$input.id"},"until":{"field":"note","eq":"two"},"timeout":"` + second + `"}},` +
		mkStep + `]}`
}

// waitAt is the wait of the run at the node, nil when it has none.
func (w *flowWorld) waitAt(run, node string) map[string]any {
	for _, x := range w.waits(run) {
		if x["node"] == node {
			return x
		}
	}
	return nil
}

// instantOf is the instant a member of a record holds.
func instantOf(t *testing.T, m map[string]any, k string) time.Time {
	t.Helper()
	at, err := time.Parse(time.RFC3339Nano, driver.Str(m, k))
	if err != nil {
		t.Fatalf("%s of %v: %v", k, m, err)
	}
	return at
}

type pollRow struct {
	status string
	due    time.Time
}

// pollRows are the outbox rows of the wait (handler z0_flow, tag poll), whatever their status.
func (w *flowWorld) pollRows(wait string) []pollRow {
	w.t.Helper()
	rows, err := w.pool.Query(w.t.Context(), `SELECT status, due_at FROM z0_outbox WHERE handler = $1 AND record_id = $2::uuid AND 'poll' = ANY(tags)`, fl.HandlerName, wait)
	if err != nil {
		w.t.Fatal(err)
	}
	defer rows.Close()
	var out []pollRow
	for rows.Next() {
		var r pollRow
		if err := rows.Scan(&r.status, &r.due); err != nil {
			w.t.Fatal(err)
		}
		out = append(out, r)
	}
	return out
}

// deliverPoll is one delivery of the row of the wait, as the runner makes it.
func (w *flowWorld) deliverPoll(wait string) error {
	return w.app.flow.Deliver(w.app.carry(w.t.Context()), w.app.engineAPI, Event{ID: "poll-" + wait, Resource: model.ResFlowWait, RecordID: wait, Tags: []string{"poll"}})
}

// TestPolledByOwnRegistration (item 1; Lean polled_by_own_registration, own_row_due; the C1 regression, control run_row_loses_later_wait): with P
// at its default of five minutes, the first wait of a run is matched by a wake, and the drive that follows registers a second wait whose timeout is
// shorter than P: the second times out at its own deadline, not at a look of the run's row or of the first wait's.
func TestPolledByOwnRegistration(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		rec := w.refund(`{"amount":100}`)
		_, run := w.waitOn(twoWaits("1h", "2s", false), rec)
		eventually(t, "the first wait is made", func() bool { return len(w.waits(run)) == 1 })
		w.pay(rec)
		if got := w.ends(run); got != fl.RunIncident {
			t.Fatalf("%s: %v %v", got, w.steps(run), w.waits(run))
		}
		second := w.waitAt(run, "second")
		if second["status"] != fl.WaitTimedOut || codeOf(w.steps(run)["second"]) != fl.IncidentWaitTimeout || w.waitAt(run, "first")["status"] != fl.WaitMatched {
			t.Fatalf("the waits %v, the steps %v", w.waits(run), w.steps(run))
		}
		if late := instantOf(t, second, "updated_at").Sub(instantOf(t, second, "deadline")); late > 10*time.Second*raceScale {
			t.Errorf("the second wait timed out %v after its deadline: P is five minutes", late)
		}
	})
}

// TestTwoWaitsOwnDeadlines (item 2, the acceptance; Lean two_waits_own_deadlines): with P at five minutes, two waits of one run, each with its
// own deadline (the first lists wait_timeout in expect, so the run goes on to the second): each times out at its own deadline, seconds after it.
func TestTwoWaitsOwnDeadlines(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		rec := w.refund(`{"amount":100}`)
		_, run := w.waitOn(twoWaits("2s", "3s", true), rec)
		if got := w.ends(run); got != fl.RunIncident || codeOf(w.steps(run)["first"]) != fl.IncidentWaitTimeout || codeOf(w.steps(run)["second"]) != fl.IncidentWaitTimeout {
			t.Fatalf("%s: %v %v", got, w.steps(run), w.waits(run))
		}
		for _, node := range []string{"first", "second"} {
			x := w.waitAt(run, node)
			if late := instantOf(t, x, "updated_at").Sub(instantOf(t, x, "deadline")); x["status"] != fl.WaitTimedOut || late < 0 || late > 10*time.Second*raceScale {
				t.Errorf("the wait %s ended %v %v after its deadline: P is five minutes", node, x["status"], late)
			}
		}
	})
}

// TestRegWNoPollRow (item 3; Lean regW): a create of a wait that ends at once (matched: the record was paid before the run got there) leaves no
// row of its own; one that ends waiting leaves exactly one.
func TestRegWNoPollRow(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		paid := w.refund(`{"amount":100}`)
		w.pay(paid)
		fid, vid := w.flow("approve", waitDef(paidUntil, "1h"))
		w.rows(fid)
		at := w.startIn(map[string]any{"id": paid}, fid, vid, "bob", paid, "k-"+paid)
		if got := w.ends(at); got != fl.RunCompleted || w.waitStatus(at) != fl.WaitMatched {
			t.Fatalf("%s: %v", got, w.waits(at))
		}
		if rows := w.pollRows(w.waits(at)[0]["id"].(string)); len(rows) != 0 {
			t.Errorf("a wait made matched has rows of its own: %v", rows)
		}
		open := w.refund(`{"amount":100}`)
		later := w.startIn(map[string]any{"id": open}, fid, vid, "bob", open, "k-"+open)
		eventually(t, "the wait is made", func() bool { return w.waitStatus(later) == fl.WaitWaiting })
		if rows := w.pollRows(w.waits(later)[0]["id"].(string)); len(rows) != 1 {
			t.Errorf("a wait made waiting has %d rows of its own, want 1", len(rows))
		}
	})
}

// TestDecideWRetryAtByDeadline (item 4; Lean decideW, own_row_due): a delivery of the wait's row before its deadline, `until` FALSE, answers a
// RetryAt at or before the deadline: the deadline as the Hook stored it when the next period comes after it, else t0 + k·P (t0 the wait's
// created_at); the wait stays waiting.
func TestDecideWRetryAtByDeadline(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		tuneOf(t).FlowWaitPoll.Set(time.Hour)
		t.Cleanup(func() { tuneOf(t).FlowWaitPoll.Set(0) })
		w := newFlowWorld(t, mk)
		rec := w.refund(`{"amount":100}`)
		_, run := w.waitOn(waitDef(paidUntil, "30s"), rec)
		eventually(t, "the wait is made", func() bool { return w.waitStatus(run) == fl.WaitWaiting })
		x := w.waits(run)[0]
		id, deadline, t0 := x["id"].(string), instantOf(t, x, "deadline"), instantOf(t, x, "created_at")
		var wait *outbox.WaitError
		if err := w.deliverPoll(id); !errors.As(err, &wait) || !wait.At.Equal(deadline) {
			t.Errorf("P an hour: the delivery answered %v, want RetryAt the deadline %s", err, deadline)
		}
		tuneOf(t).FlowWaitPoll.Set(time.Second)
		if err := w.deliverPoll(id); !errors.As(err, &wait) || wait.At.After(deadline) || !wait.At.After(time.Now()) || wait.At.Sub(t0)%time.Second != 0 {
			t.Errorf("P a second: the delivery answered %v, want RetryAt a whole number of seconds after %s, ahead and not after %s", err, t0, deadline)
		}
		if w.waitStatus(run) != fl.WaitWaiting {
			t.Errorf("the wait: %v", w.waits(run))
		}
	})
}

// TestRowEnds (item 5; Lean row_ends): after a wake matches the wait, its own row ends at its next delivery, which answers no RetryAt, so no wait
// out of waiting keeps a row due.
func TestRowEnds(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		quickPoll(t)
		w := newFlowWorld(t, mk)
		rec := w.refund(`{"amount":100}`)
		_, run := w.waitOn(waitDef(paidUntil, "1h"), rec)
		eventually(t, "the wait is made", func() bool { return w.waitStatus(run) == fl.WaitWaiting })
		w.pay(rec)
		if got := w.ends(run); got != fl.RunCompleted {
			t.Fatalf("%s: %v", got, w.steps(run))
		}
		id := w.waits(run)[0]["id"].(string)
		eventually(t, "the row of the matched wait ends", func() bool {
			rows := w.pollRows(id)
			return len(rows) == 1 && rows[0].status == "delivered"
		})
		if err := w.deliverPoll(id); err != nil {
			t.Errorf("a delivery of the row of a matched wait answered %v, want none", err)
		}
	})
}

// TestPollWhilePaused (deferred group E, 1107; Lean FlowMoves2, a poll while paused ends and is not rescheduled): the wait's own row of a
// paused run settles nothing; before the deadline it looks at the deadline, past it once more at deadline + P (a resume while this clock is
// past the deadline and the database's is not still has that look to come: TestPollSettlesAResumeInsideTheSkew), and it ends at that look;
// the resume then settles the wait in its own drive (not matched: timeout, the incident wait_timeout).
func TestPollWhilePaused(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		tuneOf(t).FlowWaitPoll.Set(time.Hour)
		t.Cleanup(func() { tuneOf(t).FlowWaitPoll.Set(0) })
		w := newFlowWorld(t, mk)
		_, run := waiting(t, w, "5s")
		w.mustMove(run, "pause")
		x := w.waits(run)[0]
		id, deadline := x["id"].(string), instantOf(t, x, "deadline")
		var wait *outbox.WaitError
		if ahead := time.Now().Before(deadline.Add(-time.Second)); ahead {
			if err := w.deliverPoll(id); !errors.As(err, &wait) || !wait.At.Equal(deadline) {
				t.Errorf("paused, before the deadline: %v, want RetryAt the deadline %s", err, deadline)
			}
		}
		const p = 2 * time.Second
		tuneOf(t).FlowWaitPoll.Set(p) // one P past the deadline comes within the test
		waitUntil(t, deadline.Add(100*time.Millisecond))
		if err := w.deliverPoll(id); !errors.As(err, &wait) || !wait.At.Equal(deadline.Add(p)) {
			t.Errorf("paused, past the deadline by less than P: %v, want RetryAt the deadline + P, %s", err, deadline.Add(p))
		}
		waitUntil(t, deadline.Add(p+100*time.Millisecond))
		if err := w.deliverPoll(id); err != nil {
			t.Errorf("paused, one P past the deadline: %v, want the row ended", err)
		}
		if w.waitStatus(run) != fl.WaitWaiting {
			t.Fatalf("a paused run's wait was settled: %v", w.waits(run))
		}
		w.mustMove(run, "resume")
		if got := w.ends(run); got != fl.RunIncident || w.waitStatus(run) != fl.WaitTimedOut {
			t.Errorf("%s: %v", got, w.waits(run))
		}
	})
}

// TestPollSettlesAResumeInsideTheSkew (deferred group E, 1107; Lean FlowMoves2.resume_times_out, which needs the wait's own row still
// pending): the row of a paused run's wait, past its deadline, is due once more at deadline + P. A resume lands in between while the database's
// clock is still before the deadline (made so: the resume's drive is answered not_due, as that clock would answer it), and its drive
// leaves the wait to the row: the row's one look settles it, timeout and the incident wait_timeout, at deadline + P and not before.
func TestPollSettlesAResumeInsideTheSkew(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		const p = 2 * time.Second
		tuneOf(t).FlowWaitPoll.Set(p)
		t.Cleanup(func() { tuneOf(t).FlowWaitPoll.Set(0) })
		w := newFlowWorld(t, mk)
		_, run := waiting(t, w, "3s")
		w.mustMove(run, "pause")
		x := w.waits(run)[0]
		id, last := x["id"].(string), instantOf(t, x, "deadline").Add(p)
		var skewed atomic.Bool
		tap(t, func(next http.Handler, rw http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodPatch && r.URL.Path == "/flow_waits/"+id && skewed.CompareAndSwap(true, false) {
				rw.Header().Set("Content-Type", "application/problem+json")
				rw.WriteHeader(http.StatusUnprocessableEntity)
				_, _ = fmt.Fprintf(rw, `{"code":"invalid_record","errors":[{"field":"/status","code":%q}]}`, fl.FaultNotDue)
				return
			}
			next.ServeHTTP(rw, r)
		})
		eventually(t, "the row of the paused wait is due at deadline + P", func() bool {
			rows := w.pollRows(id)
			return len(rows) == 1 && rows[0].status == "pending" && rows[0].due.Sub(last).Abs() < time.Millisecond
		})
		skewed.Store(true)
		w.mustMove(run, "resume")
		if got := w.ends(run); got != fl.RunIncident || w.waitStatus(run) != fl.WaitTimedOut || skewed.Load() {
			t.Fatalf("%s: %v, the resume's drive met the clock behind: %v", got, w.waits(run), !skewed.Load())
		}
		if at := instantOf(t, w.waits(run)[0], "updated_at"); at.Before(last) {
			t.Errorf("the wait was settled at %s, before the look at deadline + P, %s", at, last)
		}
	})
}

// TestPollRefusedSettleIsIncident (L2 of the review): a settle the Hook refuses for a reason no waiting mends (here the node of the wait is no
// wait step of the run's version any more, not_a_wait) makes the run an incident `driver` at the wait's node, and the delivery of the wait's row
// ends: no backoff to a dead row with no incident.
func TestPollRefusedSettleIsIncident(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		_, run := waiting(t, w, "1h")
		def := `{"trigger":{"type":"refund.patch"},"steps":[{"stepId":"approval","delay":"1h"},` + mkStep + `]}`
		if _, err := w.pool.Exec(t.Context(), `UPDATE flow_versions SET definition = $2::jsonb WHERE id = $1`, w.run(run)["flow_version_id"], def); err != nil { // past its Hook
			t.Fatal(err)
		}
		id := w.waits(run)[0]["id"].(string)
		eventually(t, "the delivery of the row of a wait whose settle is refused ends", func() bool {
			var again *outbox.WaitError // the app's own runner moved the run first: called again, as the outbox would
			err := w.deliverPoll(id)
			if err != nil && !errors.As(err, &again) {
				t.Fatalf("the delivery answered %v", err)
			}
			return err == nil
		})
		if r := w.run(run); r["status"] != fl.RunIncident || r["incident_code"] != fl.IncidentDriver || r["node"] != "approval" {
			t.Errorf("the run: %v", r)
		}
	})
}

// TestDriveRowEachStepOnce (L3 of the review; Lean Outbox.outbox_atomic_all, FlowWait.polled_by_own_registration with any h₂,
// FlowDecide.one_decision_per_try, two_drives_one_commits): two waits of one run, each settled by its own row, leave one drive row each, written
// with the settle; two drives of the run at once after each settle, as two deliveries, take every step once: one wait and one step row per node,
// one effect. The drives overlap by force: the first create of each round's drives (fl.WithHold, after the Hook's read) waits until the other's
// is there too, as in TestDecideBothOpenOneCommits.
func TestDriveRowEachStepOnce(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		tuneOf(t).FlowStopped.Store(true) // the handler drives nothing: the test is every drive
		t.Cleanup(func() { tuneOf(t).FlowStopped.Store(false) })
		w := newFlowWorld(t, mk)
		rec := w.refund(`{"amount":100}`)
		_, run := w.waitOn(twoWaits("1h", "1h", false), rec)
		runner := func(id string) *driver.Runner {
			return &driver.Runner{Engine: w.app.flow, Ctx: w.app.carry(t.Context()), API: w.app.engineAPI, ID: id}
		}
		drives := func() {
			both := make(chan struct{})
			var met atomic.Int32
			var wg sync.WaitGroup
			for range 2 {
				var once sync.Once
				ctx := fl.WithHold(w.app.carry(t.Context()), func() { // the drive's first create, inside its transaction, meets the other's
					once.Do(func() {
						if met.Add(1) == 2 {
							close(both)
						}
						select {
						case <-both:
						case <-time.After(pgtest.Patience):
						}
					})
				})
				wg.Go(func() {
					for range 20 { // a RetryAt (a contention, a version read again) is delivered again
						err := (&driver.Runner{Engine: w.app.flow, Ctx: ctx, API: w.app.engineAPI, ID: run}).DriveSafe()
						if !errors.As(err, new(*outbox.WaitError)) {
							if err != nil {
								t.Errorf("a drive: %v", err)
							}
							return
						}
					}
				})
			}
			wg.Wait()
			if met.Load() != 2 {
				t.Errorf("%d drives met inside a create: the drives did not overlap", met.Load())
			}
		}
		settle := func(node string) {
			id := w.waitAt(run, node)["id"].(string)
			if err := runner(id).Poll(Event{ID: "poll-" + id, Resource: model.ResFlowWait, RecordID: id, Tags: []string{"poll"}}); err != nil || w.waitAt(run, node)["status"] != fl.WaitMatched {
				t.Fatalf("the settle of %s: %v, the waits %v", node, err, w.waits(run))
			}
		}
		drives() // both register `first`: one wait, the other reads it
		w.pay(rec)
		settle("first")
		drives()
		w.patch(rec, `{"note":"two"}`)
		settle("second")
		drives()
		if r := w.run(run); r["status"] != fl.RunCompleted {
			t.Fatalf("the run: %v, the steps %v", r, w.steps(run))
		}
		var rows int
		if err := w.pool.QueryRow(t.Context(), `SELECT count(*) FROM z0_outbox WHERE handler = $1 AND $2 = ANY(tags)`, fl.HandlerName, "drive:"+run).Scan(&rows); err != nil || rows != 2 {
			t.Errorf("the drive rows of the run: %d %v, want 2", rows, err)
		}
		_, page := w.call("GET", "/flow_steps?flow_run_id="+run, "")
		if items, _ := page["items"].([]any); len(items) != 3 || len(w.waits(run)) != 2 || w.effects() != 1 {
			t.Errorf("the steps %v, the waits %v, %d effects: want one row per node and one effect", items, w.waits(run), w.effects())
		}
	})
}

// TestOwnRowMovedByNoOther (item 6, F1; Lean polled_by_own_registration with any h₂, Eng.own): the first wait is matched by a wake and the run
// waits at the second. The delivery of the first wait's row ends that row: it answers no RetryAt (never the second wait's next look), and the
// second wait's row stays as its create and its own first look made it, due at its created_at + P.
func TestOwnRowMovedByNoOther(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		const p = 5 * time.Minute // the setting's default
		w := newFlowWorld(t, mk)
		rec := w.refund(`{"amount":100}`)
		_, run := w.waitOn(twoWaits("1h", "1h", false), rec)
		eventually(t, "the first wait is made", func() bool { return len(w.waits(run)) == 1 })
		w.pay(rec)
		var second string
		eventually(t, "the second wait's row has looked once", func() bool {
			x := w.waitAt(run, "second")
			if x == nil {
				return false
			}
			second = x["id"].(string)
			rows := w.pollRows(second)
			return len(rows) == 1 && rows[0].status == "pending" && rows[0].due.After(time.Now().Add(time.Minute))
		})
		before := w.pollRows(second)[0].due
		if d := before.Sub(instantOf(t, w.waitAt(run, "second"), "created_at").Add(p)); d < -time.Millisecond || d > time.Millisecond {
			t.Errorf("the second wait's row is due %s, %v off its created_at + P", before, d)
		}
		if err := w.deliverPoll(w.waitAt(run, "first")["id"].(string)); err != nil {
			t.Errorf("the delivery of the matched first wait's row answered %v, want none", err)
		}
		if rows := w.pollRows(second); len(rows) != 1 || rows[0].status != "pending" || !rows[0].due.Equal(before) {
			t.Errorf("the second wait's row moved: %v, was due %s", rows, before)
		}
		if x := w.waitAt(run, "second"); x["status"] != fl.WaitWaiting || x["version"] != float64(1) {
			t.Errorf("the second wait: %v", x)
		}
	})
}

// TestWaitKeyOneRowOnRetry (item 8; Lean regOk, FlowDecide's key): a create of a wait held in its transaction while a write of the record it
// reads commits is aborted by the database (40001) and made again: one wait, one row of its own.
func TestWaitKeyOneRowOnRetry(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		d := newDecideWorld(t, mk)
		run, rec := d.start()
		at := driver.StepInstant()
		g := d.race(t, run, func(r *driver.Runner) (bool, error) { return d.register(r, rec, at) },
			func(*driver.Runner) (bool, error) { d.w.patch(rec, `{"note":"x"}`); return true, nil })
		if g.tries < 2 {
			t.Fatalf("the create took %d tries: the transactions did not overlap", g.tries)
		}
		if g.secondAgain || g.secondErr != nil {
			t.Fatalf("the registration: %v %v, answered %s", g.secondAgain, g.secondErr, g.answer)
		}
		ws := d.w.waits(run)
		if len(ws) != 1 || ws[0]["status"] != fl.WaitWaiting {
			t.Fatalf("the waits: %v", ws)
		}
		if rows := d.w.pollRows(ws[0]["id"].(string)); len(rows) != 1 {
			t.Errorf("the wait has %d rows of its own, want 1", len(rows))
		}
	})
}
