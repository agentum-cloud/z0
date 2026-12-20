// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	fl "github.com/agentum-cloud/z0/internal/flow"
	"github.com/agentum-cloud/z0/internal/flow/driver"
	"github.com/agentum-cloud/z0/internal/outbox"
	"github.com/agentum-cloud/z0/pgtest"
)

// The tests of one decision per (run, node, try) across the drives of a run (W6-FLOWRACE, Lean FlowDecide): a `skipped` row and a wait of the same
// try never both commit, whichever commits first, and a step row over a wait is that wait's end. Each race holds one drive inside its create's
// SERIALIZABLE transaction, after the Hook's read of the other table and before its write (fl.WithHold), while the other drive's create commits:
// both transactions are open at once, so the database aborts the held one (a second try of its create), whose retry reads the row and is refused
// `decided`, which the driver reads as "the rows changed".

// decideWorld is a flow that waits at `approval` for a refund to be paid, then makes a refund; the handler of the runs drives nothing, so the test
// is every drive.
type decideWorld struct {
	w        *flowWorld
	fid, vid string
	def      any
	steps    []fl.Step
}

func newDecideWorld(t *testing.T, mk appMaker) *decideWorld {
	t.Helper()
	tuneOf(t).FlowStopped.Store(true)
	t.Cleanup(func() { tuneOf(t).FlowStopped.Store(false) })
	d := &decideWorld{w: newFlowWorld(t, mk)}
	d.fid, d.vid = d.w.flow("approve", waitDef(paidUntil, "1h"))
	d.w.rows(d.fid)
	r, _ := d.runner("", nil)
	ver, _, ok := r.Get("/flow_versions/" + d.vid)
	if !ok {
		t.Fatal("the version is not there")
	}
	d.def = ver["definition"]
	steps, err := fl.StepsOf(d.def)
	if err != nil || len(steps) != 2 || steps[0].Wait == nil {
		t.Fatalf("the steps %v: %v", steps, err)
	}
	d.steps = steps
	return d
}

// start makes a refund and a run that waits for it.
func (d *decideWorld) start() (run, rec string) {
	rec = d.w.refund(`{"amount":100}`)
	return d.w.startIn(map[string]any{"id": rec}, d.fid, d.vid, "bob", rec, "k-"+rec), rec
}

// answers are the status and body of each create a runner made.
type answers struct {
	mu  sync.Mutex
	got []string
}

func (a *answers) last() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.got) == 0 {
		return ""
	}
	return a.got[len(a.got)-1]
}

// runner is one drive of the run through the engine's api, as a delivery: hold, when set, is the seam its Hooks call after their read; the answers
// to its creates are kept.
func (d *decideWorld) runner(run string, hold func()) (*driver.Runner, *answers) {
	ctx := d.w.app.carry(d.w.t.Context())
	if hold != nil {
		ctx = fl.WithHold(ctx, hold)
	}
	a := &answers{}
	api := http.HandlerFunc(func(wr http.ResponseWriter, req *http.Request) {
		d.w.app.engineAPI.ServeHTTP(wr, req)
		if rec, ok := wr.(*httptest.ResponseRecorder); ok && req.Method == "POST" {
			a.mu.Lock()
			a.got = append(a.got, fmt.Sprintf("%d %s", rec.Code, rec.Body.String()))
			a.mu.Unlock()
		}
	})
	return &driver.Runner{Engine: d.w.app.flow, Ctx: ctx, API: api, ID: run}, a
}

// register is the drive's registration of the wait of the run on the refund rec, decided at at (flowRunner.register, as wait calls it).
func (d *decideWorld) register(r *driver.Runner, rec string, at time.Time) (bool, error) {
	rd := fl.Reading{Input: map[string]any{"id": rec}, Done: map[string]map[string]any{}}
	return r.Register("", d.def, d.steps, d.steps[0], rd, 1, at)
}

// drive is one drive's write of the decision of `approval`.
type drive func(r *driver.Runner) (bool, error)

// raced is what a race did: first's answer, second's answer, the tries of second's create and the last answer second was given.
type raced struct {
	firstAgain, secondAgain bool
	firstErr, secondErr     error
	tries                   int32
	answer                  string
}

// race holds second inside its create's transaction, after its Hook's read, runs first to its end, then lets second go.
func (d *decideWorld) race(t *testing.T, run string, second, first drive) raced {
	t.Helper()
	in, out := make(chan struct{}), make(chan struct{})
	var tries atomic.Int32
	var open sync.Once
	t.Cleanup(func() { open.Do(func() { close(out) }) })
	held, ans := d.runner(run, func() {
		if tries.Add(1) == 1 {
			close(in)
			<-out
		}
	})
	var got raced
	done := make(chan struct{})
	go func() {
		defer close(done)
		got.secondAgain, got.secondErr = second(held)
	}()
	select {
	case <-in:
	case <-done:
		t.Fatalf("the held drive ended before its Hook read: %v %v %s", got.secondAgain, got.secondErr, ans.last())
	case <-time.After(pgtest.Patience):
		t.Fatal("the held drive never reached its Hook's read")
	}
	r, _ := d.runner(run, nil)
	got.firstAgain, got.firstErr = first(r)
	open.Do(func() { close(out) })
	select {
	case <-done:
	case <-time.After(pgtest.Patience):
		t.Fatal("the held drive did not end")
	}
	got.tries, got.answer = tries.Load(), ans.last()
	return got
}

// refusedAfterRetry fails the test unless second was aborted once by the database (its create took two tries), then refused `decided`, which the
// driver read as "the rows changed" (again, no error): the overlap the laws rest on happened, and the driver made no incident of it.
func (g raced) refusedAfterRetry(t *testing.T) {
	t.Helper()
	if g.tries != 2 || !strings.HasPrefix(g.answer, "422 ") || !strings.Contains(g.answer, `"code":"`+fl.Decided+`"`) || !g.secondAgain || g.secondErr != nil {
		t.Fatalf("the held drive: %d tries, answered %s, the driver %v %v; want two tries, 422 decided, read again", g.tries, g.answer, g.secondAgain, g.secondErr)
	}
}

// retryLater says err is the driver's RetryAt of a wait it made waiting.
func retryLater(err error) bool {
	var w *outbox.WaitError
	return errors.As(err, &w)
}

// T1 (the wait first, probe L1 of 18.54; Lean FlowDecide.wait_first_skip_refused, two_drives_one_commits): a drive that judged `when` FALSE is held
// after its read while another registers the wait; its skip is aborted, then refused `decided`, no skipped row of the try exists, the run goes on
// by the wait and ends in the completed row once the record matches.
func TestDecideWaitFirstSkipRefused(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		d := newDecideWorld(t, mk)
		run, rec := d.start()
		at := driver.StepInstant()
		g := d.race(t, run, func(r *driver.Runner) (bool, error) { return r.Skip(d.steps[0], 1, at) },
			func(r *driver.Runner) (bool, error) { return d.register(r, rec, at) })
		if g.firstAgain || !retryLater(g.firstErr) {
			t.Fatalf("the registration: %v %v", g.firstAgain, g.firstErr)
		}
		g.refusedAfterRetry(t)
		if ws, st := d.w.waits(run), d.w.steps(run); len(ws) != 1 || ws[0]["status"] != fl.WaitWaiting || len(st) != 0 {
			t.Fatalf("the waits %v, the steps %v: want the one wait and no row", ws, st)
		}
		if s := d.w.run(run)["status"]; s != fl.RunRunning {
			t.Fatalf("the run is %v", s)
		}
		tuneOf(t).FlowStopped.Store(false)
		d.w.pay(rec)
		if got := d.w.ends(run); got != fl.RunDone {
			t.Fatalf("%s: %v %v", got, d.w.steps(run), d.w.waits(run))
		}
		if b, _ := json.Marshal(d.w.steps(run)["approval"]); !strings.Contains(string(b), `"outcome":{"ok":{"outcome":"matched"}}`) || !strings.Contains(string(b), `"status":"completed"`) || len(d.w.refunds()) != 2 {
			t.Errorf("the row of the wait %s, %d refunds", b, len(d.w.refunds()))
		}
	})
}

// T2 (the skip first; Lean FlowDecide.skip_first_wait_refused): a drive that judged `when` TRUE is held after its read while another skips; its
// registration is aborted, then refused `decided`, no wait of the try exists, and the run goes past the step.
func TestDecideSkipFirstWaitRefused(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		d := newDecideWorld(t, mk)
		run, rec := d.start()
		at := driver.StepInstant()
		g := d.race(t, run, func(r *driver.Runner) (bool, error) { return d.register(r, rec, at) },
			func(r *driver.Runner) (bool, error) { return r.Skip(d.steps[0], 1, at) })
		if !g.firstAgain || g.firstErr != nil {
			t.Fatalf("the skip: %v %v", g.firstAgain, g.firstErr)
		}
		g.refusedAfterRetry(t)
		if ws, st := d.w.waits(run), d.w.steps(run); len(ws) != 0 || len(st) != 1 || st["approval"]["status"] != fl.StepSkipped {
			t.Fatalf("the waits %v, the steps %v: want the skipped row and no wait", ws, st)
		}
		tuneOf(t).FlowStopped.Store(false)
		if r, _ := d.runner(run, nil); r.DriveSafe() != nil {
			t.Fatal("the drive after the race failed")
		}
		if got := d.w.ends(run); got != fl.RunDone || d.w.steps(run)["mk"]["status"] != fl.StepCompleted || len(d.w.refunds()) != 2 {
			t.Fatalf("%s: %v, %d refunds", got, d.w.steps(run), len(d.w.refunds()))
		}
	})
}

// T4 (Lean FlowDecide.skip_only_keeps_wrong_end, end_accepted): a drive whose registration found the record gone is held while it writes the failed
// row wait_record_gone, and another drive's registration commits matched: the failed row is aborted, then refused `decided`; the completed row of
// the matched wait, its end, is taken, and the run goes on.
func TestDecideWrongEndRefused(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		d := newDecideWorld(t, mk)
		run, rec := d.start()
		d.w.pay(rec)
		at := driver.StepInstant()
		g := d.race(t, run, func(r *driver.Runner) (bool, error) {
			return r.EndStep(d.steps[0], 1, fl.StepFailed, driver.NoCode(fl.IncidentWaitRecordGone), at)
		}, func(r *driver.Runner) (bool, error) { return d.register(r, rec, at) })
		if !g.firstAgain || g.firstErr != nil {
			t.Fatalf("the registration: %v %v", g.firstAgain, g.firstErr)
		}
		g.refusedAfterRetry(t)
		if ws, st := d.w.waits(run), d.w.steps(run); len(ws) != 1 || ws[0]["status"] != fl.WaitMatched || len(st) != 0 {
			t.Fatalf("the waits %v, the steps %v: want the matched wait and no row", ws, st)
		}
		tuneOf(t).FlowStopped.Store(false)
		if r, _ := d.runner(run, nil); r.DriveSafe() != nil {
			t.Fatal("the drive after the race failed")
		}
		st := d.w.steps(run)
		if got := d.w.ends(run); got != fl.RunDone || st["approval"]["status"] != fl.StepCompleted || st["mk"]["status"] != fl.StepCompleted {
			t.Fatalf("%s: %v", got, st)
		}
	})
}

// T1c (Lean FlowDecide.two_drives_one_commits): a skip and a registration of one try, both inside their transactions after their reads (each holds
// until the other is there too), then let go at once, in no set order: exactly one of them is there, one create took a second try, and neither drive
// made the run an incident.
func TestDecideBothOpenOneCommits(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		d := newDecideWorld(t, mk)
		for i := range 4 {
			run, rec := d.start()
			both := make(chan struct{})
			var met, tries atomic.Int32
			meet := func() func() {
				var once sync.Once
				return func() {
					tries.Add(1)
					once.Do(func() {
						if met.Add(1) == 2 {
							close(both)
						}
						select {
						case <-both:
						case <-time.After(pgtest.Patience):
						}
					})
				}
			}
			at := driver.StepInstant()
			skipper, _ := d.runner(run, meet())
			waiter, _ := d.runner(run, meet())
			var wg sync.WaitGroup
			var skipAgain, waitAgain bool
			var skipErr, waitErr error
			wg.Add(2)
			go func() { defer wg.Done(); skipAgain, skipErr = skipper.Skip(d.steps[0], 1, at) }()
			go func() { defer wg.Done(); waitAgain, waitErr = d.register(waiter, rec, at) }()
			wg.Wait()
			ws, st := d.w.waits(run), d.w.steps(run)
			if len(ws)+len(st) != 1 || len(st) == 1 && st["approval"]["status"] != fl.StepSkipped {
				t.Fatalf("pair %d: the waits %v, the steps %v: want one decision", i, ws, st)
			}
			if met.Load() != 2 || tries.Load() < 3 {
				t.Fatalf("pair %d: %d drives met, %d tries: the transactions did not overlap", i, met.Load(), tries.Load())
			}
			if !skipAgain || skipErr != nil || len(ws) == 1 && (waitAgain || !retryLater(waitErr)) || len(ws) == 0 && (!waitAgain || waitErr != nil) {
				t.Fatalf("pair %d: the skip %v %v, the registration %v %v", i, skipAgain, skipErr, waitAgain, waitErr)
			}
			if s := d.w.run(run)["status"]; s != fl.RunRunning {
				t.Fatalf("pair %d: the run is %v", i, s)
			}
		}
	})
}

// T3 (Lean FlowDecide.one_decision_per_try, control no_wait_key_two_waits): two registrations of one (run, node, try) leave one wait,
// and the second is answered 409, which the driver reads again.
func TestDecideOneWaitPerTry(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		d := newDecideWorld(t, mk)
		run, rec := d.start()
		r, ans := d.runner(run, nil)
		if again, err := d.register(r, rec, driver.StepInstant()); again || !retryLater(err) {
			t.Fatalf("the first registration: %v %v", again, err)
		}
		if again, err := d.register(r, rec, driver.StepInstant()); !again || err != nil || !strings.HasPrefix(ans.last(), "409 ") {
			t.Fatalf("the second registration: %v %v, answered %s", again, err, ans.last())
		}
		if ws := d.w.waits(run); len(ws) != 1 {
			t.Fatalf("the waits: %v", ws)
		}
	})
}

// T5 (Lean FlowDecide.new_try_registers): a wait of try 1 that timed out has its failed row; after the operator's retry, try 2 registers its own
// wait, matched, and the run ends.
func TestDecideNewTryRegisters(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		quickPoll(t)
		w := newFlowWorld(t, mk)
		rec := w.refund(`{"amount":100}`)
		_, run := w.waitOn(waitDef(paidUntil, "1s"), rec)
		if got := w.ends(run); got != fl.RunIncident {
			t.Fatalf("%s: %v %v", got, w.steps(run), w.waits(run))
		}
		w.pay(rec)
		if code, m := w.call("POST", "/flow_runs/"+run+"/retry", "", "If-Match", w.etag("/flow_runs/"+run)); code != 200 {
			t.Fatalf("retry: %d %v", code, m)
		}
		if got := w.ends(run); got != fl.RunDone {
			t.Fatalf("%s: %v %v", got, w.steps(run), w.waits(run))
		}
		byTry := func(rows []map[string]any) map[float64]string {
			out := map[float64]string{}
			for _, x := range rows {
				if x["node"] == "approval" {
					out[x["try"].(float64)] = fmt.Sprint(x["status"]) + " " + codeOf(x)
				}
			}
			return out
		}
		_, page := w.call("GET", "/flow_steps?flow_run_id="+run, "")
		var rows []map[string]any
		for _, x := range page["items"].([]any) {
			rows = append(rows, x.(map[string]any))
		}
		if ws, st := byTry(w.waits(run)), byTry(rows); fmt.Sprint(ws) != "map[1:timeout  2:matched ]" || fmt.Sprint(st) != "map[1:failed wait_timeout 2:completed ]" {
			t.Errorf("the waits %v, the rows %v", ws, st)
		}
	})
}

// L4 of the Lean review (FlowDecide's world deletes no row): no row of flow_steps or flow_waits is deleted, by the engine or by a client, so no
// delete frees the key of a try or hides it from the other table's read.
func TestDecideNoRowDeleted(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		rec := w.refund(`{"amount":100}`)
		w.pay(rec)
		_, run := w.waitOn(waitDef(paidUntil, "1h"), rec)
		if got := w.ends(run); got != fl.RunDone {
			t.Fatalf("%s", got)
		}
		ctx := w.app.carry(t.Context())
		for _, p := range []string{"/flow_steps/" + w.steps(run)["approval"]["id"].(string), "/flow_waits/" + w.waits(run)[0]["id"].(string)} {
			_, h, _ := apiReq(ctx, w.app.engineAPI, "GET", p, "")
			if code, _, b := apiReq(ctx, w.app.engineAPI, "DELETE", p, "", "If-Match", h.Get("ETag")); code != 422 || !strings.Contains(b, "never deleted") {
				t.Errorf("the engine's DELETE %s: %d %s", p, code, b)
			}
			if code, _ := w.call("DELETE", p, "", "If-Match", h.Get("ETag")); code < 400 {
				t.Errorf("a client's DELETE %s: %d", p, code)
			}
			if code, _, _ := apiReq(ctx, w.app.engineAPI, "GET", p, ""); code != 200 {
				t.Errorf("%s is gone: %d", p, code)
			}
		}
	})
}
