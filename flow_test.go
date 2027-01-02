// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	fl "github.com/agentum-cloud/z0/internal/flow"
	"github.com/agentum-cloud/z0/internal/flow/driver"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/outbox"
	"github.com/agentum-cloud/z0/internal/postgres"
	"github.com/agentum-cloud/z0/internal/testdb"
	"github.com/agentum-cloud/z0/pgtest"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// ---- flow_decide ----

// The tests of one decision per (run, node, try) across the drives of a run (Lean FlowDecide): a `skipped` row and a wait of the same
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

// register is the drive's registration of the wait of the run on the refund rec, decided at at (Runner.Register, as the wait step calls it).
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
	if g.tries != 2 || !strings.HasPrefix(g.answer, "422 ") || !strings.Contains(g.answer, `"code":"`+fl.FaultDecided+`"`) || !g.secondAgain || g.secondErr != nil {
		t.Fatalf("the held drive: %d tries, answered %s, the driver %v %v; want two tries, 422 decided, read again", g.tries, g.answer, g.secondAgain, g.secondErr)
	}
}

// T1 (the wait first; Lean FlowDecide.wait_first_skip_refused, two_drives_one_commits): a drive that judged `when` FALSE is held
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
		if g.firstAgain || g.firstErr != nil { // a wait made waiting ends the drive: its own row looks at it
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
		if got := d.w.ends(run); got != fl.RunCompleted {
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
		// Keep the handler stopped until this drive has finished the run.
		r, _ := d.runner(run, nil)
		if err := r.DriveSafe(); err != nil {
			t.Fatalf("the drive after the race failed: %v", err)
		}
		if got := d.w.ends(run); got != fl.RunCompleted || d.w.steps(run)["mk"]["status"] != fl.StepCompleted || len(d.w.refunds()) != 2 {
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
		// Keep the handler stopped until this drive has finished the run.
		r, _ := d.runner(run, nil)
		if err := r.DriveSafe(); err != nil {
			t.Fatalf("the drive after the race failed: %v", err)
		}
		st := d.w.steps(run)
		if got := d.w.ends(run); got != fl.RunCompleted || st["approval"]["status"] != fl.StepCompleted || st["mk"]["status"] != fl.StepCompleted {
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
			if !skipAgain || skipErr != nil || len(ws) == 1 && (waitAgain || waitErr != nil) || len(ws) == 0 && (!waitAgain || waitErr != nil) {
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
		if again, err := d.register(r, rec, driver.StepInstant()); again || err != nil {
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
		if got := w.ends(run); got != fl.RunCompleted {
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
		if ws, st := byTry(w.waits(run)), byTry(rows); fmt.Sprint(ws) != "map[1:timed_out  2:matched ]" || fmt.Sprint(st) != "map[1:failed wait_timeout 2:completed ]" {
			t.Errorf("the waits %v, the rows %v", ws, st)
		}
	})
}

// FlowDecide's world deletes no row: no row of flow_steps or flow_waits is deleted, by the engine or by a client, so no
// delete frees the key of a try or hides it from the other table's read.
func TestDecideNoRowDeleted(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		rec := w.refund(`{"amount":100}`)
		w.pay(rec)
		_, run := w.waitOn(waitDef(paidUntil, "1h"), rec)
		if got := w.ends(run); got != fl.RunCompleted {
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

// ---- flow_defects ----

// Cask has an Optional field, note, that the app of TestATriggerOnAFieldTheAppNoLongerHasIsAFault starts again without.
type Cask struct{ Schema }

var caskNoNote bool

func (Cask) Fields() []Field {
	fs := []Field{Int("amount").Min(0).Optional()}
	if !caskNoNote {
		fs = append(fs, String("note").MaxLen(20).Optional())
	}
	return fs
}

// FlowInvoice is an app resource whose name starts with flow_: the engine reserves its five resources only.
type FlowInvoice struct{ Schema }

func (FlowInvoice) Fields() []Field { return []Field{Int("amount").Min(0).Optional()} }

func init() {
	rowsOf[reflect.TypeOf(Cask{})] = "[" + allowRow + "]"
	rowsOf[reflect.TypeOf(FlowInvoice{})] = "[" + allowRow + "]"
}

// TestATriggerOnAFieldTheAppNoLongerHasIsAFault: a version in force whose criteria read a field the app no longer has cannot be judged. A write of
// its trigger_type is a 500 that commits nothing (never "not met"), and a run started by hand is refused 422 hook_refused with the fault.
//
//testhygiene:serial writes caskNoNote, package state other tests share
func TestATriggerOnAFieldTheAppNoLongerHasIsAFault(t *testing.T) {
	quickPoll(t)
	caskNoNote = false
	t.Cleanup(func() { caskNoNote = false })
	boot := pgBoot(t, []Interface{Cask{}}, owned, withOpenFlowRules(), asAnnUnlessOwner)
	w, ts := boot()
	fid, vid := w.flow("casks", trigDef(`{"type":"cask.create","criteria":{"field":"$input.note","eq":"x"}}`, "1h"))
	activate(t, w.app, "", Cask{}, refundRows(fid))
	w.activateVersion(vid)
	w.make("/casks", `{"note":"x"}`)
	w.waitRuns(fid, 1) // while the app has the field, the criteria are judged and TRUE starts a run
	other := w.make("/casks", `{"note":"y"}`)

	caskNoNote = true
	w2 := restarted(t, w, ts, boot)
	if code, m := w2.call("POST", "/casks", `{"amount":1}`); code != 500 {
		t.Errorf("a write the version cannot be judged for: %d %v, want 500", code, m)
	}
	if _, page := w2.call("GET", "/casks", ""); len(page["items"].([]any)) != 2 {
		t.Errorf("the refused write committed: %v", page)
	}
	code, m := w2.call("POST", "/flow_runs", `{"flow_version_id":"`+vid+`","record_id":"`+other+`"}`)
	if got := toJSON(m); code != 422 || m["code"] != "hook_refused" || !strings.Contains(got, "unknown_path") || strings.Contains(got, "criteria_not_met") {
		t.Errorf("a run by hand: %d %v", code, m)
	}
}

// TestAnAppResourceNamedFlowSomethingFiresItsTrigger: only the five resources of the engine start nothing; an app resource named flow_invoice does.
func TestAnAppResourceNamedFlowSomethingFiresItsTrigger(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := worldOf(t, mk, []Interface{FlowInvoice{}}, owned, withOpenFlowRules(), asAnnUnlessOwner)
		fid, vid := w.flow("invoices", trigDef(`{"type":"flow_invoice.create"}`, "1h"))
		activate(t, w.app, "", FlowInvoice{}, refundRows(fid))
		w.activateVersion(vid)
		w.make("/flow_invoices", `{"amount":1}`)
		w.waitRuns(fid, 1)
	})
}

// ---- flow_definition ----

// RefundRequest and Payout are the two resources of the refund flow of docs/flow.md, "The definition".
type RefundRequest struct{ Schema }

// Fields lists the request: its status is a move's, its pin a Secret.
func (RefundRequest) Fields() []Field {
	return []Field{
		Enum("status").Values("new", "approved").Default("new").Strict().Filter(),
		Int("amount"),
		String("channel").MaxLen(20).Optional(),
		String("pin").MaxLen(20).Optional().Secret(),
		String("hold_id").MaxLen(36).Optional(),
	}
}

// Moves: approve.
func (RefundRequest) Actions() []Action {
	return []Action{Act("approve").Sets("status", "approved").From("new")}
}

// Payout is the payment of a request.
type Payout struct{ Schema }

// Fields lists the payout.
func (Payout) Fields() []Field { return []Field{Int("amount")} }

// Edges: the request paid.
func (Payout) Edges() []Edge { return []Edge{To("refund_request", RefundRequest{})} }

// definitionApp serves the refund resources with the flow resources open to ann; it answers the address and a function that saves a
// definition as a new draft version of one flow and answers the status and the body.
func definitionApp(t *testing.T) (*httptest.Server, func(def string) (int, string)) {
	t.Helper()
	return definitionAppOf(t, RefundRequest{}, Payout{})
}

// definitionAppOf is definitionApp over other resources.
func definitionAppOf(t *testing.T, schemas ...Interface) (*httptest.Server, func(def string) (int, string)) {
	t.Helper()
	_, ts := postgresApp(t, schemas, withOpenRules(), withOpenFlowRules(), asAnn)
	code, _, b := hdo(t, "POST", ts.URL+"/flows", `{"name":"refunds"}`)
	var f struct{ ID string }
	if err := json.Unmarshal([]byte(b), &f); code != 201 || err != nil {
		t.Fatalf("flow: %d %s", code, b)
	}
	return ts, func(def string) (int, string) {
		code, _, b := hdo(t, "POST", ts.URL+"/flow_versions", `{"flow_id":"`+f.ID+`","definition":`+def+`}`)
		return code, b
	}
}

// refusedAt says the save was refused (422) and one fault of the answer has the code (any code when "") at the pointer or inside it.
func refusedAt(t *testing.T, code int, body, wantCode, pointer string) {
	t.Helper()
	var a struct {
		Errors []struct{ Code, Field string }
	}
	if err := json.Unmarshal([]byte(body), &a); err != nil || code != 422 {
		t.Errorf("%d %s, want a 422 with errors at %s", code, body, pointer)
		return
	}
	for _, e := range a.Errors {
		if strings.HasPrefix(e.Field, pointer) && (wantCode == "" || e.Code == wantCode) {
			return
		}
	}
	t.Errorf("no fault %q at %s in %s", wantCode, pointer, body)
}

const (
	onCreate = `"trigger":{"type":"refund_request.create"},`
	pay      = `{"stepId":"pay","operationId":"create_payout","requestBody":{"refund_request_id":"$input.id","amount":"$input.amount"}}`
)

// saveRefusals are the definitions the save refuses, each with the code and the pointer of its fault; the grammar test reads them too.
var saveRefusals = map[string]struct{ def, code, at string }{
	"unknown operationId":    {`{"steps":[{"stepId":"a","operationId":"nope"}]}`, "unknown_operation", "/definition/steps/0/operationId"},
	"an own resource":        {`{"steps":[{"stepId":"a","operationId":"get_flow","parameters":{"id":"x"}}]}`, "module_resource", "/definition/steps/0/operationId"},
	"a later step":           {`{` + onCreate + `"steps":[{"stepId":"a","operationId":"get_refund_request","parameters":{"id":"$steps.b.x"}},{"stepId":"b","operationId":"get_refund_request","parameters":{"id":"$input.id"},"outputs":{"x":"$response.body#/id"}}]}`, "unknown_path", "/definition/steps/0/parameters/id"},
	"no trigger, no input":   {`{"steps":[{"stepId":"a","operationId":"get_refund_request","parameters":{"id":"$input.id"}}]}`, "unknown_path", "/definition/steps/0/parameters/id"},
	"an output not answered": {`{` + onCreate + `"steps":[{"stepId":"a","operationId":"get_refund_request","parameters":{"id":"$input.id"},"outputs":{"x":"$response.body#/nope"}}]}`, "unknown_path", "/definition/steps/0/outputs/x"},
	"an output of a Secret":  {`{` + onCreate + `"steps":[{"stepId":"a","operationId":"get_refund_request","parameters":{"id":"$input.id"},"outputs":{"x":"$response.body#/pin"}}]}`, "secret_field", "/definition/steps/0/outputs/x"},
	"delay zero":             {`{"steps":[{"stepId":"a","delay":"0s"}]}`, "bad_duration", "/definition/steps/0/delay"},
	"delay negative":         {`{"steps":[{"stepId":"a","delay":"-1h"}]}`, "bad_duration", "/definition/steps/0/delay"},
	"delay not a duration":   {`{"steps":[{"stepId":"a","delay":"soon"}]}`, "bad_duration", "/definition/steps/0/delay"},
	"self trigger":           {`{"trigger":{"type":"payout.create"},"steps":[{"stepId":"a","operationId":"create_payout","requestBody":{"amount":1}}]}`, "self_trigger", "/definition/steps/0/operationId"},
	"unknown event":          {`{"trigger":{"type":"refund_request.explode"},"steps":[` + pay + `]}`, "unknown_event", "/definition/trigger/type"},
	"an own resource event":  {`{"trigger":{"type":"flow_run.create"},"steps":[{"stepId":"a","delay":"1h"}]}`, "module_resource", "/definition/trigger/type"},
	"criteria off the input": {`{"trigger":{"type":"refund_request.create","criteria":{"field":"amount","gt":1}},"steps":[{"stepId":"a","delay":"1h"}]}`, "", "/definition/trigger/criteria"},
	"fields on a create":     {`{"trigger":{"type":"refund_request.create","fields":["amount"]},"steps":[{"stepId":"a","delay":"1h"}]}`, "schema", "/definition/trigger/fields"},
	"fields, a Secret":       {`{"trigger":{"type":"refund_request.update","fields":["pin"]},"steps":[{"stepId":"a","delay":"1h"}]}`, "unknown_path", "/definition/trigger/fields/0"},
	"fields, no such field":  {`{"trigger":{"type":"refund_request.patch","fields":["nope"]},"steps":[{"stepId":"a","delay":"1h"}]}`, "unknown_path", "/definition/trigger/fields/0"},
	"expect, a 404":          {`{"steps":[{"stepId":"a","operationId":"get_refund_request","parameters":{"id":"x"},"expect":["not_found"]}]}`, "bad_code", "/definition/steps/0/expect/0"},
	"expect, the old name":   {`{"steps":[{"stepId":"a","operationId":"get_refund_request","parameters":{"id":"x"},"expect":["move_refused"]}]}`, "bad_code", "/definition/steps/0/expect/0"},
	// a refusal of the rows is expected by its row alone, never by a code nor by the default
	"expect, bare not_allowed":        {`{"steps":[{"stepId":"a","operationId":"approve_refund_request","parameters":{"id":"x"},"expect":["not_allowed"]}]}`, "bad_code", "/definition/steps/0/expect/0"},
	"expect, undetermined":            {`{"steps":[{"stepId":"a","operationId":"approve_refund_request","parameters":{"id":"x"},"expect":["undetermined"]}]}`, "bad_code", "/definition/steps/0/expect/0"},
	"expect, insufficient_scope":      {`{"steps":[{"stepId":"a","operationId":"approve_refund_request","parameters":{"id":"x"},"expect":["insufficient_scope"]}]}`, "bad_code", "/definition/steps/0/expect/0"},
	"expect, read_refused":            {`{"steps":[{"stepId":"a","operationId":"approve_refund_request","parameters":{"id":"x"},"expect":["read_refused"]}]}`, "bad_code", "/definition/steps/0/expect/0"},
	"expect, operation_gone":          {`{"steps":[{"stepId":"a","operationId":"approve_refund_request","parameters":{"id":"x"},"expect":["operation_gone"]}]}`, "bad_code", "/definition/steps/0/expect/0"},
	"expect, not_landed":              {`{"steps":[{"stepId":"a","operationId":"approve_refund_request","parameters":{"id":"x"},"expect":["not_landed"]}]}`, "bad_code", "/definition/steps/0/expect/0"},
	"expect, the default row":         {`{"steps":[{"stepId":"a","operationId":"approve_refund_request","parameters":{"id":"x"},"expect":[{"row":"default"}]}]}`, "bad_code", "/definition/steps/0/expect/0/row"},
	"expect, a row not of a key form": {`{"steps":[{"stepId":"a","operationId":"approve_refund_request","parameters":{"id":"x"},"expect":[{"row":"Locked"}]}]}`, "bad_code", "/definition/steps/0/expect/0/row"},
	"expect, a row and a member":      {`{"steps":[{"stepId":"a","operationId":"approve_refund_request","parameters":{"id":"x"},"expect":[{"row":"k","table":"t"}]}]}`, "unknown_key", "/definition/steps/0/expect/0/table"},
	"expect, a row on a wait":         {`{"steps":[{"stepId":"w","expect":[{"row":"k"}],"wait":{"record":{"resource":"refund_request","id":"x"},"until":{"field":"status","eq":"approved"},"timeout":"1h"}}]}`, "bad_code", "/definition/steps/0/expect/0"},
	"an unknown decision":             {`{"steps":[{"stepId":"a","operationId":"evaluate_decision","parameters":{"id":"no-such-table"}}]}`, "unknown_decision", "/definition/steps/0/parameters/id"},
	"a Secret read":                   {`{` + onCreate + `"steps":[{"stepId":"a","operationId":"create_payout","requestBody":{"amount":"$input.pin"}}]}`, "secret_field", "/definition/steps/0/requestBody/amount"},
	"a Secret written":                {`{"steps":[{"stepId":"a","operationId":"create_refund_request","requestBody":{"pin":"1234"}}]}`, "secret_field", "/definition/steps/0/requestBody/pin"},
	"a schedule of 30 seconds":        {`{"trigger":{"schedule":{"every":"30s"}},"steps":[{"stepId":"a","delay":"1h"}]}`, "bad_duration", "/definition/trigger/schedule/every"},   // the rest is TestScheduleSaveRefusals
	"an at trigger":                   {`{"trigger":{"at":{"resource":"invoice"}},"steps":[{"stepId":"a","delay":"1h"}]}`, "unknown_resource", "/definition/trigger/at/resource"}, // the rest is TestAtSaveRefusals
	"a duplicate stepId":              {`{"steps":[{"stepId":"a","delay":"1h"},{"stepId":"a","delay":"1h"}]}`, "duplicate_name", "/definition/steps/1/stepId"},
	"two actions":                     {`{"steps":[{"stepId":"a","delay":"1h","wait":{}}]}`, "one_action", "/definition/steps/0"},
	"an unknown member":               {`{"steps":[{"stepId":"a","delay":"1h","sleep":1}]}`, "unknown_key", "/definition/steps/0/sleep"},
	"the option of a flow":            {`{"one_run_per_record":true,"steps":[{"stepId":"a","delay":"1h"}]}`, "unknown_key", "/definition/one_run_per_record"},
	"no step":                         {`{"steps":[]}`, "wrong_type", "/definition/steps"},
	// the each
	"an each over a get":             {eachSteps(`{"operationId":"get_refund_request"}`, eachPay), "not_supported", "/definition/steps/0/each/operationId"},
	"an each over no operation":      {eachSteps(`{"operationId":"nope"}`, eachPay), "unknown_operation", "/definition/steps/0/each/operationId"},
	"an each of 17 steps":            {eachSteps(listRefunds, strings.Repeat(eachPay+",", 16)+eachPay), "too_large", "/definition/steps/0/steps"},
	"a wait in an each":              {eachSteps(listRefunds, `{"stepId":"w","wait":{}}`), "unknown_key", "/definition/steps/0/steps/0/wait"},
	"a delay in an each":             {eachSteps(listRefunds, `{"stepId":"w","delay":"1h"}`), "unknown_key", "/definition/steps/0/steps/0/delay"},
	"an end in an each":              {eachSteps(listRefunds, `{"stepId":"w","operationId":"create_payout","end":{"field":"$item.amount","gt":1}}`), "unknown_key", "/definition/steps/0/steps/0/end"},
	"an each in an each":             {eachSteps(listRefunds, `{"stepId":"w","each":`+listRefunds+`,"steps":[`+eachPay+`]}`), "unknown_key", "/definition/steps/0/steps/0/each"},
	"steps without an each":          {`{"steps":[{"stepId":"a","delay":"1h","steps":[` + eachPay + `]}]}`, "schema", "/definition/steps/0/steps"},
	"an each without steps":          {`{"steps":[{"stepId":"e","each":` + listRefunds + `}]}`, "wrong_type", "/definition/steps/0"},
	"an each and a call":             {`{"steps":[{"stepId":"e","each":` + listRefunds + `,"operationId":"create_payout","steps":[` + eachPay + `]}]}`, "one_action", "/definition/steps/0"},
	"an each parameter, not indexed": {eachSteps(`{"operationId":"list_refund_requests","parameters":{"amount":1}}`, eachPay), "unindexed_read", "/definition/steps/0/each/parameters/amount"},
	"an each parameter, a Secret":    {eachSteps(`{"operationId":"list_refund_requests","parameters":{"pin":"1"}}`, eachPay), "unknown_path", "/definition/steps/0/each/parameters/pin"},
	"an each parameter reads $item":  {eachSteps(`{"operationId":"list_refund_requests","parameters":{"status":"$item.status"}}`, eachPay), "unknown_path", "/definition/steps/0/each/parameters/status"},
	"$item outside the body":         {`{"steps":[{"stepId":"p","operationId":"create_payout","requestBody":{"amount":"$item.amount"}}]}`, "unknown_path", "/definition/steps/0/requestBody/amount"},
	"$item of a Secret":              {eachSteps(listRefunds, `{"stepId":"p","operationId":"create_payout","requestBody":{"amount":"$item.pin"}}`), "unknown_path", "/definition/steps/0/steps/0/requestBody/amount"},
	"a sub step read after the join": {`{"steps":[{"stepId":"e","each":` + listRefunds + `,"steps":[{"stepId":"p","operationId":"create_payout","requestBody":{"amount":"$item.amount"},"outputs":{"x":"$response.body#/amount"}}]},` + pay + `,{"stepId":"q","operationId":"create_payout","requestBody":{"amount":"$steps.p.x"}}]}`, "unknown_path", "/definition/steps/2/requestBody/amount"},
	"a sub id of an earlier step":    {`{"steps":[{"stepId":"p","delay":"1h"},{"stepId":"e","each":` + listRefunds + `,"steps":[` + eachPay + `]}]}`, "duplicate_name", "/definition/steps/1/steps/0/stepId"},
	"a sub id of its each":           {`{"steps":[{"stepId":"p","each":` + listRefunds + `,"steps":[` + eachPay + `]}]}`, "duplicate_name", "/definition/steps/0/steps/0/stepId"},
	// the list step
	"a list, no object":            {`{"steps":[{"stepId":"l","operationId":"list_refund_requests","parameters":"status"}]}`, "wrong_type", "/definition/steps/0/parameters"},
	"a list, an unknown field":     {listStep(`{"nope":1}`), "unknown_path", "/definition/steps/0/parameters/nope"},
	"a list, not a Filter field":   {listStep(`{"amount":1}`), "unindexed_read", "/definition/steps/0/parameters/amount"},
	"a list, a Secret":             {listStep(`{"pin":"1"}`), "unknown_path", "/definition/steps/0/parameters/pin"},
	"a list, a bad operator":       {listStep(`{"status_gt":"new"}`), "unknown_path", "/definition/steps/0/parameters/status_gt"},
	"a list, sort not a Sort":      {listStep(`{"sort":"amount"}`), "unindexed_read", "/definition/steps/0/parameters/sort"},
	"a list, sort a Filter field":  {listStep(`{"sort":"-status"}`), "unindexed_read", "/definition/steps/0/parameters/sort"},
	"a list, sort no field":        {listStep(`{"sort":"nope"}`), "unknown_path", "/definition/steps/0/parameters/sort"},
	"a list, sort a Secret":        {listStep(`{"sort":"pin"}`), "unknown_path", "/definition/steps/0/parameters/sort"},
	"a list, sort a reference":     {`{` + onCreate + `"steps":[{"stepId":"l","operationId":"list_refund_requests","parameters":{"sort":"$input.channel"}}]}`, "unknown_path", "/definition/steps/0/parameters/sort"},
	"a list with expect":           {`{"steps":[{"stepId":"l","operationId":"list_refund_requests","expect":["action_refused"]}]}`, "unknown_key", "/definition/steps/0/expect"},
	"a list with outputs":          {`{"steps":[{"stepId":"l","operationId":"list_refund_requests","outputs":{"x":"$response.body#/items"}}]}`, "unknown_key", "/definition/steps/0/outputs"},
	"a list with a body":           {`{"steps":[{"stepId":"l","operationId":"list_refund_requests","requestBody":{"amount":1}}]}`, "unknown_key", "/definition/steps/0/requestBody"},
	"a list with a compensate":     {`{"steps":[{"stepId":"l","operationId":"list_refund_requests","compensate":{"operationId":"get_refund_request","parameters":{"id":"x"}}}]}`, "unknown_key", "/definition/steps/0/compensate"},
	"a compensate that lists":      {`{"steps":[{"stepId":"a","operationId":"create_payout","requestBody":{"amount":1},"compensate":{"operationId":"list_refund_requests"}}]}`, "not_supported", "/definition/steps/0/compensate/operationId"},
	"the ids as one id":            {`{"steps":[{"stepId":"l","operationId":"list_refund_requests"},{"stepId":"g","operationId":"get_refund_request","parameters":{"id":"$steps.l.ids"}}]}`, "kind_mismatch", "/definition/steps/1/parameters/id"},
	"the first of another, an id":  {`{"steps":[{"stepId":"l","operationId":"list_payouts"},{"stepId":"g","operationId":"get_refund_request","parameters":{"id":"$steps.l.first"}}]}`, "wrong_target", "/definition/steps/1/parameters/id"},
	"the first of another, a Ref":  {`{"steps":[{"stepId":"l","operationId":"list_payouts"},{"stepId":"p","operationId":"create_payout","requestBody":{"refund_request_id":"$steps.l.first","amount":1}}]}`, "wrong_target", "/definition/steps/1/requestBody/refund_request_id"},
	"the first of another, a term": {`{"steps":[{"stepId":"l","operationId":"list_payouts"},{"stepId":"p","operationId":"create_payout","requestBody":{"refund_request_id":{"ref":"$steps.l.first"},"amount":1}}]}`, "wrong_target", "/definition/steps/1/requestBody/refund_request_id"},
	"an edge's output, an id":      {`{"trigger":{"type":"refund_request.create"},"steps":[{"stepId":"p","operationId":"create_payout","requestBody":{"refund_request_id":"$input.id","amount":1},"outputs":{"r":"$response.body#/refund_request_id"}},{"stepId":"g","operationId":"get_payout","parameters":{"id":"$steps.p.r"}}]}`, "wrong_target", "/definition/steps/1/parameters/id"},
	// a list in an each's body; a record's own id given where another resource's id goes
	"a list in an each":            {eachSteps(listRefunds, `{"stepId":"m","operationId":"list_refund_requests","parameters":{"status":"$item.status"}}`), "not_supported", "/definition/steps/0/steps/0/operationId"},
	"$input.id of another, an id":  {`{` + onCreate + `"steps":[{"stepId":"g","operationId":"get_payout","parameters":{"id":"$input.id"}}]}`, "wrong_target", "/definition/steps/0/parameters/id"},
	"$item.id of another, an id":   {eachSteps(`{"operationId":"list_payouts"}`, `{"stepId":"g","operationId":"get_refund_request","parameters":{"id":"$item.id"}}`), "wrong_target", "/definition/steps/0/steps/0/parameters/id"},
	"an output of id, of another":  {`{` + onCreate + `"steps":[{"stepId":"a","operationId":"get_refund_request","parameters":{"id":"$input.id"},"outputs":{"r":"$response.body#/id"}},{"stepId":"g","operationId":"get_payout","parameters":{"id":"$steps.a.r"}}]}`, "wrong_target", "/definition/steps/1/parameters/id"},
	"$input.id of another, a wait": {`{` + onCreate + `"steps":[{"stepId":"w","wait":{"record":{"resource":"payout","id":"$input.id"},"until":{"field":"amount","gt":1},"timeout":"1h"}}]}`, "wrong_target", "/definition/steps/0/wait/record/id"}}

// listStep is a definition of one list step "l" over the refund requests, with the parameters.
func listStep(params string) string {
	return `{"steps":[{"stepId":"l","operationId":"list_refund_requests","parameters":` + params + `}]}`
}

// eachPay is a step of the body of an each that makes a payout of the amount of its item.
const (
	eachPay     = `{"stepId":"p","operationId":"create_payout","requestBody":{"amount":"$item.amount"}}`
	listRefunds = `{"operationId":"list_refund_requests"}`
)

// eachSteps is a definition of one each step "e" over each, with the body steps.
func eachSteps(each, steps string) string {
	return `{"steps":[{"stepId":"e","each":` + each + `,"steps":[` + steps + `]}]}`
}

// TestEachSaveChecks: an each over a list, with filter parameters of the Filter fields, a body that reads $item and the outputs of the
// steps before it in the body, and a later step that reads the join, is saved; the refusals are the rows of saveRefusals. A plain step
// that calls a list is a list step, saved (TestAListStepSaves).
func TestEachSaveChecks(t *testing.T) {
	t.Parallel()
	_, save := definitionApp(t)
	const ok = `{` + onCreate + `"steps":[{"stepId":"e","each":{"operationId":"list_refund_requests","parameters":{"status":"approved"}},"steps":[` +
		`{"stepId":"p","operationId":"create_payout","requestBody":{"refund_request_id":"$item.id","amount":"$item.amount"},"outputs":{"x":"$response.body#/amount"}},` +
		`{"stepId":"q","when":{"field":"$steps.p.x","gt":0},"operationId":"create_payout","requestBody":{"amount":"$steps.p.x"},"compensate":{"operationId":"get_refund_request","parameters":{"id":"$item.id"}}}]},` +
		`{"stepId":"after","when":{"field":"$steps.e.failed","eq":0},"delay":"1h","end":{"field":"$steps.e.count","gt":2}}]}`
	if code, body := save(ok); code != 201 {
		t.Fatalf("an each: %d %s", code, body)
	}
	if code, body := save(eachSteps(`{"operationId":"list_refund_requests","parameters":{"status":"$input.channel"}}`, eachPay)); code != 422 { // no trigger: $input has no field
		t.Errorf("a parameter that reads an input no trigger gives: %d %s", code, body)
	}
	_, body := save(eachSteps(`{"operationId":"nope"}`, eachPay))
	if strings.Contains(body, "create_payout") || strings.Contains(body, "get_refund_request") { // the close ones of an each are lists
		t.Errorf("an unknown operation of an each names an operation that is no list: %.300s", body)
	}
}

// TestSaveRefusals: a save of a version refuses what draft §4 forbids, every fault with the JSON Pointer of its place.
func TestSaveRefusals(t *testing.T) {
	t.Parallel()
	_, save := definitionApp(t)
	for name, c := range saveRefusals {
		t.Run(name, func(t *testing.T) {
			code, body := save(c.def)
			refusedAt(t, code, body, c.code, c.at)
		})
	}
}

// TestTheFaultsOfAConditionOfAFlowAreInItsErrors: a save that is refused for a condition is a 422 whose errors have the code of the fault and
// the pointer of the member at fault. A program tells the author by these words, so each is written out here.
func TestTheFaultsOfAConditionOfAFlowAreInItsErrors(t *testing.T) {
	t.Parallel()
	_, save := definitionAppOf(t, RefundRequest{}, Payout{}, Fine{})
	const atom = `{"field":"$input.amount","gt":0}`
	members := ""
	for c := 'a'; c < 'p'; c++ {
		members += `,"m` + string(c) + `":1`
	}
	full := `{"any":[` + strings.Repeat(atom+",", 199) + atom + `]}`
	for name, c := range map[string]struct{ when, code, at string }{
		"a long text":       {`{"field":"$input.channel","eq":"` + strings.Repeat("x", 2000) + `"}`, "too_large", "/eq"},
		"a deep tree":       {strings.Repeat(`{"all":[`, 5) + atom + strings.Repeat(`]}`, 5), "too_deep", "/all/0/all/0/all/0/all/0/all"},
		"a wide tree":       {`{"all":[` + full + `,` + full + `]}`, "too_many_nodes", "/all/1/any/124"},
		"many members":      {`{"field":"$input.amount","gt":0` + members + `}`, "too_many_members", ""},
		"a wrong type":      {`{"all":1}`, "wrong_type", "/all"},
		"an unknown member": {`{"field":"$input.amount","gt":0,"x":1}`, "unknown_key", "/x"},
		"two operators":     {`{"field":"$input.amount","gt":0,"lt":1}`, "two_operators", ""},
		"no operator":       {`{"field":"$input.amount"}`, "missing_operator", ""},
		"no field":          {`{"gt":0}`, "missing_field", ""},
		"an empty group":    {`{"any":[]}`, "empty_group", "/any"},
		"an empty list":     {`{"field":"$input.channel","in":[]}`, "empty_list", "/in"},
		"a long list":       {`{"field":"$input.channel","in":[` + strings.Repeat(`"a",`, 200) + `"a"]}`, "list_too_long", "/in"},
		"a bad reference":   {`{"field":"$input.channel","eq":{"ref":"x"}}`, "bad_reference", "/eq/ref"},
		"no duration":       {`{"field":"$input.created_at","gt":{"now":"soon"}}`, "bad_duration", "/gt/now"},
		"a day":             {`{"field":"$input.created_at","gt":{"now":"-3d"}}`, "calendar_unit", "/gt/now"},
		"a bad name":        {`{"field":"a.b","eq":1}`, "bad_name", "/field"},
		"an unknown field":  {`{"field":"$input.nope","eq":1}`, "unknown_path", "/field"},
		"another kind":      {`{"field":"$input.amount","gt":"x"}`, "kind_mismatch", "/gt"},
		"a Secret":          {`{"field":"$input.pin","eq":"1"}`, "secret_field", "/field"},
		"a list as a value": {`{"field":"$input.amount","gt":[1]}`, "value_not_scalar", "/gt"},
		"no value of it":    {`{"field":"$input.status","eq":"nope"}`, "bad_value", "/eq"},
		"in a group":        {`{"all":[` + atom + `,{"field":"$input.status","eq":"nope"}]}`, "bad_value", "/all/1/eq"},
	} {
		t.Run(name, func(t *testing.T) {
			code, body := save(`{` + onCreate + `"steps":[{"stepId":"w","delay":"1h","when":` + c.when + `}]}`)
			conditionRefused(t, code, body, c.code, "/definition/steps/0/when"+c.at)
		})
	}
	code, body := save(`{"trigger":{"type":"fine.create"},"steps":[{"stepId":"w","delay":"1h","when":{"field":"$input.price","gt":0.001}}]}`)
	conditionRefused(t, code, body, "scale_exceeded", "/definition/steps/0/when/gt")
	code, body = save(`{` + onCreate + `"steps":[{"stepId":"w","wait":{"record":{"resource":"refund_request","id":"$input.id"},"until":{"field":"created_at","lt":{"now":"-1h"}},"timeout":"1h"}}]}`)
	conditionRefused(t, code, body, "now_in_until", "/definition/steps/0/wait/until")
	if code, body = save(`{` + onCreate + `"steps":[{"stepId":"w","delay":"1h","when":` + atom + `}]}`); code != 201 {
		t.Errorf("the control: %d %s", code, body)
	}
}

// Fine has a decimal, whose digits a condition may not pass.
type Fine struct{ Schema }

func (Fine) Fields() []Field { return []Field{Decimal("price", 8, 2)} }

// conditionRefused says the save was refused with this one fault.
func conditionRefused(t *testing.T, code int, body, want, pointer string) {
	t.Helper()
	var a struct {
		Code   string
		Errors []struct{ Code, Field string }
	}
	if err := json.Unmarshal([]byte(body), &a); err != nil || code != 422 || a.Code != "hook_refused" || len(a.Errors) != 1 || a.Errors[0].Code != want || a.Errors[0].Field != pointer {
		t.Errorf("%d %.400s, want a 422 hook_refused with %s at %s", code, body, want, pointer)
	}
}

// TestAnUnknownOperationIdListsTheCloseOnes: the refusal keeps its code and its pointer and says which ids a step may call that share the
// most words with the one it gave (at most 12, only ones the save would accept); a caller the table refuses is told none of them.
func TestAnUnknownOperationIdListsTheCloseOnes(t *testing.T) {
	t.Parallel()
	_, save := definitionApp(t)
	closeOnes := func(id string) []string {
		code, body := save(`{"steps":[{"stepId":"a","operationId":"` + id + `"}]}`)
		refusedAt(t, code, body, "unknown_operation", "/definition/steps/0/operationId")
		var a struct {
			Errors []struct{ Code, Detail string }
		}
		_ = json.Unmarshal([]byte(body), &a)
		for _, e := range a.Errors {
			if e.Code == "unknown_operation" {
				_, rest, _ := strings.Cut(e.Detail, "close ones: ")
				rest, _, _ = strings.Cut(rest, ";")
				return strings.Split(rest, ", ")
			}
		}
		t.Fatalf("no unknown_operation in %s", body)
		return nil
	}
	if l := closeOnes("approve_request_refund"); l[0] != "approve_refund_request" {
		t.Errorf("the closest of approve_request_refund: %v", l)
	}
	l := closeOnes("zzz")
	if len(l) != 12 {
		t.Errorf("an id with no word in common lists %d, want 12: %v", len(l), l)
	}
	for _, id := range l {
		if strings.HasPrefix(id, "list_") || strings.HasSuffix(id, "_flow") || strings.Contains(id, "flow_") {
			t.Errorf("%s is listed and the save would refuse it", id)
		}
	}
	_, ts := postgresApp(t, []Interface{RefundRequest{}, Payout{}}) // no table in force: the create of a version is refused first
	code, _, body := hdo(t, "POST", ts.URL+"/flow_versions", `{"flow_id":"5b7c0f0e-3a0e-4f35-9d1a-0d6a3a4f9a11","definition":{"steps":[{"stepId":"a","operationId":"nope"}]}}`)
	if code != 403 || strings.Contains(body, "close ones") || strings.Contains(body, "approve_refund_request") {
		t.Errorf("a refused caller: %d %.200s", code, body)
	}
}

// TestSaveKeepsAStrictFieldWrite: a save refuses only what a run refuses for every value. A create may name the Default and a patch the
// stored value or an edge, so a step that writes a Strict field is saved and the run answers for the value it gets.
func TestSaveKeepsAStrictFieldWrite(t *testing.T) {
	t.Parallel()
	_, save := definitionApp(t)
	if code, body := save(`{"steps":[{"stepId":"a","operationId":"create_refund_request","requestBody":{"status":"approved"}}]}`); code != 201 {
		t.Fatalf("a step writing a Strict field: %d %s, want 201", code, body)
	}
}

// TestSaveRefusesWhatCoreOwns: a run is no person, so the activate of a Digest resource, which only core's route makes, is
// refused at the save as every run refuses it; an action of no owner is saved.
func TestSaveRefusesWhatCoreOwns(t *testing.T) {
	t.Parallel()
	_, save := definitionAppOf(t, StatusKey{}, RefundRequest{})
	const id = `"00000000-0000-4000-8000-000000000000"`
	code, body := save(`{"steps":[{"stepId":"a","operationId":"activate_status_key","parameters":{"id":` + id + `}}]}`)
	refusedAt(t, code, body, "not_supported", "/definition/steps/0/operationId")
	if code, body := save(`{"steps":[{"stepId":"a","operationId":"approve_refund_request","parameters":{"id":` + id + `}}]}`); code != 201 {
		t.Errorf("a step that is an action of no owner: %d %s, want 201", code, body)
	}
}

// TestWaitSaveChecks: a wait is saved when its record is one of the app, its id a reference of an id's kind, its until reads fields of that
// record and no instant, and it ends within 90 days; each refusal has the pointer of its place.
func TestWaitSaveChecks(t *testing.T) {
	t.Parallel()
	_, save := definitionApp(t)
	wait := func(w string) string {
		return `{` + onCreate + `"steps":[{"stepId":"w","wait":` + w + `}]}`
	}
	const rec = `"record":{"resource":"refund_request","id":"$input.id"}`
	const until = `"until":{"field":"status","eq":"approved"}`
	if code, body := save(wait(`{` + rec + `,` + until + `,"timeout":"72h"}`)); code != 201 {
		t.Fatalf("a valid wait: %d %s", code, body)
	}
	if code, body := save(wait(`{` + rec + `,` + until + `,"timeout":"2160h"}`)); code != 201 {
		t.Fatalf("a wait of 90 days: %d %s", code, body)
	}
	if code, body := save(wait(`{` + rec + `,` + until + `}`)); code != 201 {
		t.Fatalf("a wait with the default timeout: %d %s", code, body)
	}
	// a wait may list wait_timeout, and a later step then reads its code; without expect the code is no output of the wait
	expecting := func(expect string) string {
		return `{` + onCreate + `"steps":[{"stepId":"w",` + expect + `"wait":{` + rec + `,` + until + `}},{"stepId":"d","when":{"field":"$steps.w.code","ne":null},"delay":"1h"}]}`
	}
	if code, body := save(expecting(`"expect":["wait_timeout"],`)); code != 201 {
		t.Fatalf("a wait that lists wait_timeout: %d %s", code, body)
	}
	for name, c := range map[string]struct{ def, code, at string }{
		"the code without expect":     {expecting(``), "unknown_path", "/definition/steps/1/when"},
		"expect, a gone record":       {expecting(`"expect":["wait_record_gone"],`), "bad_code", "/definition/steps/0/expect/0"},
		"expect, a refusal of a call": {expecting(`"expect":["action_refused"],`), "bad_code", "/definition/steps/0/expect/0"},
		"expect, two codes":           {expecting(`"expect":["wait_timeout","wait_timeout"],`), "too_large", "/definition/steps/0/expect"},
		"expect on a delay":           {`{` + onCreate + `"steps":[{"stepId":"d","delay":"1h","expect":["wait_timeout"]}]}`, "one_action", "/definition/steps/0/expect"},
	} {
		t.Run(name, func(t *testing.T) {
			code, body := save(c.def)
			refusedAt(t, code, body, c.code, c.at)
		})
	}
	for name, c := range map[string]struct{ def, code, at string }{
		"no such resource":    {wait(`{"record":{"resource":"nope","id":"$input.id"},` + until + `}`), "unknown_resource", "/definition/steps/0/wait/record/resource"},
		"an own resource":     {wait(`{"record":{"resource":"flow_run","id":"$input.id"},"until":{"field":"status","eq":"completed"}}`), "module_resource", "/definition/steps/0/wait/record/resource"},
		"an id that is text":  {wait(`{"record":{"resource":"refund_request","id":"abc"},` + until + `}`), "bad_expression", "/definition/steps/0/wait/record/id"},
		"an id of a number":   {wait(`{"record":{"resource":"refund_request","id":"$input.amount"},` + until + `}`), "", "/definition/steps/0/wait/record/id"},
		"an id of an edge":    {`{"trigger":{"type":"payout.create"},"steps":[{"stepId":"w","wait":{"record":{"resource":"payout","id":"$input.refund_request_id"},` + until + `}}]}`, "wrong_target", "/definition/steps/0/wait/record/id"},
		"until on a Secret":   {wait(`{` + rec + `,"until":{"field":"pin","eq":"x"}}`), "secret_field", "/definition/steps/0/wait/until"},
		"until on no field":   {wait(`{` + rec + `,"until":{"field":"nope","eq":"x"}}`), "unknown_path", "/definition/steps/0/wait/until"},
		"until reads now":     {wait(`{` + rec + `,"until":{"field":"created_at","lt":{"now":"-1h"}}}`), "now_in_until", "/definition/steps/0/wait/until"},
		"no until":            {wait(`{` + rec + `}`), "wrong_type", "/definition/steps/0/wait"},
		"timeout of 91 days":  {wait(`{` + rec + `,` + until + `,"timeout":"2184h"}`), "bad_duration", "/definition/steps/0/wait/timeout"},
		"timeout zero":        {wait(`{` + rec + `,` + until + `,"timeout":"0s"}`), "bad_duration", "/definition/steps/0/wait/timeout"},
		"both members":        {wait(`{` + rec + `,` + until + `,"timeout":"72h","deadline":"2999-01-01T00:00:00Z"}`), "one_of", "/definition/steps/0/wait/deadline"},
		"a compensate":        {`{` + onCreate + `"steps":[{"stepId":"w","compensate":{"operationId":"get_refund_request"},"wait":{` + rec + `,` + until + `}}]}`, "no_compensate", "/definition/steps/0/compensate"},
		"a call and a member": {`{` + onCreate + `"steps":[{"stepId":"w","outputs":{},"wait":{` + rec + `,` + until + `}}]}`, "one_action", "/definition/steps/0/outputs"},
	} {
		t.Run(name, func(t *testing.T) {
			code, body := save(c.def)
			refusedAt(t, code, body, c.code, c.at)
		})
	}
}

// TestOldAndNewSaveChecks: a trigger's criteria may read $old when the write replaced a row (not a create) and $new when it left one (not
// a delete), by the same rules as $input: a field of the resource that is no Secret. Nothing else of a flow reads them.
func TestOldAndNewSaveChecks(t *testing.T) {
	t.Parallel()
	_, save := definitionApp(t)
	flow := func(typ, criteria string) string {
		return `{"trigger":{"type":"refund_request.` + typ + `","criteria":` + criteria + `},"steps":[{"stepId":"a","delay":"1h"}]}`
	}
	const crossed = `{"all":[{"field":"$old.amount","gt":10},{"field":"$new.amount","lte":10}]}`
	for name, def := range map[string]string{
		"a crossing on a patch":     flow("patch", crossed),
		"a crossing on an update":   flow("update", crossed),
		"$new on a create":          flow("create", `{"field":"$new.amount","gt":10}`),
		"$old on a delete":          flow("delete", `{"field":"$old.amount","gt":10}`),
		"$old with $input on patch": flow("patch", `{"all":[{"field":"$old.amount","gt":10},{"field":"$input.amount","lte":10}]}`),
	} {
		if code, body := save(def); code != 201 {
			t.Errorf("%s: %d %s", name, code, body)
		}
	}
	for name, c := range map[string]struct{ def, code, at string }{
		"$old on a create":     {flow("create", `{"field":"$old.amount","gt":10}`), "unknown_path", "/definition/trigger/criteria"},
		"$new on a delete":     {flow("delete", `{"field":"$new.amount","gt":10}`), "unknown_path", "/definition/trigger/criteria"},
		"$old, a Secret":       {flow("patch", `{"field":"$old.pin","eq":"x"}`), "secret_field", "/definition/trigger/criteria"},
		"$new, a Secret":       {flow("patch", `{"field":"$new.pin","eq":"x"}`), "secret_field", "/definition/trigger/criteria"},
		"$old, no such field":  {flow("patch", `{"field":"$old.nope","eq":"x"}`), "unknown_path", "/definition/trigger/criteria"},
		"$old in a step":       {`{` + onCreate + `"steps":[{"stepId":"a","when":{"field":"$old.amount","gt":1},"delay":"1h"}]}`, "unknown_path", "/definition/steps/0/when"},
		"$old in a step input": {`{"trigger":{"type":"refund_request.patch"},"steps":[{"stepId":"a","operationId":"create_payout","requestBody":{"amount":"$old.amount"}}]}`, "bad_expression", "/definition/steps/0/requestBody/amount"},
	} {
		t.Run(name, func(t *testing.T) {
			code, body := save(c.def)
			refusedAt(t, code, body, c.code, c.at)
		})
	}
}

// TestSaveKeepsTheRefundFlow: the flow of draft §4 is saved, with the type of its trigger written by the save and none a client sends.
func TestSaveKeepsTheRefundFlow(t *testing.T) {
	t.Parallel()
	ts, save := definitionApp(t)
	code, body := save(`{"trigger":{"type":"refund_request.create","criteria":{"field":"$input.channel","in":["web","phone"]}},"steps":[` +
		`{"stepId":"hold","operationId":"get_refund_request","parameters":{"id":"$input.id"},"outputs":{"held":"$response.body#/hold_id"},` +
		`"compensate":{"operationId":"approve_refund_request","parameters":{"id":"$input.id"}}},` +
		`{"stepId":"approval","when":{"field":"$input.amount","gt":100},"wait":{"record":{"resource":"refund_request","id":"$input.id"},"until":{"field":"status","eq":"approved"},"timeout":"72h"}},` +
		`{"stepId":"pay","operationId":"create_payout","requestBody":{"refund_request_id":"$input.id","amount":"$input.amount"},"expect":["unique_conflict"],"end":{"field":"$input.amount","gt":10000}},` +
		`{"stepId":"after","when":{"field":"$input.channel","eq":{"ref":"$steps.pay.code"}},"delay":"1h"}]}`)
	var v struct {
		ID          string
		TriggerType string `json:"trigger_type"`
	}
	if err := json.Unmarshal([]byte(body), &v); code != 201 || err != nil || v.TriggerType != "refund_request.create" {
		t.Fatalf("%d %s", code, body)
	}
	// a client never writes the type
	code, _, body = hdo(t, "POST", ts.URL+"/flow_versions", `{"flow_id":"`+flowOf(t, body)+`","trigger_type":"payout.create","definition":{"steps":[{"stepId":"a","delay":"1h"}]}}`)
	if code != 400 || !strings.Contains(body, `"generated"`) {
		t.Errorf("a client's trigger_type: %d %s", code, body)
	}
}

func flowOf(t *testing.T, version string) string {
	t.Helper()
	var v struct {
		FlowID string `json:"flow_id"`
	}
	if err := json.Unmarshal([]byte(version), &v); err != nil || v.FlowID == "" {
		t.Fatalf("no flow in %s", version)
	}
	return v.FlowID
}

// TestSaveLocksTableID: a decision table is written by its name and the version keeps its id: renaming the table afterwards changes nothing,
// and the version is still activated.
func TestSaveLocksTableID(t *testing.T) {
	t.Parallel()
	ts, save := definitionApp(t)
	code, _, body := hdo(t, "POST", ts.URL+"/decisions", `{"name":"refund-limit","resource":"refund_request"}`)
	var d struct{ ID string }
	if err := json.Unmarshal([]byte(body), &d); code != 201 || err != nil {
		t.Fatalf("decision: %d %s", code, body)
	}
	for _, body := range []string{`{"action":"get"}`, `{"record_id":"506937c9-1f89-48a8-b36c-ec3d4356251e"}`, `{"record_id":"506937c9-1f89-48a8-b36c-ec3d4356251e","action":"get","inputs":{}}`} {
		if status, r := save(`{"steps":[{"stepId":"check","operationId":"evaluate_decision","parameters":{"id":"refund-limit"},"requestBody":` + body + `}]}`); status != 422 {
			t.Fatalf("bad permission body %s: %d %s", body, status, r)
		}
	}
	code, body = save(`{"steps":[{"stepId":"check","operationId":"evaluate_decision","parameters":{"id":"refund-limit"},"requestBody":{"record_id":"506937c9-1f89-48a8-b36c-ec3d4356251e","action":"get"}}]}`)
	var v struct {
		ID         string
		Definition struct {
			Steps []struct{ Parameters struct{ ID string } }
		}
	}
	if err := json.Unmarshal([]byte(body), &v); code != 201 || err != nil || v.Definition.Steps[0].Parameters.ID != d.ID {
		t.Fatalf("the version holds %s, want the id %s of the table: %d %s", v.Definition.Steps[0].Parameters.ID, d.ID, code, body)
	}
	_, h, _ := hdo(t, "GET", ts.URL+"/decisions/"+d.ID, "")
	if code, _, b := hdo(t, "PATCH", ts.URL+"/decisions/"+d.ID, `{"name":"renamed"}`, "If-Match", h.Get("ETag"), "Content-Type", "application/merge-patch+json"); code != 200 {
		t.Fatalf("rename: %d %s", code, b)
	}
	_, _, again := hdo(t, "GET", ts.URL+"/flow_versions/"+v.ID, "")
	if !strings.Contains(again, d.ID) || strings.Contains(again, "refund-limit") {
		t.Errorf("after the rename the version reads %s", again)
	}
	activateFlowVersion(t, ts.URL, v.ID)
}

// TestSavesShareNoState: a save that names an output after a field (an output "pin" that is the channel) renames only its own copy of the
// catalogue: a later save still reads the field by its own name and still finds the Secret pin a Secret.
func TestSavesShareNoState(t *testing.T) {
	t.Parallel()
	_, save := definitionApp(t)
	for i := range 2 { // twice: the second save meets what the first left, if it left anything
		if code, body := save(`{` + onCreate + `"steps":[{"stepId":"a","operationId":"get_refund_request","parameters":{"id":"$input.id"},"outputs":{"pin":"$response.body#/channel"}}]}`); code != 201 {
			t.Fatalf("save %d: %d %s", i, code, body)
		}
	}
	code, body := save(`{` + onCreate + `"steps":[{"stepId":"a","operationId":"create_payout","requestBody":{"amount":"$input.pin"}}]}`)
	refusedAt(t, code, body, "secret_field", "/definition/steps/0/requestBody/amount")
	if code, body := save(`{` + onCreate + `"steps":[{"stepId":"a","operationId":"get_refund_request","parameters":{"id":"$input.id"},"outputs":{"c":"$response.body#/channel"}}]}`); code != 201 {
		t.Errorf("the field channel is still read by its name: %d %s", code, body)
	}
}

// onlyCreateDecisions is the option that lets a caller create decision tables and nothing else of them: it may save, it may not read.
func onlyCreateDecisions(c *config) {
	ts := []map[string]any{{"name": "create-decision", "resource": "decision",
		"table": tableOf(`[{"key":"c","when":{"field":"$request.action","eq":"create"},"then":{"effect":"allow"}}]`)}}
	b, _ := json.Marshal(ts)
	FixtureTables(b)(c)
}

// TestSaveFindsOnlyTheTablesTheCallerMayRead: a caller who may save flow versions but not read decisions is told "unknown_decision" of a table
// that is there, by its name and by its id, exactly as of one that is not.
func TestSaveFindsOnlyTheTablesTheCallerMayRead(t *testing.T) {
	t.Parallel()
	_, ts := postgresApp(t, []Interface{RefundRequest{}, Payout{}}, withOpenRules(), withOpenFlowRules(), asAnn)
	_, tsClosed := postgresApp(t, []Interface{RefundRequest{}, Payout{}}, withOpenFlowRules(), onlyCreateDecisions, asAnn)
	made := func(url string) (flowID, tableID string) {
		var f, d struct{ ID string }
		_, _, b := hdo(t, "POST", url+"/flows", `{"name":"refunds"}`)
		_ = json.Unmarshal([]byte(b), &f)
		code, _, b := hdo(t, "POST", url+"/decisions", `{"name":"secret-limits","resource":"refund_request"}`)
		if err := json.Unmarshal([]byte(b), &d); code != 201 || err != nil {
			t.Fatalf("decision: %d %s", code, b)
		}
		return f.ID, d.ID
	}
	saveWith := func(url, flowID, ref string) (int, string) {
		code, _, b := hdo(t, "POST", url+"/flow_versions", `{"flow_id":"`+flowID+`","definition":{"steps":[{"stepId":"a","operationId":"evaluate_decision","parameters":{"id":"`+ref+`"},"requestBody":{"record_id":"506937c9-1f89-48a8-b36c-ec3d4356251e","action":"get"}}]}}`)
		return code, b
	}
	flowID, tableID := made(ts.URL)
	for _, ref := range []string{"secret-limits", tableID} {
		if code, body := saveWith(ts.URL, flowID, ref); code != 201 {
			t.Fatalf("a caller who may read finds %q: %d %s", ref, code, body)
		}
	}
	flowID, tableID = made(tsClosed.URL)
	for _, ref := range []string{"secret-limits", tableID, "no-such-table", "5b7c0f0e-3a0e-4f35-9d1a-0d6a3a4f9a11"} {
		code, body := saveWith(tsClosed.URL, flowID, ref)
		refusedAt(t, code, body, "unknown_decision", "/definition/steps/0/parameters/id")
		if strings.Contains(body, "secret-limits") || strings.Contains(body, tableID) {
			t.Errorf("the refusal of %q names the table: %s", ref, body)
		}
	}
}

// TestAnUnreachableExpectWarnsOnlyToItsReader: a save warns expect_unreachable of a call of approve that expects
// action_refused when no allow row of the table in force of refund_request may judge a patch by a run of the flow, as the judge reads it.
// A person's edit beside the approve rows (g1 below) warns, so a person's patch row hides nothing; a row of approve and a patch does
// not, nor a patch row of the flow apart from its approve row. A caller who may not get the decision of refund_request is told nothing either way: the save answers the
// same whether the hidden table has that row or not. The seed's own save of the flow reads the table it made, so its version warns under
// that shape whoever may read the table.
func TestAnUnreachableExpectWarnsOnlyToItsReader(t *testing.T) {
	t.Parallel()
	g1 := `[{"key":"staff-writes","when":{"all":[{"field":"$request.action","in":["create","update","patch"]},{"field":"$request.kind","eq":"person"}]},"then":{"effect":"allow"}},` +
		`{"key":"staff-approves","when":{"all":[{"field":"$request.action","eq":"approve"},{"field":"$request.kind","eq":"person"}]},"then":{"effect":"allow"}},` +
		`{"key":"flow","when":{"all":[{"field":"$request.kind","eq":"service"},{"field":"$request.action","in":["get","approve"]}]},"then":{"effect":"allow"}}]`
	patched := strings.Replace(g1, `"in":["get","approve"]`, `"in":["get","approve","patch"]`, 1)
	apart := strings.TrimSuffix(g1, "]") + `,{"key":"flow-patches","when":{"all":[{"field":"$request.kind","eq":"service"},{"field":"$request.action","eq":"patch"}]},"then":{"effect":"allow"}}]`
	def := `{` + onCreate + `"steps":[{"stepId":"a","operationId":"approve_refund_request","parameters":{"id":"$input.id"},"expect":["action_refused"]}]}`
	for name, c := range map[string]struct {
		rows        string
		reads, want bool // the caller may get the decision; ann's save warns
	}{
		"a person's edit, read":     {g1, true, true},
		"a patch row of approve":    {patched, true, false},
		"a flow's patch apart":      {apart, true, false},
		"a person's edit, hidden":   {g1, false, false},
		"a patch row of it, hidden": {patched, false, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			decisions := withOpenRules()
			if !c.reads {
				decisions = onlyCreateDecisions
			}
			table, _ := json.Marshal(tableOf(c.rows))
			seed := seedOf(`{"name":"refunds-access","resource":"refund_request","table":`+string(table)+`}`, `{"name":"seeded","definition":`+def+`}`)
			_, ts := postgresApp(t, []Interface{RefundRequest{}, Payout{}}, decisions, withOpenFlowRules(), seed, asAnn)
			_, _, seeded := hdo(t, "GET", ts.URL+"/flow_versions", "")
			if !strings.Contains(seeded, `"definition"`) || strings.Contains(seeded, fl.WarnExpectUnreachable) != (c.rows == g1) {
				t.Errorf("the seed's version, with a person's edit %v: %s", c.rows == g1, seeded)
			}
			var f struct{ ID string }
			_, _, b := hdo(t, "POST", ts.URL+"/flows", `{"name":"refunds"}`)
			_ = json.Unmarshal([]byte(b), &f)
			code, _, body := hdo(t, "POST", ts.URL+"/flow_versions", `{"flow_id":"`+f.ID+`","definition":`+def+`}`)
			if code != 201 || strings.Contains(body, fl.WarnExpectUnreachable) != c.want {
				t.Errorf("ann's save: %d %s, want a warning %v", code, body, c.want)
			}
		})
	}
}

// TestSaveAsksTheReadOfATableAsTheAgentThatSaves:the question "may the caller read this table" is the caller's with the agent it acts through: a
// row that refuses the read to whoever acts through bot hides the table from a save made through bot (an app with no WithAuth gives the question
// the actor of the request, and the agent is part of it).
func TestSaveAsksTheReadOfATableAsTheAgentThatSaves(t *testing.T) {
	t.Parallel()
	noBotReads := func(c *config) {
		ts := []map[string]any{{"name": "decisions", "resource": "decision", "table": tableOf(`[` + allowRow + `,{"key":"no-bot-reads","when":{"all":[{"field":"$request.action","eq":"get"},{"field":"$actor.via","has":"bot"}]},"then":{"effect":"deny"}}]`)}}
		b, _ := json.Marshal(ts)
		FixtureTables(b)(c)
	}
	_, ts := postgresApp(t, []Interface{RefundRequest{}, Payout{}}, withOpenFlowRules(), noBotReads, asTestActor)
	var f struct{ ID string }
	_, _, b := hdo(t, "POST", ts.URL+"/flows", `{"name":"refunds"}`)
	_ = json.Unmarshal([]byte(b), &f)
	if code, _, b := hdo(t, "POST", ts.URL+"/decisions", `{"name":"secret-limits","resource":"refund_request"}`); code != 201 {
		t.Fatalf("decision: %d %s", code, b)
	}
	save := func(who string) (int, string) {
		code, _, b := hdo(t, "POST", ts.URL+"/flow_versions", `{"flow_id":"`+f.ID+`","definition":{"steps":[{"stepId":"a","operationId":"evaluate_decision","parameters":{"id":"secret-limits"},"requestBody":{"record_id":"506937c9-1f89-48a8-b36c-ec3d4356251e","action":"get"}}]}}`, "X-Test-Actor", who)
		return code, b
	}
	if code, body := save("ann:person"); code != 201 {
		t.Fatalf("a person who may read finds the table: %d %s", code, body)
	}
	code, body := save("ann:agent:bot")
	refusedAt(t, code, body, "unknown_decision", "/definition/steps/0/parameters/id")
}

// TestASaveRefusedToTheAgentTellsItNothingOfTheFlows: the question the Hook of flow_versions asks first (may the caller create this) carries the
// agent, so a row that refuses a create to whoever acts through bot is its answer for a flow that exists and for one that does not: the 422 of the
// definition, the same text twice or two different ones, is never the bot's to read. An app with no WithAuth gives the question the actor and
// the agent of the request itself.
func TestASaveRefusedToTheAgentTellsItNothingOfTheFlows(t *testing.T) {
	t.Parallel()
	noBotSaves := func(c *config) {
		ts := []map[string]any{{"name": "versions", "resource": "flow_version", "table": tableOf(`[` + allowRow + `,{"key":"no-bot","when":{"field":"$actor.via","has":"bot"},"then":{"effect":"deny"}}]`)}}
		b, _ := json.Marshal(ts)
		FixtureTables(b)(c)
	}
	_, ts := postgresApp(t, []Interface{RefundRequest{}, Payout{}}, withOpenFlowRules("flow", "flow_run", "flow_step", "flow_wait"), noBotSaves, asTestActor)
	var f struct{ ID string }
	_, _, b := hdo(t, "POST", ts.URL+"/flows", `{"name":"refunds"}`)
	_ = json.Unmarshal([]byte(b), &f)
	save := func(who, flow string) (int, string) {
		code, _, b := hdo(t, "POST", ts.URL+"/flow_versions", `{"flow_id":"`+flow+`","definition":{"steps":[{"stepId":"a","operationId":"create_payout","requestBody":{"amount":1}}]}}`, "X-Test-Actor", who)
		return code, b
	}
	if code, body := save("ann:person", f.ID); code != 201 {
		t.Fatalf("a person saves: %d %s", code, body)
	}
	for _, flow := range []string{f.ID, "0b9c6c3e-5f0e-4a35-8a53-6a1c1d6f3f10"} {
		if code, body := save("ann:agent:bot", flow); code != 403 || strings.Contains(body, "flow") && !strings.Contains(body, "forbidden") {
			t.Errorf("an agent the table refuses saves for flow %s: %d %s, want the 403 of the table", flow, code, body)
		}
	}
}

// TestNoFlowIsNamedLikeAnID: a policy names a flow by its name and the judge reads its id, so no flow is named like an id (the twin of
// TestNoTableIsNamedLikeAnID): the Hook of flows refuses such a name at the create and at a rename.
func TestNoFlowIsNamedLikeAnID(t *testing.T) {
	t.Parallel()
	ts, _ := definitionApp(t)
	const shaped = "5b7c0f0e-3a0e-4f35-9d1a-0d6a3a4f9a11"
	code, _, body := hdo(t, "POST", ts.URL+"/flows", `{"name":"`+shaped+`"}`)
	refusedAt(t, code, body, "bad_name", "/name")
	var f struct{ ID string }
	code, _, body = hdo(t, "POST", ts.URL+"/flows", `{"name":"other"}`)
	if err := json.Unmarshal([]byte(body), &f); code != 201 || err != nil {
		t.Fatalf("flow: %d %s", code, body)
	}
	_, h, _ := hdo(t, "GET", ts.URL+"/flows/"+f.ID, "")
	code, _, body = hdo(t, "PATCH", ts.URL+"/flows/"+f.ID, `{"name":"`+shaped+`"}`, "If-Match", h.Get("ETag"), "Content-Type", "application/merge-patch+json")
	refusedAt(t, code, body, "bad_name", "/name")
}

// TestNoTableIsNamedLikeAnID: a value of the shape of an id is an id only, so a table is never named so: the Hook of decisions refuses such a
// name at the create and at a rename, and a reference of that shape finds the table of that id, never one of that name.
func TestNoTableIsNamedLikeAnID(t *testing.T) {
	t.Parallel()
	ts, save := definitionApp(t)
	const shaped = "5b7c0f0e-3a0e-4f35-9d1a-0d6a3a4f9a11"
	code, _, body := hdo(t, "POST", ts.URL+"/decisions", `{"name":"`+shaped+`"}`)
	refusedAt(t, code, body, "bad_name", "/name")
	var d struct{ ID string }
	code, _, body = hdo(t, "POST", ts.URL+"/decisions", `{"name":"limits"}`)
	if err := json.Unmarshal([]byte(body), &d); code != 201 || err != nil {
		t.Fatalf("decision: %d %s", code, body)
	}
	_, h, _ := hdo(t, "GET", ts.URL+"/decisions/"+d.ID, "")
	code, _, body = hdo(t, "PATCH", ts.URL+"/decisions/"+d.ID, `{"name":"`+shaped+`"}`, "If-Match", h.Get("ETag"), "Content-Type", "application/merge-patch+json")
	refusedAt(t, code, body, "bad_name", "/name")
	code, body = save(`{"steps":[{"stepId":"a","operationId":"evaluate_decision","parameters":{"id":"` + shaped + `"}}]}`)
	refusedAt(t, code, body, "unknown_decision", "/definition/steps/0/parameters/id")
}

// ---- flow_delete_trigger ----

// A delete trigger's run reads the deleted record by the get of a deleted record (the table asked as for a live one, then with
// IncludeDeleted), as the flow's account; a table that refuses that read makes the same no-run as an unreadable update trigger.

func (w *flowWorld) remove(id string) {
	w.t.Helper()
	if code, _, b := hdo(w.t, "DELETE", w.base+"/refunds/"+id, "", "If-Match", w.etag("/refunds/"+id)); code != 200 && code != 204 {
		w.t.Fatalf("DELETE %s: %d %s", id, code, b)
	}
}

// TestADeleteTriggerStartsOneRunOnTheDeletedRow: the run's input is the deleted row, with no document member of the hypermedia answer.
func TestADeleteTriggerStartsOneRunOnTheDeletedRow(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		fid := w.crossingFlow("gone", `{"type":"refund.delete","criteria":{"field":"$old.amount","gt":10}}`)
		small := w.make("/refunds", `{"amount":5}`)
		big := w.make("/refunds", `{"amount":12,"note":"bye"}`)
		w.remove(small) // $old.amount is 5: no run
		w.remove(big)
		w.waitRuns(fid, 1)
		w.quiet()
		runs := w.runsOf(fid, 0)
		if len(runs) != 1 || runs[0]["record_id"] != big {
			t.Fatalf("runs %v, want one, for the record that was deleted with amount over 10", runs)
		}
		in, _ := runs[0]["input"].(map[string]any)
		if in["id"] != big || in["note"] != "bye" || in["deleted_at"] == nil || in["amount"] != json.Number("12") && in["amount"] != float64(12) {
			t.Errorf("input %v, want the deleted row", in)
		}
		for k := range in {
			if k[0] == '_' {
				t.Errorf("input holds %q, a member of the document", k)
			}
		}
	})
}

// TestADeleteTriggerOnATableThatRefusesTheRead: the table the flow's account is asked refuses the deleted record (as it refuses the live one): the
// run is not made and the delivery is done, as for an update trigger whose record the flow cannot read; a record the table allows makes its run.
//
//testhygiene:serial slog.SetDefault: it reads the process log
func TestADeleteTriggerOnATableThatRefusesTheRead(t *testing.T) {
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		made := logged(t)
		fid := w.crossingFlow("gone", `{"type":"refund.delete"}`)
		activate(t, w.app, "", Refund{}, `[{"key":"people","when":{"field":"$request.kind","eq":"person"},"then":{"effect":"allow"}},`+
			`{"key":"flow","when":{"all":[{"field":"$actor.id","eq":"`+fid+`"},{"field":"note","eq":"ok"}]},"then":{"effect":"allow"}}]`)
		hidden := w.make("/refunds", `{"amount":12,"note":"hidden"}`)
		w.remove(hidden)
		w.quiet() // a delivery that met a transient is not at rest: its retry is due within two polls
		if runs := w.runsOf(fid, 0); len(runs) != 0 || made("a trigger made no run") != 1 {
			t.Fatalf("runs %v, no-run lines %d, want none and one", runs, made("a trigger made no run"))
		}
		shown := w.make("/refunds", `{"amount":12,"note":"ok"}`)
		w.remove(shown)
		if runs := w.waitRuns(fid, 1); runs[0]["record_id"] != shown {
			t.Errorf("runs %v", runs)
		}
	})
}

// TestARestoreTriggerReadsOld: a restore leaves a live record and replaces the deleted one, which is $old.
func TestARestoreTriggerReadsOld(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		fid := w.crossingFlow("back", `{"type":"refund.restore","criteria":{"field":"$old.amount","gt":10}}`)
		small := w.make("/refunds", `{"amount":5}`)
		big := w.make("/refunds", `{"amount":12}`)
		for _, id := range []string{small, big} {
			w.remove(id)
			if code, _, b := hdo(t, "POST", w.base+"/refunds/"+id+"/restore", "", "If-Match", `"2"`); code != 200 {
				t.Fatalf("restore %s: %d %s", id, code, b)
			}
		}
		w.waitRuns(fid, 1)
		w.quiet()
		runs := w.runsOf(fid, 0)
		if len(runs) != 1 || runs[0]["record_id"] != big {
			t.Fatalf("runs %v, want one, for the record restored with amount over 10", runs)
		}
		if in, _ := runs[0]["input"].(map[string]any); in["deleted_at"] != nil {
			t.Errorf("input %v: a restored record is live", in)
		}
	})
}

// ---- flow_expect ----

// A Shard is paid by a move whose Hook writes another shard: a write of the step's own resource below the step's own judgement.
type Shard struct{ Schema }

func (Shard) Fields() []Field {
	return []Field{String("note").MaxLen(20).Optional(), Enum("status").Values("open", "paid").Default("open")}
}
func (Shard) Actions() []Action { return []Action{Act("pay").Sets("status", "paid").From("open")} }
func (Shard) Hook() Hook {
	return func(ctx context.Context, req Request, _ map[string]any) error {
		if req.Action != "pay" {
			return nil
		}
		_, err := WriterFrom(ctx).Create("shard", map[string]any{"note": "shadow"})
		return err
	}
}

func init() { rowsOf[reflect.TypeOf(Shard{})] = "[" + allowRow + "]" }

// expectRows are the refund rows of TestARowTheStepExpects: people do everything, the flows of ids do everything, those of reads only get, and
// three deny rows refuse a pay: locked (an amount over 100, undetermined with none), frozen (the note frozen), and hidden (the note hidden, a
// get too). locked is named as, a rename.
func expectRows(ids, reads []string, locked string) string {
	in := func(l []string) string { b, _ := json.Marshal(l); return string(b) }
	return `[{"key":"people","when":{"field":"$request.kind","eq":"person"},"then":{"effect":"allow"}},` +
		`{"key":"flows","when":{"field":"$actor.id","in":` + in(ids) + `},"then":{"effect":"allow"}},` +
		`{"key":"reads","when":{"all":[{"field":"$actor.id","in":` + in(reads) + `},{"field":"$request.action","eq":"get"}]},"then":{"effect":"allow"}},` +
		`{"key":"` + locked + `","when":{"all":[{"field":"$request.action","eq":"pay"},{"field":"$old.amount","gt":100}]},"then":{"effect":"deny"}},` +
		`{"key":"frozen","when":{"all":[{"field":"$request.action","eq":"pay"},{"field":"$old.note","eq":"frozen"}]},"then":{"effect":"deny"}},` +
		`{"key":"hidden","when":{"all":[{"field":"$request.action","in":["get","pay"]},{"field":"note","eq":"hidden"}]},"then":{"effect":"deny"}}]`
}

// noOf is the outcome.no of the row of node.
func noOf(w *flowWorld, run, node string) map[string]any {
	o, _ := w.steps(run)[node]["outcome"].(map[string]any)
	no, _ := o["no"].(map[string]any)
	return no
}

// TestARowTheStepExpects (FlowExpect): a call that lists {"row": k} takes a refusal by the row k of its target's table, judged before
// the send or in the send's own transaction, as its outcome: failed, kept as not_allowed with the row and the match's mark, read by the later
// steps as code and row, and nothing written. Every other refusal stays an incident: another row, the default (a lost grant), undetermined by
// the listed row, the read refused before the send, a nested write of the same table refused by the listed row (a Hook's), another table's
// refusal naming the key (a Hook's), a 403 with the row on the wire alone, and the row renamed. With no expect the same refusal is judged the
// same way and is an incident.
func TestARowTheStepExpects(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := worldOf(t, mk, []Interface{Refund{}, Bill{}, Stub{}, Shard{}}, owned, withOpenFlowRules(), asAnnUnlessOwner)
		refund := func(body string) string { return w.make("/refunds", body) }
		a, b, c, d := refund(`{"amount":200,"note":"a"}`), refund(`{"amount":40,"note":"b"}`), refund(`{"amount":40,"note":"frozen"}`), refund(`{"amount":40,"note":"frozen"}`)
		e, u, h, a2, f := refund(`{"amount":40,"note":"e"}`), refund(`{"note":"u"}`), refund(`{"amount":40,"note":"hidden"}`), refund(`{"amount":200,"note":"a2"}`), refund(`{"amount":40,"note":"f"}`)
		bill, shard := w.make("/bills", `{}`), w.make("/shards", `{"note":"l"}`)

		// the send's own transaction sees b over 100 (the check before it did not); f's 403 is the wire's alone, naming the row
		var once sync.Once
		tap(t, func(next http.Handler, rw http.ResponseWriter, r *http.Request) {
			switch r.Method + " " + r.URL.Path {
			case "POST /refunds/" + b + "/pay":
				once.Do(func() {
					_, hd, _ := hdo(t, "GET", w.base+"/refunds/"+b, "")
					if code, _, body := hdo(t, "PATCH", w.base+"/refunds/"+b, `{"amount":200}`, "Content-Type", "application/merge-patch+json", "If-Match", hd.Get("ETag")); code != 200 {
						t.Errorf("patch b: %d %s", code, body)
					}
				})
			case "POST /refunds/" + f + "/pay":
				rw.Header().Set("Content-Type", "application/problem+json")
				rw.WriteHeader(http.StatusForbidden)
				_ = json.NewEncoder(rw).Encode(map[string]any{"status": 403, "code": "forbidden", "decision": "refund", "row": "locked"})
				return
			}
			next.ServeHTTP(rw, r)
		})

		pay := func(res, id, expect string) string {
			return `{"stepId":"pay","operationId":"pay_` + res + `","parameters":{"id":"` + id + `"}` + expect + `}`
		}
		after := func(id, row string) string {
			return `{"stepId":"` + id + `","when":{"all":[{"field":"$steps.pay.code","eq":"not_allowed"},{"field":"$steps.pay.row","eq":"` + row + `"}]},"operationId":"create_refund","requestBody":{"amount":1,"note":"` + id + `"}}`
		}
		locked := `,"expect":[{"row":"locked"}]`
		flows := map[string]string{
			"before":     defOf(pay("refund", a, locked), after("before", "locked")),
			"send":       defOf(pay("refund", b, locked), after("send", "locked")),
			"two":        defOf(pay("refund", c, `,"expect":[{"row":"locked"},{"row":"frozen"}]`), after("two_locked", "locked"), after("two_frozen", "frozen")),
			"other_row":  defOf(pay("refund", d, locked), after("other_row", "frozen")),
			"lost":       defOf(pay("refund", e, locked)),
			"undecided":  defOf(pay("refund", u, locked)),
			"hidden":     defOf(pay("refund", h, `,"expect":[{"row":"hidden"}]`)),
			"none":       defOf(pay("refund", a2, "")),
			"forged":     defOf(pay("refund", f, locked)),
			"nested":     defOf(pay("shard", shard, locked)),
			"otherTable": defOf(pay("bill", bill, locked)),
		}
		fids, vids, granted := map[string]string{}, map[string]string{}, []string{}
		for name, def := range flows {
			fids[name], vids[name] = w.flow(name, def)
			if name != "lost" {
				granted = append(granted, fids[name])
			}
		}
		const title = "Phiếu đã khóa sổ" // (what the page of the run says, as it was then)
		activate(t, w.app, "", Refund{}, strings.Replace(expectRows(granted, []string{fids["lost"]}, "locked"), `"key":"locked"`, `"key":"locked","title":"`+title+`"`, 1))
		activate(t, w.app, "", Shard{}, `[{"key":"people","when":{"field":"$request.kind","eq":"person"},"then":{"effect":"allow"}},`+
			`{"key":"flow","when":{"all":[{"field":"$actor.id","eq":"`+fids["nested"]+`"},{"field":"$request.action","in":["get","pay","create"]}]},"then":{"effect":"allow"}},`+
			`{"key":"locked","when":{"all":[{"field":"$request.action","eq":"create"},{"field":"$request.kind","ne":"person"}]},"then":{"effect":"deny"}}]`)
		activate(t, w.app, "", Bill{}, refundRows(fids["otherTable"]))
		activate(t, w.app, "", Stub{}, `[`+stubReads+`,{"key":"locked","when":{"field":"$request.action","eq":"create"},"then":{"effect":"deny"}}]`)

		runs := map[string]string{}
		for name := range flows {
			runs[name] = w.start(fids[name], vids[name], "bob", "", "k-"+name)
		}
		ends := map[string]string{}
		for name, run := range runs {
			ends[name] = w.ends(run)
		}

		// kept: before the send (refused_before_send_goes_on), in the send (gl_lock_race_goes_on), and which of two rows (two_rows_read_apart)
		for name, want := range map[string]map[string]string{"before": {"before": fl.StepCompleted}, "send": {"send": fl.StepCompleted},
			"two": {"two_locked": fl.StepSkipped, "two_frozen": fl.StepCompleted}} {
			run := runs[name]
			if ends[name] != fl.RunCompleted {
				t.Errorf("%s: the run is %s: %v", name, ends[name], w.steps(run))
				continue
			}
			no := noOf(w, run, "pay")
			row, said, members := "locked", any(title), 5
			if name == "two" {
				row, said, members = "frozen", nil, 4
			}
			if statusOf(w, run, "pay") != fl.StepFailed || no["code"] != fl.IncidentNotAllowed || no["row"] != row || no[fl.RowTitleKey] != said || no[fl.ExpectedKey] != true || no["status"] != float64(403) || len(no) != members { // no table, version or near
				t.Errorf("%s: the step keeps %v", name, no)
			}
			for node, st := range want {
				if got := statusOf(w, run, node); got != st {
					t.Errorf("%s: %s is %q, want %q: %v", name, node, got, st, w.steps(run))
				}
			}
		}
		for _, id := range []string{a, b, c} { // an expected refusal pays nothing
			if _, m := w.call("GET", "/refunds/"+id, ""); m["status"] != "open" {
				t.Errorf("the refused refund %s is %v", id, m["status"])
			}
		}

		// incidents: the step keeps no mark, whatever row it names
		for name, row := range map[string]string{"other_row": "frozen", "lost": "", "undecided": "", "hidden": "", "none": "locked", "forged": "", "nested": "", "otherTable": ""} {
			run := runs[name]
			no := noOf(w, run, "pay")
			if ends[name] != fl.RunIncident || statusOf(w, run, "pay") != fl.StepFailed || no[fl.ExpectedKey] != nil || no["row"] != nilIfEmpty(row) {
				t.Errorf("%s: the run is %s, the step keeps %v", name, ends[name], no)
			}
			if name == "other_row" && statusOf(w, run, "other_row") != "" {
				t.Errorf("other_row: a later step ran: %v", w.steps(run))
			}
		}
		if no := noOf(w, runs["hidden"], "pay"); no["code"] != fl.IncidentReadRefused {
			t.Errorf("hidden: %v", no)
		}
		// expect changes no judgement: the same refusal with and without it, the mark alone apart (Law 4)
		if b, n := noOf(w, runs["before"], "pay"), noOf(w, runs["none"], "pay"); b["code"] != n["code"] || b["row"] != n["row"] || b["status"] != n["status"] || len(b) != len(n)+1 {
			t.Errorf("with expect %v, without %v", b, n)
		}

		// renamed_row_incident: the row is held now; the step that lists locked meets it as another row
		activate(t, w.app, "", Refund{}, expectRows(granted, []string{fids["lost"]}, "held"))
		run := w.start(fids["before"], vids["before"], "bob", "", "k-renamed")
		if got := w.ends(run); got != fl.RunIncident || noOf(w, run, "pay")["row"] != "held" || noOf(w, run, "pay")[fl.ExpectedKey] != nil {
			t.Errorf("a renamed row: %s %v", got, w.steps(run))
		}
	})
}

// TestAnOkEvaluateReadsNoRow (FlowExpect `lift`: an ok answer's code and row are empty): a table asked with `expect` answers deny
// by its row short, and the step completes; a later step reads its row as NULL, not the answering row (which the step row keeps), so the
// branch of a refusal does not run and the run ends completed.
func TestAnOkEvaluateReadsNoRow(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk, withOpenFlowRules("decision"))
		_, page := w.call("GET", "/decisions?resource=refund", "")
		items, _ := page["items"].([]any)
		if len(items) != 1 {
			t.Fatalf("the table of the refunds: %v", page)
		}
		name, _ := items[0].(map[string]any)["name"].(string)
		check := `{"stepId":"check","operationId":"evaluate_decision","parameters":{"id":"` + name + `"},"requestBody":{"record_id":"$steps.mk.rid","action":"pay"},` +
			`"outputs":{"effect":"$response.body#/effect"},"expect":[{"row":"short"}]}`
		branch := func(id, op string) string {
			return `{"stepId":"` + id + `","when":{"field":"$steps.check.row","` + op + `":null},"operationId":"create_refund","requestBody":{"amount":1}}`
		}
		fid, vid := w.flow("refund", defT(stepMk, check, branch("refused", "ne"), branch("answered", "eq")))
		activate(t, w.app, "", Refund{}, shortPayDenied(fid))
		run := w.startIn(map[string]any{"amount": 40}, fid, vid, "bob", "", "k40")
		if s := w.ends(run); s != fl.RunCompleted {
			t.Fatalf("%s: %v", s, w.steps(run))
		}
		ok, _ := w.steps(run)["check"]["outcome"].(map[string]any)["ok"].(map[string]any)
		if statusOf(w, run, "check") != fl.StepCompleted || ok["effect"] != "deny" || ok["row"] != "short" {
			t.Errorf("check: %v", w.steps(run)["check"])
		}
		if r, a := statusOf(w, run, "refused"), statusOf(w, run, "answered"); r != fl.StepSkipped || a != fl.StepCompleted {
			t.Errorf("refused %q, answered %q: %v", r, a, w.steps(run))
		}
	})
}

// TestExpectRowSaveChecks (FlowExpect.saved_no_bare): a call lists {"row": k} beside its codes, and a later step reads its code and row;
// a step that expects names no output code or row of its own. The refusals are in saveRefusals.
func TestExpectRowSaveChecks(t *testing.T) {
	t.Parallel()
	_, save := definitionApp(t)
	ok := `{` + onCreate + `"steps":[{"stepId":"a","operationId":"approve_refund_request","parameters":{"id":"$input.id"},"expect":["action_refused",{"row":"needs-two"}]},` +
		`{"stepId":"b","when":{"all":[{"field":"$steps.a.code","eq":"not_allowed"},{"field":"$steps.a.row","eq":"needs-two"}]},"delay":"1h"}]}`
	if code, body := save(ok); code != 201 {
		t.Fatalf("an expect of a row: %d %s", code, body)
	}
	for name, def := range map[string]string{
		"an output named code": `{"steps":[{"stepId":"a","operationId":"get_refund_request","parameters":{"id":"x"},"outputs":{"code":"$response.body#/status"},"expect":[{"row":"k"}]}]}`,
		"an output named row":  `{"steps":[{"stepId":"a","operationId":"get_refund_request","parameters":{"id":"x"},"outputs":{"row":"$response.body#/status"},"expect":["action_refused"]}]}`,
	} {
		code, body := save(def)
		if !strings.Contains(body, `"code":"bad_name"`) {
			t.Errorf("%s: %d %s", name, code, body)
		}
	}
}

// ---- flow_fold ----

// A flow folds with the fold of the app, as a table row does: the criteria of its trigger and the `when` of its steps judge
// `fold` of a literal with WithSearchFold, never with DefaultFold alone. The app's fold maps "đ" to "d" (DefaultFold leaves it), so "Đức" folds to
// "duc" in the app and to "đuc" by default: a refund noted "duc" starts the flow only in the app that has the fold.
func TestAFlowFoldsWithTheFoldOfTheApp(t *testing.T) {
	t.Parallel()
	own := func(s string) string { return strings.NewReplacer("đ", "d").Replace(model.DefaultFold(s)) }
	for _, custom := range []bool{false, true} {
		onPostgres(t, func(t *testing.T, mk appMaker) {
			var opts []Option
			if custom {
				opts = append(opts, WithSearchFold(own))
			}
			w := newFlowWorld(t, mk, opts...)
			def := `{"trigger":{"type":"refund.create","criteria":{"field":"$input.note","eq":{"fold":["Đức"]}}},"steps":[` +
				`{"stepId":"hold","delay":"1s","when":{"field":"$input.note","eq":{"fold":["Đức"]}}}]}`
			fid, vid := w.flow("folds", def)
			w.rows(fid)
			w.activateVersion(vid)
			w.make("/refunds", `{"amount":7,"note":"duc"}`)
			if !custom {
				w.quiet()
				if runs := w.runsOf(fid, 0); len(runs) != 0 {
					t.Fatalf("the default fold makes %v of Đức and the note is duc: %d runs, want none", model.DefaultFold("Đức"), len(runs))
				}
				return
			}
			run := w.waitRuns(fid, 1)[0]["id"].(string)
			if got := w.ends(run); got != fl.RunCompleted || w.steps(run)["hold"]["status"] != "completed" {
				t.Errorf("the run is %s, its steps %v: the `when` must fold as the criteria do", got, w.steps(run))
			}
		})
	}
}

// ---- flow_list ----

// The list step (docs/flow.md "a list"): a call of a list operation keeps the ids it lists, in the order of its sort, and the first; it reads
// through the public list as the flow's account, as an each's snapshot does, at most z0.flow.each_max records, and a drive past it never lists again.

// ListRow is a record a list step lists: a batch to filter by, a rank to sort by, a note that no step keeps.
type ListRow struct{ Schema }

func (ListRow) Fields() []Field {
	return []Field{String("batch").MaxLen(10).Filter(), Int("rank").Min(0).Sort(), String("note").MaxLen(20)}
}

func init() { rowsOf[reflect.TypeOf(ListRow{})] = "[" + allowRow + "]" }

const (
	// pickTop lists the rows of batch b, the highest rank first.
	pickTop = `{"stepId":"pick","operationId":"list_list_rows","parameters":{"batch":"b","sort":"-rank"}}`
	// gotRank reads the rank of the first, by its id.
	gotRank = `{"stepId":"got","operationId":"get_list_row","parameters":{"id":"$steps.pick.first"},"outputs":{"rank":"$response.body#/rank"}}`
	// mkRank makes a refund of that rank.
	mkRank = `{"stepId":"mk","operationId":"create_refund","requestBody":{"amount":"$steps.got.rank"}}`
)

// listWorld is a flowWorld with the list rows, where a list holds at most most records.
func listWorld(t *testing.T, mk appMaker, most string) *flowWorld {
	t.Helper()
	return worldOf(t, mk, []Interface{Refund{}, ListRow{}}, owned, withOpenFlowRules(), asAnnUnlessOwner, plugSettings(sMax), withSource(map[string]string{"z0.flow.each_max": most}))
}

// listRows makes a list row of each rank in the batch, and answers their ids.
func (w *flowWorld) listRows(batch string, ranks ...int) []string {
	w.t.Helper()
	var ids []string
	for _, r := range ranks {
		ids = append(ids, w.make("/list_rows", fmt.Sprintf(`{"batch":%q,"rank":%d,"note":"n%d"}`, batch, r, r)))
	}
	return ids
}

// TestAListStepSaves: a list step with an equality, a range and a sort is saved; a later step reads its first as an id and its ids as a set, another
// gives the first to an edge of the listed resource, and another filters by a reference and sorts by updated_at. The refusals are the rows of
// saveRefusals ("a list, ...", "the first of another, ...", "a list in an each": no list step is in an each's body).
func TestAListStepSaves(t *testing.T) {
	t.Parallel()
	_, save := definitionApp(t)
	const ok = `{` + onCreate + `"steps":[{"stepId":"l","operationId":"list_refund_requests","parameters":{"status":"approved","sort":"-created_at"}},` +
		`{"stepId":"g","when":{"all":[{"field":"$steps.l.first","ne":null},{"field":"$steps.l.ids","has":{"ref":"$input.id"}}]},"operationId":"get_refund_request","parameters":{"id":"$steps.l.first"}},` +
		`{"stepId":"p","operationId":"create_payout","requestBody":{"refund_request_id":{"ref":"$steps.l.first"},"amount":1}},` +
		`{"stepId":"m","operationId":"list_refund_requests","parameters":{"status":"$input.status","sort":"updated_at"}}]}`
	if code, body := save(ok); code != 201 {
		t.Fatalf("a list step: %d %s", code, body)
	}
}

// TestAListStepKeepsTheIdsOnlyInTheOrderOfItsSort: the row of the step keeps the ids of the batch, highest rank first, and the first, and no other
// field of a record (the rank and the note stay out); the step after reads the first's rank by its id, and the run pays it.
func TestAListStepKeepsTheIdsOnlyInTheOrderOfItsSort(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := listWorld(t, mk, "10")
		ids := w.listRows("b", 2, 9, 5)
		w.listRows("other", 99)
		in := `{"stepId":"in","when":{"field":"$steps.pick.ids","has":{"ref":"$steps.pick.first"}},"operationId":"create_refund","requestBody":{"amount":1}}`
		run := w.eachRun(defOf(pickTop, gotRank, mkRank, in), "k1")
		if got := w.ends(run); got != fl.RunCompleted {
			t.Fatalf("%s: %v", got, w.steps(run))
		}
		want := fmt.Sprintf(`{"ok":{"first":%q,"ids":[%q,%q,%q]}}`, ids[1], ids[1], ids[2], ids[0])
		if got := mustJSON(w.steps(run)["pick"]["outcome"]); got != want {
			t.Errorf("the list step kept %s, want %s", got, want)
		}
		if got := w.amounts(); !slices.Equal(got, []float64{1, 9}) {
			t.Errorf("the refunds %v, want the rank of the first, 9, and 1 of the step that reads the ids as a set", got)
		}
	})
}

// TestAListStepReadsAsTheFlow: the list is the flow's, through the read filter of the table in force: a row the flow may not list (its note is
// hidden) is not in the ids, though it sorts first, and the first is the one it may list.
func TestAListStepReadsAsTheFlow(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := listWorld(t, mk, "10")
		ids := w.listRows("b", 1, 2)
		hidden := w.make("/list_rows", `{"batch":"b","rank":3,"note":"hidden"}`)
		fid, vid := w.flow("list", defOf(pickTop))
		w.rows(fid)
		activate(t, w.app, "", ListRow{}, `[{"key":"people","when":{"field":"$request.kind","eq":"person"},"then":{"effect":"allow"}},`+
			`{"key":"flow","when":{"all":[{"field":"$actor.id","eq":"`+fid+`"},{"field":"note","ne":"hidden"}]},"then":{"effect":"allow"}}]`)
		run := w.start(fid, vid, "bob", "", "k1")
		if got := w.ends(run); got != fl.RunCompleted {
			t.Fatalf("%s: %v", got, w.steps(run))
		}
		out := mustJSON(w.steps(run)["pick"]["outcome"])
		if want := fmt.Sprintf(`{"ok":{"first":%q,"ids":[%q,%q]}}`, ids[1], ids[1], ids[0]); out != want || strings.Contains(out, hidden) {
			t.Errorf("the list step kept %s, want %s: the hidden row is not the flow's to list", out, want)
		}
	})
}

// TestAListStepOverTheBoundIsAnIncidentNeverAPrefix: a list of more records than each_max is the incident each_too_many at the step, its one row,
// and no step after it runs; a list of exactly the bound keeps every id.
func TestAListStepOverTheBoundIsAnIncidentNeverAPrefix(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := listWorld(t, mk, "2")
		w.listRows("b", 1, 2, 3)
		w.listRows("fit", 1, 2)
		run := w.eachRun(defOf(pickTop, gotRank, mkRank), "k1")
		if got := w.ends(run); got != fl.RunIncident {
			t.Fatalf("%s: %v", got, w.steps(run))
		}
		if r := w.run(run); r["incident_code"] != fl.IncidentEachTooMany || r["node"] != "pick" {
			t.Errorf("the incident is %v at %v", r["incident_code"], r["node"])
		}
		if st := w.steps(run); len(st) != 1 || codeOf(st["pick"]) != fl.IncidentEachTooMany || len(w.refunds()) != 0 {
			t.Errorf("rows %v, %d refunds: nothing runs past a list that is too long", st, len(w.refunds()))
		}
		run = w.eachRun(defOf(strings.Replace(pickTop, `"b"`, `"fit"`, 1), gotRank, mkRank), "k2")
		if got := w.ends(run); got != fl.RunCompleted || !slices.Equal(w.amounts(), []float64{2}) {
			t.Errorf("%s: %v, rows %v", got, w.amounts(), w.steps(run))
		}
		var o struct{ Ok struct{ IDs []string } }
		if out := mustJSON(w.steps(run)["pick"]["outcome"]); json.Unmarshal([]byte(out), &o) != nil || len(o.Ok.IDs) != 2 {
			t.Errorf("a list of the bound keeps %s, want its two ids", out)
		}
	})
}

// TestAListStepIsOneSnapshot (Lean FlowEach.snapshot_whole_or_incident: the list is the answer of one instant, whole):
// a list of more than one page (200), sorted by a field that a write changes between the first page and the second, keeps every id once, in the
// order the first page's instant had: the record moved past the cursor is not read again on the second page.
func TestAListStepIsOneSnapshot(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := listWorld(t, mk, "300")
		ranks := make([]int, 205)
		for i := range ranks {
			ranks[i] = i + 1
		}
		ids := w.listRows("b", ranks...)
		top := ids[len(ids)-1] // the highest rank: the first of the first page
		var moved atomic.Bool
		tap(t, func(next http.Handler, rw http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(rw, r)
			if r.Method == "GET" && r.URL.Path == "/list_rows" && r.URL.Query().Get("cursor") == "" && moved.CompareAndSwap(false, true) {
				if _, err := w.pool.Exec(t.Context(), `UPDATE list_rows SET rank = 0 WHERE id = $1`, top); err != nil { // after the cursor now
					t.Error(err)
				}
			}
		})
		run := w.eachRun(defOf(pickTop), "k1")
		if got := w.ends(run); got != fl.RunCompleted {
			t.Fatalf("%s: %v", got, w.steps(run))
		}
		var o struct{ Ok struct{ IDs []string } }
		if err := json.Unmarshal([]byte(mustJSON(w.steps(run)["pick"]["outcome"])), &o); err != nil {
			t.Fatal(err)
		}
		want := slices.Clone(ids)
		slices.Reverse(want)
		if !moved.Load() || !slices.Equal(o.Ok.IDs, want) {
			t.Errorf("moved %v: the list kept %d ids, want the %d of the first page's instant, each once, the moved one first", moved.Load(), len(o.Ok.IDs), len(want))
		}
	})
}

// TestARefusedListIsAnIncident: a list step has no expect, so a refused list is an incident at the step, its one failed row keeping the status
// and the code: a 403 is not_allowed, any other refusal read_refused; nothing after it runs.
func TestARefusedListIsAnIncident(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		var mu sync.Mutex
		status := 0
		tap(t, func(next http.Handler, rw http.ResponseWriter, r *http.Request) {
			mu.Lock()
			s := status
			mu.Unlock()
			if r.Method == "GET" && r.URL.Path == "/list_rows" {
				problem(rw, s, "refused")
				return
			}
			next.ServeHTTP(rw, r)
		})
		w := listWorld(t, mk, "10")
		w.listRows("b", 1)
		for i, c := range []struct {
			status int
			why    string
		}{{http.StatusForbidden, fl.IncidentNotAllowed}, {http.StatusNotFound, fl.IncidentReadRefused}} {
			mu.Lock()
			status = c.status
			mu.Unlock()
			run := w.eachRun(defOf(pickTop, gotRank, mkRank), fmt.Sprint("k", i))
			if got := w.ends(run); got != fl.RunIncident {
				t.Fatalf("%s: %v", got, w.steps(run))
			}
			if r := w.run(run); r["incident_code"] != c.why || r["node"] != "pick" {
				t.Errorf("a list refused %d: the incident is %v at %v, want %s", c.status, r["incident_code"], r["node"], c.why)
			}
			if st := w.steps(run); len(st) != 1 || st["pick"]["status"] != fl.StepFailed || codeOf(st["pick"]) != c.why {
				t.Errorf("a list refused %d: rows %v", c.status, st)
			}
		}
		if n := len(w.refunds()); n != 0 {
			t.Errorf("%d refunds after a refused list", n)
		}
	})
}

// TestAnEmptyListHasANullFirst: a list of no record is no refusal: the step is completed with no id and a NULL first, a `when` on the first decides
// the steps after it (the one that reads an id is skipped, the one for none runs), and the run is done.
func TestAnEmptyListHasANullFirst(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := listWorld(t, mk, "10")
		w.listRows("other", 1)
		some := `{"stepId":"some","when":{"field":"$steps.pick.first","ne":null},"operationId":"create_refund","requestBody":{"amount":1}}`
		none := `{"stepId":"none","when":{"field":"$steps.pick.first","eq":null},"operationId":"create_refund","requestBody":{"amount":7}}`
		run := w.eachRun(defOf(pickTop, some, none), "k1")
		if got := w.ends(run); got != fl.RunCompleted {
			t.Fatalf("%s: %v", got, w.steps(run))
		}
		st := w.steps(run)
		if got := mustJSON(st["pick"]["outcome"]); got != `{"ok":{"first":null,"ids":[]}}` || st["pick"]["status"] != fl.StepCompleted {
			t.Errorf("an empty list kept %v %s", st["pick"]["status"], got)
		}
		if st["some"]["status"] != fl.StepSkipped || !slices.Equal(w.amounts(), []float64{7}) {
			t.Errorf("some is %v, refunds %v: want it skipped and the refund of none", st["some"]["status"], w.amounts())
		}
	})
}

// TestAListStepIsNeverListedAgain: the step after the list is refused once (the vendor), and the run is an incident; a row made since sorts first.
// The retry goes on from the stored ids: the list is read once in all, and the refund is the rank of the first it kept, not of the new row.
func TestAListStepIsNeverListedAgain(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		var mu sync.Mutex
		lists, fail := 0, true
		tap(t, func(next http.Handler, rw http.ResponseWriter, r *http.Request) {
			mu.Lock()
			if r.Method == "GET" && r.URL.Path == "/list_rows" {
				lists++
			}
			refuse := fail && r.Method == "POST" && r.URL.Path == "/refunds"
			mu.Unlock()
			if refuse {
				problem(rw, 400, "invalid_record")
				return
			}
			next.ServeHTTP(rw, r)
		})
		w := listWorld(t, mk, "10")
		w.listRows("b", 4, 8)
		run := w.eachRun(defOf(pickTop, gotRank, mkRank), "k1")
		if got := w.ends(run); got != fl.RunIncident {
			t.Fatalf("%s: %v", got, w.steps(run))
		}
		if r := w.run(run); r["incident_code"] != "invalid_record" || r["node"] != "mk" {
			t.Fatalf("incident %v at %v", r["incident_code"], r["node"])
		}
		w.listRows("b", 50) // made after the list
		mu.Lock()
		fail = false
		mu.Unlock()
		if code, m := w.call("POST", "/flow_runs/"+run+"/retry", "", "If-Match", w.etag("/flow_runs/"+run)); code != 200 {
			t.Fatalf("retry: %d %v", code, m)
		}
		if got := w.ends(run); got != fl.RunCompleted {
			t.Fatalf("%s: %v", got, w.steps(run))
		}
		mu.Lock()
		defer mu.Unlock()
		if lists != 1 || !slices.Equal(w.amounts(), []float64{8}) || len(w.stepRows(run, "pick")) != 1 {
			t.Errorf("%d reads of the list, refunds %v, %d rows of the list step: want one read, the rank 8 it kept, one row", lists, w.amounts(), len(w.stepRows(run, "pick")))
		}
	})
}

// ---- flow_moves ----

// The moves of a run an operator makes and the run's token (docs/flow.md, "Retry and terminate"): retry, terminate, and the refusal of a send that meets a
// run that no longer runs.

// recA and recB are two records a flow of one run per record starts from.
const (
	recA = "7c9e6679-7425-40de-944b-e07fc1f90ae7"
	recB = "9f1c2d3e-4a5b-4c6d-8e7f-0a1b2c3d4e5f"
)

// move asks the move of the run as ann and answers its status.
func (w *flowWorld) move(run, name string) int {
	w.t.Helper()
	code, m := w.call("POST", "/flow_runs/"+run+"/"+name, "", "If-Match", w.etag("/flow_runs/"+run))
	if code != 200 {
		w.t.Logf("the move %s: %d %v", name, code, m)
	}
	return code
}

// stepRows are the rows of one node of the run, by try.
func (w *flowWorld) stepRows(run, node string) []map[string]any {
	w.t.Helper()
	_, page := w.call("GET", "/flow_steps?limit=100&flow_run_id="+run, "")
	items, _ := page["items"].([]any)
	var out []map[string]any
	for _, x := range items {
		if m, _ := x.(map[string]any); m["node"] == node {
			out = append(out, m)
		}
	}
	slices.SortFunc(out, func(a, b map[string]any) int { return int(a["try"].(float64)) - int(b["try"].(float64)) })
	return out
}

// effects are the refunds a step made (amount 40), which the refund waited for (amount 100) is not.
func (w *flowWorld) effects() (n int) {
	for _, r := range w.refunds() {
		if r["amount"] == float64(40) {
			n++
		}
	}
	return n
}

// refuseSends answers every POST /refunds with a refusal of the api (422, a code of its own) until the returned function is called, and notes the keys.
func refuseSends(t *testing.T, keys *[]string) (allow func()) {
	var mu sync.Mutex
	refuse := true
	tap(t, func(next http.Handler, w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || !strings.HasPrefix(r.URL.Path, "/refunds") {
			next.ServeHTTP(w, r)
			return
		}
		mu.Lock()
		*keys = append(*keys, r.Header.Get("Idempotency-Key"))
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
	return func() { mu.Lock(); refuse = false; mu.Unlock() }
}

// TestRetryTryPlusOne: the step of an incident is sent again as try 2 under the key run:step:2 (a new row, the refused one stays), and the run goes on to
// its end; the first try had no effect.
func TestRetryTryPlusOne(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		var keys []string
		allow := refuseSends(t, &keys)
		w := newFlowWorld(t, mk)
		fid, vid := w.flow("refund", defOf(mkStep))
		w.rows(fid)
		run := w.start(fid, vid, "bob", "", "k1")
		if got := w.ends(run); got != fl.RunIncident {
			t.Fatalf("%s: %v", got, w.steps(run))
		}
		allow()
		if code := w.move(run, "retry"); code != 200 {
			t.Fatalf("retry: %d", code)
		}
		eventually(t, "the run is done", func() bool { return w.run(run)["status"] == fl.RunCompleted })
		rows := w.stepRows(run, "mk")
		if len(rows) != 2 || rows[0]["try"] != float64(1) || rows[0]["status"] != fl.StepFailed || rows[1]["try"] != float64(2) || rows[1]["status"] != fl.StepCompleted {
			t.Fatalf("the rows of the step: %v", rows)
		}
		if want := []string{run + ":mk:1", run + ":mk:2"}; !slices.Equal(keys, want) {
			t.Errorf("keys %v, want %v", keys, want)
		}
		if n := w.effects(); n != 1 {
			t.Errorf("%d effects", n)
		}
		if w.run(run)["try"] != float64(2) {
			t.Errorf("the run is at try %v", w.run(run)["try"])
		}
		if w.run(run)["compensation_started"] != false { // a retry of an incident that never compensated goes forward and leaves the mark alone
			t.Errorf("the mark is %v", w.run(run)["compensation_started"])
		}
	})
}

// TestRetryOfAnUnknownStepRefused: a step whose send landed and whose answer never came, past its key window, is `outcome_unknown`. A retry would make a
// new try under a new key with no read that can find the effect, and pay twice: it is refused, and the effect is made once.
func TestRetryOfAnUnknownStepRefused(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		tuneOf(t).FlowPoll.Set(40 * time.Millisecond)
		tuneOf(t).FlowKeyWindow.Set(300 * time.Millisecond)
		t.Cleanup(func() { tuneOf(t).FlowPoll.Set(0); tuneOf(t).FlowKeyWindow.Set(0) })
		var mu sync.Mutex
		first := true
		tap(t, func(next http.Handler, w http.ResponseWriter, r *http.Request) {
			if r.Method != "POST" || r.URL.Path != "/refunds" {
				next.ServeHTTP(w, r)
				return
			}
			mu.Lock()
			lands := first
			first = false
			mu.Unlock()
			if lands {
				next.ServeHTTP(httptest.NewRecorder(), r) // the first send lands and its answer is lost; the later ones never arrive
			}
			w.WriteHeader(http.StatusServiceUnavailable)
		})
		w := newFlowWorld(t, mk)
		fid, vid := w.flow("refund", defOf(mkStep))
		w.rows(fid)
		run := w.start(fid, vid, "bob", "", "k1")
		w.until(run, fl.RunIncident)
		if rows := w.stepRows(run, "mk"); len(rows) != 1 || rows[0]["status"] != fl.StepFailed || !strings.Contains(mustJSON(rows[0]["outcome"]), fl.IncidentOutcomeUnknown) {
			t.Fatalf("the step is not unknown: %v", rows)
		}
		code, m := w.call("POST", "/flow_runs/"+run+"/retry", "", "If-Match", w.etag("/flow_runs/"+run))
		if code != 422 || !strings.Contains(mustJSON(m), fl.IncidentOutcomeUnknown) {
			t.Errorf("retry: %d %v", code, m)
		}
		time.Sleep(300 * time.Millisecond)
		if r := w.run(run); r["status"] != fl.RunIncident || r["try"] != float64(1) || len(w.stepRows(run, "mk")) != 1 || w.effects() != 1 {
			t.Errorf("the run is %v at try %v, %d rows of the step, %d effects", r["status"], r["try"], len(w.stepRows(run, "mk")), w.effects())
		}
	})
}

// TestRetryReadsBeforeTheNewTry: a retry reads the record the step acts on again before it makes the new try: the version the new row keeps is the
// one the record has now, so a call that needs If-Match is not sent with the version of the first try.
func TestRetryReadsBeforeTheNewTry(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		var keys []string
		allow := refuseSends(t, &keys)
		w := newFlowWorld(t, mk)
		target := w.make("/refunds", `{"amount":40}`)
		fid, vid := w.flow("refund", defOf(payStep(target)))
		w.rows(fid)
		run := w.start(fid, vid, "bob", "", "k1")
		if got := w.ends(run); got != fl.RunIncident {
			t.Fatalf("%s: %v", got, w.steps(run))
		}
		_, h, _ := hdo(t, "GET", w.base+"/refunds/"+target, "")
		if code, _, b := hdo(t, "PATCH", w.base+"/refunds/"+target, `{"note":"seen"}`, "If-Match", h.Get("ETag"), "Content-Type", "application/merge-patch+json"); code != 200 {
			t.Fatalf("PATCH: %d %s", code, b)
		}
		allow()
		if code := w.move(run, "retry"); code != 200 {
			t.Fatalf("retry: %d", code)
		}
		eventually(t, "the run is done", func() bool { return w.run(run)["status"] == fl.RunCompleted })
		rows := w.stepRows(run, "pay")
		if len(rows) != 2 || rows[0]["if_match"] == rows[1]["if_match"] {
			t.Fatalf("the rows keep the version of the record they read: %v", rows)
		}
		if _, m := w.call("GET", "/refunds/"+target, ""); m["status"] != "paid" {
			t.Errorf("the refund is %v", m["status"])
		}
	})
}

// TestRetryTimedOutWait: the retry of a wait that timed out registers a new wait, try 2, with a fresh deadline; the run then goes on when the record
// is paid. The first wait stays as it ended.
func TestRetryTimedOutWait(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		quickPoll(t)
		w := newFlowWorld(t, mk)
		rec := w.refund(`{"amount":100}`)
		_, run := w.waitOn(waitDef(paidUntil, "1s"), rec)
		if got := w.ends(run); got != fl.RunIncident {
			t.Fatalf("%s: %v %v", got, w.steps(run), w.waits(run))
		}
		first := w.waits(run)[0]
		if code := w.move(run, "retry"); code != 200 {
			t.Fatalf("retry: %d", code)
		}
		eventually(t, "a second wait", func() bool { return len(w.waits(run)) == 2 })
		w.pay(rec)
		eventually(t, "the run is done", func() bool { return w.run(run)["status"] == fl.RunCompleted })
		ws := w.waits(run)
		slices.SortFunc(ws, func(a, b map[string]any) int { return int(a["try"].(float64)) - int(b["try"].(float64)) })
		if len(ws) != 2 || ws[0]["status"] != fl.WaitTimedOut || ws[1]["status"] != fl.WaitMatched || ws[1]["try"] != float64(2) {
			t.Fatalf("the waits: %v", ws)
		}
		d1, _ := time.Parse(time.RFC3339Nano, first["deadline"].(string))
		d2, _ := time.Parse(time.RFC3339Nano, ws[1]["deadline"].(string))
		if !d2.After(d1) {
			t.Errorf("the new deadline %v is not after the old %v", d2, d1)
		}
		if rows := w.stepRows(run, "approval"); len(rows) != 2 || rows[0]["status"] != fl.StepFailed || rows[1]["status"] != fl.StepCompleted {
			t.Errorf("the rows of the wait step: %v", rows)
		}
		if n := w.effects(); n != 1 {
			t.Errorf("%d effects", n)
		}
	})
}

// TestTerminateWhileWaiting: terminate of a run that waits ends it and cancels its wait in the same write; a later approval wakes nothing and
// no step is made.
func TestTerminateWhileWaiting(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		quickPoll(t)
		w := newFlowWorld(t, mk)
		rec := w.refund(`{"amount":100}`)
		_, run := w.waitOn(waitDef(paidUntil, "1h"), rec)
		eventually(t, "the run waits", func() bool { return w.waitStatus(run) == fl.WaitWaiting })
		if code := w.move(run, "terminate"); code != 200 {
			t.Fatalf("terminate: %d", code)
		}
		if got, ws := w.run(run)["status"], w.waitStatus(run); got != fl.RunTerminated || ws != fl.WaitCancelled {
			t.Fatalf("the run is %v, its wait %v", got, ws)
		}
		w.pay(rec)
		time.Sleep(600 * time.Millisecond) // several polls
		if got, ws := w.run(run)["status"], w.waitStatus(run); got != fl.RunTerminated || ws != fl.WaitCancelled || len(w.steps(run)) != 0 || w.effects() != 0 {
			t.Errorf("a later approval changed the run %v, its wait %v, steps %v, effects %d", got, ws, w.steps(run), w.effects())
		}
	})
}

// TestTerminateWindows: a terminate that commits between the settle of a wait and the send makes no effect, wherever it falls: before the settle,
// between the settle and the row of the step, between the row and the send; after the send the effect is there, once. The effects are counted by
// what the step made; the send that meets the stopped run is refused and its step stays unknown.
func TestTerminateWindows(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		at    string
		want  int
		check func(t *testing.T, w *flowWorld, run string)
	}{
		{"before the settle", 0, nil},
		{"between the settle and the step row", 0, func(t *testing.T, w *flowWorld, run string) {
			if rows := w.stepRows(run, "mk"); len(rows) != 0 {
				t.Errorf("a step row was made for a stopped run: %v", rows)
			}
		}},
		{"between the step row and the send", 0, func(t *testing.T, w *flowWorld, run string) {
			if rows := w.stepRows(run, "mk"); len(rows) != 1 || rows[0]["status"] != fl.StepActive || rows[0]["outcome"] != nil {
				t.Errorf("the step stays unknown: %v", rows)
			}
		}},
		{"after the send", 1, nil},
	} {
		t.Run(c.at, func(t *testing.T) {
			onPostgres(t, func(t *testing.T, mk appMaker) {
				quickPoll(t)
				var mu sync.Mutex
				var run string
				var world *flowWorld
				var fired bool
				once := func() bool { mu.Lock(); defer mu.Unlock(); f := fired; fired = true; return !f }
				stop := func() {
					mu.Lock()
					id, w := run, world
					mu.Unlock()
					if code := w.move(id, "terminate"); code != 200 {
						t.Errorf("terminate: %d", code)
					}
				}
				tap(t, func(next http.Handler, wr http.ResponseWriter, r *http.Request) {
					body, _ := io.ReadAll(r.Body)
					r.Body = io.NopCloser(bytes.NewReader(body))
					switch {
					case c.at == "between the settle and the step row" && r.Method == "POST" && r.URL.Path == "/flow_steps" && bytes.Contains(body, []byte(`"mk"`)) && once():
						stop()
					case c.at == "between the step row and the send" && r.Method == "POST" && r.URL.Path == "/refunds" && once():
						stop()
					case c.at == "after the send" && r.Method == "POST" && r.URL.Path == "/refunds" && once():
						next.ServeHTTP(wr, r)
						stop()
						return
					}
					next.ServeHTTP(wr, r)
				})
				w := newFlowWorld(t, mk)
				rec := w.refund(`{"amount":100}`)
				_, id := w.waitOn(waitDef(paidUntil, "1h"), rec)
				mu.Lock()
				run, world = id, w
				mu.Unlock()
				eventually(t, "the run waits", func() bool { return w.waitStatus(id) == fl.WaitWaiting })
				if c.at == "before the settle" {
					stop()
				}
				w.pay(rec)
				eventually(t, "the run is stopped", func() bool { return w.run(id)["status"] == fl.RunTerminated })
				time.Sleep(600 * time.Millisecond)
				if got := w.run(id)["status"]; got != fl.RunTerminated {
					t.Errorf("the run is %v", got)
				}
				if n := w.effects(); n != c.want {
					t.Errorf("%d effects, want %d", n, c.want)
				}
				if c.check != nil {
					c.check(t, w, id)
				}
			})
		})
	}
}

// runCtx is the context of a call of the run: its flow's account, the claims of its token, the guard of its run and of the step row the call is of:
// the row of the node there is, or one made here active at try 1, as the driver makes it before it sends (none when the run is not there).
func runCtx(w *flowWorld, flow, run, key, node string) context.Context {
	rowNode := node
	if key == fl.KeyKindUndo {
		rowNode = fl.UndoPrefix + node
	}
	var row string
	ctx := w.t.Context()
	if err := w.pool.QueryRow(ctx, `SELECT id::text FROM flow_steps WHERE flow_run_id = $1 AND node = $2 ORDER BY try DESC LIMIT 1`, run, rowNode).Scan(&row); err != nil {
		_ = w.pool.QueryRow(ctx, `INSERT INTO flow_steps (id, version, created_at, updated_at, node, try, status, flow_run_id, decided_at)
			SELECT gen_random_uuid(), 1, now(), now(), $2, 1, 'active', id, now() FROM flow_runs WHERE id = $1 RETURNING id::text`, run, rowNode).Scan(&row)
	}
	_, auth := runCall(map[string]any{"id": run, "flow_id": flow, "started_by": "bob"}, key, node, row)
	return WithAuthority(w.app.carry(ctx), auth)
}

// TestRunTokenMissingRunRefused: the token of a run that is not there takes no effect: the write is refused (422 hook_refused, the fault run_not_running) and nothing is made.
func TestRunTokenMissingRunRefused(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		w.rows("flowx")
		code, _, b := apiReq(runCtx(w, "flowx", model.NewID(), "forward", "mk"), w.app.engineAPI, "POST", "/refunds", `{"amount":41}`, "Idempotency-Key", "k")
		if code != 422 || !strings.Contains(b, `"code":"run_not_running"`) || len(w.refunds()) != 0 {
			t.Fatalf("%d %s, refunds %v", code, b, w.refunds())
		}
	})
}

// RunProbe is the resource of TestVerifierRunClaimsDropped: it has no rows of its own (rowsOf), so each case seeds its table.
type RunProbe struct{ Schema }

func (RunProbe) Fields() []Field { return []Field{Int("amount").Optional()} }

// TestVerifierRunClaimsDropped: a token a verifier accepts that says it is a run's (token_kind run, the run_id of no run, a key and a node) is no run:
// admission drops those claims and keeps the others, and leaves the verifier's map alone. A row on $request.token eq run does not match it (403),
// and the write is judged as any token's, with no run asked (201 under an allow-all table, never 422 run_not_running).
func TestVerifierRunClaimsDropped(t *testing.T) {
	t.Parallel()
	given := map[string]any{"token_kind": "run", "run_id": model.NewID(), "key": "forward", "node": "mk", "trigger_key": "e:v", "sub": "s"}
	v := func(context.Context, string) (Principal, error) {
		return Principal{Actor: "flowx", Kind: KindService, Audience: restAud, Claims: given}, nil
	}
	p, status := authConfig{verify: v}.admit(t.Context(), "tok", authRes)
	if status != 0 || len(p.Claims) != 1 || p.Claims["sub"] != "s" || len(given) != 6 {
		t.Errorf("admitted %d with the claims %v; the verifier's map is now %v", status, p.Claims, given)
	}
	access := func(context.Context, string) (Principal, error) {
		return Principal{Actor: "ann", Audience: restAud, Claims: map[string]any{"token_kind": "access"}}, nil
	}
	if p, _ := (authConfig{verify: access}).admit(t.Context(), "tok", authRes); p.Claims["token_kind"] != "access" {
		t.Errorf("another token kind is dropped: %v", p.Claims)
	}
	for _, c := range []struct {
		rows string
		want int
	}{
		{`[{"key":"run","when":{"field":"$request.token","eq":"run"},"then":{"effect":"allow"}}]`, 403},
		{"[" + allowRow + "]", 201},
	} {
		f := newAuth(t, v, []Interface{RunProbe{}}, seedTables(table{RunProbe{}, c.rows})...)
		req := httptest.NewRequest("POST", "/run_probes", strings.NewReader(`{"amount":1}`))
		req.Host = "localhost"
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", "k")
		req.Header.Set("Authorization", "Bearer tok")
		w := httptest.NewRecorder()
		f.app.ServeHTTP(w, req)
		if w.Code != c.want {
			t.Errorf("rows %s: %d %s, want %d", c.rows, w.Code, w.Body, c.want)
		}
	}
}

// TestRefusalNotStored: the refusal of a send that meets a stopped run is not kept as the answer of its Idempotency-Key: the same key sent under the
// token of a run that runs is applied, not answered with the refusal again.
func TestRefusalNotStored(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		fid, vid := w.flow("hold", defOf(`{"stepId":"hold","delay":"1h"}`))
		w.rows(fid)
		stopped, live := w.start(fid, vid, "bob", recA, "k1"), w.start(fid, vid, "bob", recB, "k2")
		if code := w.move(stopped, "terminate"); code != 200 {
			t.Fatalf("terminate: %d", code)
		}
		send := func(run string) (int, string) {
			code, _, b := apiReq(runCtx(w, fid, run, "forward", "mk"), w.app.engineAPI, "POST", "/refunds", `{"amount":40}`, "Idempotency-Key", "same-key")
			return code, b
		}
		if code, b := send(stopped); code != 422 || !strings.Contains(b, "run_not_running") {
			t.Fatalf("the stopped run: %d %s", code, b)
		}
		if code, b := send(live); code != 201 || w.effects() != 1 {
			t.Fatalf("the same key under a run that runs: %d %s, %d effects", code, b, w.effects())
		}
	})
}

// TestStoredAnswerIsReplayedForAStoppedRun: an answer kept under an Idempotency-Key is replayed before the token is checked: the run that sent it was
// terminated, and the same key under its token answers 201 again, with the same body, and makes no second effect.
func TestStoredAnswerIsReplayedForAStoppedRun(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		fid, vid := w.flow("hold", defOf(`{"stepId":"hold","delay":"1h"}`))
		w.rows(fid)
		run := w.start(fid, vid, "bob", recA, "k1")
		send := func() (int, string) {
			code, _, b := apiReq(runCtx(w, fid, run, "forward", "mk"), w.app.engineAPI, "POST", "/refunds", `{"amount":40}`, "Idempotency-Key", "K")
			return code, b
		}
		first, body := send()
		if first != 201 || w.effects() != 1 {
			t.Fatalf("the send of a run that runs: %d %s, %d effects", first, body, w.effects())
		}
		if code := w.move(run, "terminate"); code != 200 {
			t.Fatalf("terminate: %d", code)
		}
		if code, again := send(); code != 201 || again != body || w.effects() != 1 {
			t.Errorf("the key of a stopped run: %d %s, %d effects, want 201 with the same body and one effect", code, again, w.effects())
		}
	})
}

// TestPanicOneRunNotOthers: the driver that panics for one run makes that run an incident and goes on with the others.
func TestPanicOneRunNotOthers(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		var mu sync.Mutex
		first := true
		tap(t, func(next http.Handler, w http.ResponseWriter, r *http.Request) {
			if r.Method == "POST" && r.URL.Path == "/refunds" {
				mu.Lock()
				boom := first
				first = false
				mu.Unlock()
				if boom {
					panic("boom")
				}
			}
			next.ServeHTTP(w, r)
		})
		w := newFlowWorld(t, mk)
		fid, vid := w.flow("refund", defOf(mkStep))
		w.rows(fid)
		a, b := w.start(fid, vid, "bob", recA, "k1"), w.start(fid, vid, "bob", recB, "k2")
		got := []string{w.ends(a), w.ends(b)}
		slices.Sort(got)
		if !slices.Equal(got, []string{fl.RunCompleted, fl.RunIncident}) || w.effects() != 1 {
			t.Fatalf("the runs ended %v, %d effects", got, w.effects())
		}
	})
}

// TestAStepsCallCarriesTheRunsTokenKind: the call of a step is made under token_kind run (As would drop it): the api sees it in the Principal
// of the call, and the run's key and node with it, which is what lets the write that takes effect ask its run (TestTerminateWindows).
func TestAStepsCallCarriesTheRunsTokenKind(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		var mu sync.Mutex
		var got map[string]any
		tap(t, func(next http.Handler, wr http.ResponseWriter, r *http.Request) {
			if auth, ok := r.Context().Value(authorityKey{}).(Authority); ok && r.Method == "POST" && r.URL.Path == "/refunds" {
				if actx, ok := auth.ctx(r.Context()); ok { // the authority the api applies, applied here to see the Principal it gives
					p, _ := PrincipalFrom(actx)
					mu.Lock()
					got = p.Claims
					mu.Unlock()
				}
			}
			next.ServeHTTP(wr, r)
		})
		w := newFlowWorld(t, mk)
		fid, vid := w.flow("refund", defOf(mkStep))
		w.rows(fid)
		run := w.start(fid, vid, "bob", "", "k1")
		w.until(run, fl.RunCompleted)
		mu.Lock()
		defer mu.Unlock()
		if got["token_kind"] != "run" || got["run_id"] != run || got["node"] != "mk" {
			t.Errorf("the claims of the call: %v", got)
		}
	})
}

// TestARunCallOfAChainThatIsNoTextHasNoAuthority: the authority of a run's call is the run's account as As would build it, so a chain that is no
// text (a starter that is not UTF-8) makes no context, and a run of a valid chain does.
func TestARunCallOfAChainThatIsNoTextHasNoAuthority(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		by string
		ok bool
	}{{"bob", true}, {"\xff", false}} {
		_, auth := runCall(map[string]any{"id": "r", "flow_id": "f", "started_by": c.by}, fl.KeyKindForward, "mk", "")
		if _, ok := auth.ctx(t.Context()); ok != c.ok {
			t.Errorf("started by %q: the authority answers %v, want %v", c.by, ok, c.ok)
		}
	}
}

// ---- flow_names ----

// TestAnOldNameOfTheFlowEngineIsRefused: a name the flow engine no longer has (CHANGELOG, v0.5.0, Breaking) is a fault that names it, in the rows of a
// table, in a filter of a list and in the body of an action: never a row or a filter that matches nothing. The new name beside it is taken.
func TestAnOldNameOfTheFlowEngineIsRefused(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newAuthWorld(t, mk)
		row := func(when string) string { return `[{"key":"r","when":` + when + `,"then":{"effect":"allow"}}]` }
		for _, c := range []struct{ resource, old, now string }{
			{"flow_run", `{"field":"why","eq":"driver"}`, `{"field":"incident_code","eq":"driver"}`},
			{"flow_run", `{"field":"undoing","eq":true}`, `{"field":"compensation_started","eq":true}`},
			{"flow_run", `{"field":"one_per_record","eq":true}`, `{"field":"one_run_per_record","eq":true}`},
			{"flow_run", `{"field":"status","eq":"done"}`, `{"field":"status","eq":"completed"}`},
			{"flow_run", `{"field":"status","in":["running","done"]}`, `{"field":"status","in":["running","completed"]}`},
			{"flow_wait", `{"field":"target_id","eq":"x"}`, `{"field":"record_id","eq":"x"}`},
			{"flow_wait", `{"field":"woken_by","ne":null}`, `{"field":"wake_event_id","ne":null}`},
			{"flow_wait", `{"field":"status","eq":"timeout"}`, `{"field":"status","eq":"timed_out"}`},
		} {
			if code, b := w.saveRows(c.resource, row(c.old)); code != 422 || !strings.Contains(b, "/rows/0/when") {
				t.Errorf("a row of %s with %s: %d %s", c.resource, c.old, code, b)
			}
			if code, b := w.saveRows(c.resource, row(c.now)); code != 201 {
				t.Errorf("a row of %s with %s: %d %s", c.resource, c.now, code, b)
			}
		}
		// in the where of what a table counts too: a deny row on the count would never fire
		for _, c := range []struct{ resource, old, now string }{{"flow_run", "done", "completed"}, {"flow_wait", "timeout", "timed_out"}} {
			save := func(status string) (int, string) {
				table := tableOf(`[{"key":"r","when":{"field":"$input.n","gt":0},"then":{"effect":"deny"}}]`)
				table["inputs"] = json.RawMessage(`[{"name":"n","value":{"count":{"resource":"` + c.resource + `","where":{"field":"status","eq":"` + status + `"}}}}]`)
				return w.saveTable("flow_run", table)
			}
			if code, b := save(c.old); code != 422 || !strings.Contains(b, `"field":"/table/inputs/0/value/count/where/eq"`) || !strings.Contains(b, `"code":"bad_value"`) {
				t.Errorf("a count of %s with status %s: %d %s", c.resource, c.old, code, b)
			}
			if code, b := save(c.now); code != 201 {
				t.Errorf("a count of %s with status %s: %d %s", c.resource, c.now, code, b)
			}
		}
		for old, now := range map[string]string{
			"/flow_runs?status=done":        "/flow_runs?status=completed",
			"/flow_waits?status=timeout":    "/flow_waits?status=timed_out",
			"/flow_waits?target_id=" + recA: "/flow_waits?record_id=" + recA,
		} {
			if code, _, b := w.as("ann", "GET", old, ""); code != 400 {
				t.Errorf("GET %s: %d %s", old, code, b)
			}
			if code, _, b := w.as("ann", "GET", now, ""); code != 200 {
				t.Errorf("GET %s: %d %s", now, code, b)
			}
		}
		fid, vid := w.flow("hold", defOf(`{"stepId":"hold","delay":"1h"}`))
		run := w.start(fid, vid, "bob", "", "k1")
		body := `{"status":"incident","why":"driver"}`
		if code, _, b := apiReq(w.app.carry(t.Context()), w.app.engineAPI, "PATCH", "/flow_runs/"+run, body, "If-Match", w.etag("/flow_runs/"+run), "Content-Type", "application/merge-patch+json"); code != 400 || !strings.Contains(b, `"/why"`) {
			t.Errorf("the engine's own patch with %s: %d %s", body, code, b)
		}
		if code, _, b := w.as("ann", "POST", "/flow_runs/"+run+"/settle", `{"settled":{"node":"hold","landed":false}}`, "If-Match", w.etag("/flow_runs/"+run)); code != 400 || !strings.Contains(b, `"/settled"`) {
			t.Errorf("a settle with the body of before: %d %s", code, b)
		}
	})
}

// ---- flow_pointer ----

// The version in force of a flow is the pointer of the flow (active_version_id), written by its activate action alone. The flow engine reads
// that pointer in each of its four places: a manual start, a write that triggers a flow, the row of a schedule and the create of a due instant's run.

// point puts the version in force: the activate action of the flow, with the ETag the flow has now.
func (w *flowWorld) point(fid, vid string) {
	w.t.Helper()
	_, h, _ := hdo(w.t, "GET", w.base+"/flows/"+fid, "")
	if code, _, b := hdo(w.t, "POST", w.base+"/flows/"+fid+"/activate", `{"active_version_id":"`+vid+`"}`, "If-Match", h.Get("ETag")); code != 200 {
		w.t.Fatalf("activate %s of %s: %d %s", vid, fid, code, b)
	}
}

// stampOf is the activated_at of the flow: the instant of its latest activation, which is the At of the row that activation left.
func (w *flowWorld) stampOf(fid string) time.Time {
	w.t.Helper()
	_, f := w.call("GET", "/flows/"+fid, "")
	at, err := time.Parse(time.RFC3339Nano, driver.Str(f, fl.FieldActivatedAt))
	if err != nil {
		w.t.Fatalf("the flow %s has no activated_at: %v", fid, f)
	}
	return at
}

// deliverRow is the delivery of the row the activation made at `at` left for the version vid of the flow, as a runner makes it.
func (w *flowWorld) deliverRow(fid, vid string, at time.Time) error {
	w.t.Helper()
	r := &driver.Runner{Engine: w.app.flow, Ctx: w.app.carry(w.t.Context()), API: w.app.engineAPI}
	return r.Fire(Event{RecordID: fid, At: at}, vid)
}

// versionsOf are the versions of the runs of the flow, by record.
func versionsOf(runs []map[string]any) map[string]string {
	out := map[string]string{}
	for _, r := range runs {
		out[driver.Str(r, "record_id")] = driver.Str(r, "flow_version_id")
	}
	return out
}

// TestATriggerFlowRunsTheVersionInForce: a write that matches the trigger of the version in force makes its run, and after an activation changes
// the pointer the next write makes the run of the new version and never of the old one; the rollback (the old version put in force again) is the
// same, and no write makes a run of two versions of one flow.
func TestATriggerFlowRunsTheVersionInForce(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		fid := w.make("/flows", `{"name":"created","one_run_per_record":false}`) // a record may have several runs, so two versions firing would show
		v1 := w.make("/flow_versions", `{"flow_id":"`+fid+`","definition":`+trigDef(`{"type":"refund.create"}`, "1h")+`}`)
		v2 := w.make("/flow_versions", `{"flow_id":"`+fid+`","definition":`+trigDef(`{"type":"refund.create"}`, "2h")+`}`)
		w.rows(fid)
		w.point(fid, v1)
		r1 := w.make("/refunds", `{"amount":1}`)
		w.waitRuns(fid, 1)
		_, h, _ := hdo(t, "GET", w.base+"/flows/"+fid, "")
		code, _, b := hdo(t, "POST", w.base+"/flows/"+fid+"/activate", `{"active_version_id":"`+v1+`"}`, "If-Match", h.Get("ETag"))
		mustHave(t, "an activate of the version in force", code, b, 422, `"code":"already_active"`)
		w.point(fid, v2) // v1 is no longer in force
		r2 := w.make("/refunds", `{"amount":2}`)
		w.waitRuns(fid, 2)
		w.point(fid, v1) // the rollback
		r3 := w.make("/refunds", `{"amount":3}`)
		w.waitRuns(fid, 3)
		w.quiet()
		runs := w.runsOf(fid, 0)
		if got := versionsOf(runs); len(runs) != 3 || got[r1] != v1 || got[r2] != v2 || got[r3] != v1 {
			t.Errorf("the runs %v: want %s of version %s, %s of %s, %s of %s", got, r1, v1, r2, v2, r3, v1)
		}
	})
}

// TestAVersionNotInForceMakesNoRun: a version that is no longer in force, and one that never was, makes no run, though its trigger is the very one of
// the write; a flow none of whose versions is in force makes none; the control is the same write after the activation.
func TestAVersionNotInForceMakesNoRun(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		fid := w.make("/flows", `{"name":"retired","one_run_per_record":false}`)
		v1 := w.make("/flow_versions", `{"flow_id":"`+fid+`","definition":`+trigDef(`{"type":"refund.patch"}`, "1h")+`}`)  // in force first, then replaced
		v2 := w.make("/flow_versions", `{"flow_id":"`+fid+`","definition":`+trigDef(`{"type":"refund.create"}`, "1h")+`}`) // never in force until the control
		draft := w.make("/flows", `{"name":"draft","one_run_per_record":false}`)                                           // no version in force at all
		w.make("/flow_versions", `{"flow_id":"`+draft+`","definition":`+trigDef(`{"type":"refund.create"}`, "1h")+`}`)
		activate(t, w.app, "", Refund{}, `[{"key":"people","when":{"field":"$request.kind","eq":"person"},"then":{"effect":"allow"}},`+
			`{"key":"flows","when":{"field":"$actor.id","in":["`+fid+`","`+draft+`"]},"then":{"effect":"allow"}}]`)
		w.point(fid, v1)
		rec := w.make("/refunds", `{"amount":1}`) // refund.create: only v2 (not in force) has it
		w.edit("PATCH", rec, `{"amount":2}`)      // refund.patch: v1 is in force, so it runs
		w.waitRuns(fid, 1)
		w.point(fid, v2) // v1 is retired
		w.edit("PATCH", rec, `{"amount":3}`)
		w.quiet()
		if runs := w.runsOf(fid, 0); len(runs) != 1 || runs[0]["flow_version_id"] != v1 {
			t.Fatalf("runs %v: want one, of v1, for the patch it was in force for", runs)
		}
		if runs := w.runsOf(draft, 0); len(runs) != 0 {
			t.Errorf("a flow with no version in force made runs: %v", runs)
		}
		w.make("/refunds", `{"amount":4}`) // the control: v2 is in force now
		w.waitRuns(fid, 2)
		w.quiet()
		if runs := w.runsOf(fid, 0); len(runs) != 2 || len(w.runsOf(draft, 0)) != 0 {
			t.Errorf("after the activation of v2: %v", runs)
		}
	})
}

// TestAManualStartNamesTheVersionInForce: a person starts a run of the version in force, by its id or by the flow's; another version of the flow,
// a draft or one that was replaced, is refused as not_active (a fault of the Hook, so 422 with the code, never a run).
func TestAManualStartNamesTheVersionInForce(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		fid, v1 := w.flow("manual", defOf(delayed))
		v2 := w.make("/flow_versions", `{"flow_id":"`+fid+`","definition":`+defOf(delayed)+`}`)
		w.rows(fid)
		w.point(fid, v1)
		refused := func(body string) {
			t.Helper()
			if code, m := w.call("POST", "/flow_runs", body); code != 422 || !strings.Contains(toJSON(m["errors"]), "not_active") {
				t.Errorf("start %s: %d %v, want 422 not_active", body, code, m)
			}
		}
		refused(`{"flow_version_id":"` + v2 + `"}`) // a draft
		code, m := w.call("POST", "/flow_runs", `{"flow_version_id":"`+v1+`"}`)
		if code != 201 || m["flow_version_id"] != v1 {
			t.Fatalf("start of the version in force: %d %v", code, m)
		}
		w.point(fid, v2)
		refused(`{"flow_version_id":"` + v1 + `"}`) // replaced
		// v1 is not in force, but the live run it made names it: it is not deleted (409 referenced) until the run ends
		_, h, _ := hdo(t, "GET", w.base+"/flow_versions/"+v1, "")
		if code, _, b := hdo(t, "DELETE", w.base+"/flow_versions/"+v1, "", "If-Match", h.Get("ETag")); code != 409 || !strings.Contains(b, "referenced") {
			t.Errorf("delete of a version a live run names: %d %.200s, want 409 referenced", code, b)
		}
		code, m = w.call("POST", "/flow_runs", `{"flow_id":"`+fid+`"}`)
		if code != 201 || m["flow_version_id"] != v2 {
			t.Fatalf("start of the flow: %d %v, want a run of %s", code, m, v2)
		}
	})
}

// scheduleRows counts the rows of the outbox that the activations of the version left for its schedule (handler z0_flow, tag schedule:<vid>).
func (w *flowWorld) scheduleRows(vid string) (n int) {
	w.t.Helper()
	if err := w.pool.QueryRow(w.t.Context(), `SELECT count(*) FROM z0_outbox WHERE handler = $1 AND $2 = ANY(tags)`, fl.HandlerName, driver.ScheduleTag+":"+vid).Scan(&n); err != nil {
		w.t.Fatal(err)
	}
	return n
}

// driverRuns lets the runner of the app deliver the rows of the version's schedule under the engine's clock, and waits until the flow has n runs: a
// row that was delivered under the earlier clock waits for the next real hour, so each pass makes the pending ones due now. It never calls fire.
func (w *flowWorld) driverRuns(fid, vid string, n int) (runs []map[string]any) {
	w.t.Helper()
	eventually(w.t, "the runner makes the run of the schedule row", func() bool {
		_, err := w.pool.Exec(w.t.Context(), `UPDATE z0_outbox SET due_at = now() WHERE handler = $1 AND status = 'pending' AND due_at > now() AND $2 = ANY(tags)`, fl.HandlerName, driver.ScheduleTag+":"+vid)
		runs = w.runsOf(fid, 0)
		return err == nil && len(runs) >= n
	})
	return runs
}

// TestAScheduledFlowRunsTheVersionInForce: the activation that changes the pointer leaves the row of the new version's schedule, which the runner
// delivers and which makes the run of the last due instant of the new version; the row of the version it replaced ends and makes none, and so does
// the older row of a version put in force again; the create of the run of a due instant refuses a version not in force and an instant before the
// start of the flow's schedule. The versions differ in their schedule (v1 every hour, v2 every two).
func TestAScheduledFlowRunsTheVersionInForce(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		w.setNow(time.Now().Add(-time.Hour)) // the rows the first activation leaves deliver at once and make no run
		fid, v1 := w.flow("nightly", hourly)
		v2 := w.make("/flow_versions", `{"flow_id":"`+fid+`","definition":`+strings.Replace(hourly, `"every":"1h"`, `"every":"2h"`, 1)+`}`)
		w.rows(fid)
		w.point(fid, v1)
		act1 := w.stampOf(fid)
		w.quiet()

		// The pointer moves BEFORE the clock: the row v1 left waits for its next due instant on the real clock, so an hour boundary may fall due
		// between the two steps, and a v1 row delivered under the advanced clock while v1 is in force makes a (correct) run of v1. Moved first, v2
		// is in force whenever that row is delivered and it ends. The activation of v2 left its own row (tagged by Match); the runner delivers it
		// under the new clock, and its first delivery under the old clock made no run.
		w.point(fid, v2)
		if n := w.scheduleRows(v2); n != 1 {
			t.Fatalf("the activation of v2 left %d schedule rows, want 1", n)
		}
		act2 := w.stampOf(fid)
		w.setNow(time.Now().Add(3*time.Hour + time.Minute)) // one or two due instants of v2 are past: its row makes the run of the last
		if runs := w.driverRuns(fid, v2, 1); runs[0]["flow_version_id"] != v2 {
			t.Fatalf("the run of the new version: %v", runs)
		}
		w.quiet()
		if err := w.deliverRow(fid, v1, act1); err != nil { // the row of the replaced version, delivered late
			t.Errorf("the row of the replaced version answered %v, want it done", err)
		}
		create := func(vid string, due time.Time) (int, string) {
			code, _, b := apiReq(w.app.carry(t.Context()), w.app.engineAPI, "POST", "/flow_runs", `{"flow_id":"`+fid+`","flow_version_id":"`+vid+`","trigger_key":"`+scheduleKey(fid, due)+`"}`)
			return code, b
		}
		later := hourAfter(time.Now().Add(9 * time.Hour))
		if code, b := create(v1, later); code != 422 || !strings.Contains(b, "not_active") {
			t.Errorf("the due instant of a version not in force: %d %s, want 422 not_active", code, b)
		}
		if code, b := create(v2, hourAfter(act2).Add(-2*time.Hour)); code != 422 || !strings.Contains(b, "before_start") { // the start of the schedule is act1's, kept by the handover
			t.Errorf("a due instant before the start of the schedule: %d %s, want 422 before_start", code, b)
		}
		if got := w.keys(fid); len(got) != 1 {
			t.Fatalf("runs %v after the late row and the refused creates, want the one of v2", got)
		}

		// The clock goes back first, as in phase 1: the clock is still at +3h1m, so the fresh row of v1's second activation would be due at once, and
		// a runner that delivered it before the clock moves on would make a run of v1 at an instant that is not v2's. At now-1h that row has no instant
		// (its activation is after the clock) and waits.
		w.setNow(time.Now().Add(-time.Hour))
		w.point(fid, v1) // v1 over v2: the rollback, before the clock for the reason above (v2's row may fall due on the real clock in between)
		if n := w.scheduleRows(v1); n != 2 {
			t.Fatalf("the two activations of v1 left %d schedule rows, want 2", n)
		}
		w.setNow(time.Now().Add(5*time.Hour + time.Minute))
		runs := w.driverRuns(fid, v1, 2) // the older row of v1 is made due too: its activation is not the latest, so it ends
		w.quiet()
		if got := versionsOf(runs); len(runs) != 2 || driver.Str(runs[0], "flow_version_id") == driver.Str(runs[1], "flow_version_id") {
			t.Fatalf("runs %v, want one of v2 and one of v1", got)
		}
		for _, row := range []struct {
			name, vid string
			at        time.Time
		}{{"v2 replaced by the rollback", v2, act2}, {"v1's row of its first activation, put in force again since", v1, act1}} {
			if err := w.deliverRow(fid, row.vid, row.at); err != nil {
				t.Errorf("the row of %s answered %v, want it done", row.name, err)
			}
		}
		if got := w.keys(fid); len(got) != 2 {
			t.Errorf("runs %v: a row that ended made one", got)
		}
		if err := w.deliverRow(fid, v1, w.stampOf(fid)); err == nil { // RetryAt: the row of the version in force waits for its next instant
			t.Error("the row of the version in force was done, want it kept for its next instant")
		}
	})
}

// ---- flow_rows_once ----

// The driver reads the rows of a run's steps once for a delivery and keeps them up to date from its own writes: a run of one step and a run of four
// list /flow_steps the same number of times. (A write another drive made first is met by the Hook or the version and the rows are read again:
// TestSendRaceReadsAgain, TestSendRaceUndoReadsAgain.)
func TestADeliveryListsTheStepsAConstantNumberOfTimes(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		var lists atomic.Int32
		tap(t, func(next http.Handler, w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodGet && r.URL.Path == "/flow_steps" {
				lists.Add(1)
			}
			next.ServeHTTP(w, r)
		})
		w := newFlowWorld(t, mk)
		listsOf := func(n int) int32 {
			steps := make([]string, n)
			for i := range steps {
				steps[i] = `{"stepId":"mk` + strconv.Itoa(i) + `","operationId":"create_refund","requestBody":{"amount":40}}`
			}
			fid, vid := w.flow("refund"+strconv.Itoa(n), defOf(steps...))
			w.rows(fid)
			w.quiet()
			lists.Store(0)
			if run := w.start(fid, vid, "ann", "", "k"+strconv.Itoa(n)); w.ends(run) != fl.RunCompleted {
				t.Fatalf("%d steps: %v", n, w.steps(run))
			}
			w.quiet()
			return lists.Load()
		}
		one, four := listsOf(1), listsOf(4)
		if one < 1 || four != one {
			t.Errorf("a run of one step listed its rows %d times, a run of four %d times: want the same", one, four)
		}
	})
}

// ---- flow_steps ----

// The steps: `when`, `end`, the values, the evaluate step and `expect`, as docs/flow.md, "The definition", says them (laws: FlowSteps v3).

const trigUpdate = `"trigger":{"type":"refund.update"},`

// decidedNow is the member a test's own step or wait row gives as the instant it was decided at (required).
const decidedNow = `"decided_at":"2026-12-19T00:00:00Z"`

// defT is a definition started by the update of a refund, whose input is that refund.
func defT(steps ...string) string {
	return `{` + trigUpdate + `"steps":[` + strings.Join(steps, ",") + `]}`
}

const (
	// the refund of the draft's example: give (mk), hold when the amount is above 100, expire when the amount is above 100 and the hold is open, pay.
	stepMk     = `{"stepId":"mk","operationId":"create_refund","requestBody":{"amount":40},"outputs":{"rid":"$response.body#/id"}}`
	stepHold   = `{"stepId":"hold","when":{"field":"$input.amount","gt":100},"operationId":"create_refund","requestBody":{"amount":1},"outputs":{"hid":"$response.body#/id","hs":"$response.body#/status"}}`
	stepExpire = `{"stepId":"expire","when":{"all":[{"field":"$input.amount","gt":100},{"field":"$steps.hold.hs","eq":"open"}]},"operationId":"create_refund","requestBody":{"amount":2}}`
	stepPayMk  = `{"stepId":"pay","operationId":"pay_refund","parameters":{"id":"$steps.mk.rid"}}`
)

// whys records the reason of every incident the engine logs (the `why` of FlowSteps), in order, for the test.
func whys(t *testing.T) func() []string {
	t.Helper()
	var mu sync.Mutex
	var got []string
	was := slog.Default()
	slog.SetDefault(slog.New(recorder{func(r slog.Record) {
		r.Attrs(func(a slog.Attr) bool {
			if a.Key == "incident_code" {
				mu.Lock()
				got = append(got, a.Value.String())
				mu.Unlock()
			}
			return true
		})
	}}))
	t.Cleanup(func() { slog.SetDefault(was) })
	return func() []string { mu.Lock(); defer mu.Unlock(); return append([]string(nil), got...) }
}

type recorder struct{ f func(slog.Record) }

func (recorder) Enabled(context.Context, slog.Level) bool { return true }
func (r recorder) Handle(_ context.Context, rec slog.Record) error {
	r.f(rec)
	return nil
}
func (r recorder) WithAttrs([]slog.Attr) slog.Handler { return r }
func (r recorder) WithGroup(string) slog.Handler      { return r }

// statusOf is the status of the row of a node, "" for none.
func statusOf(w *flowWorld, run, node string) string {
	s, _ := w.steps(run)[node]["status"].(string)
	return s
}

func paidRefunds(w *flowWorld) (paid, all int) {
	for _, r := range w.refunds() {
		all++
		if r["status"] == "paid" {
			paid++
		}
	}
	return
}

// TestRefund50SkipsAndPays: a refund of 50 skips the hold (its `when` is FALSE) and the expire (an `all` with a FALSE conjunct and one that reads
// the skipped hold is FALSE, not undetermined) and pays; one of 150 runs all four.
func TestRefund50SkipsAndPays(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		fid, vid := w.flow("refund", defT(stepMk, stepHold, stepExpire, stepPayMk))
		w.rows(fid)
		run := w.startIn(map[string]any{"amount": 50}, fid, vid, "bob", "", "k50")
		if got := w.ends(run); got != fl.RunCompleted {
			t.Fatalf("%s: %v", got, w.steps(run))
		}
		for node, want := range map[string]string{"mk": fl.StepCompleted, "hold": fl.StepSkipped, "expire": fl.StepSkipped, "pay": fl.StepCompleted} {
			if got := statusOf(w, run, node); got != want {
				t.Errorf("%s is %q, want %q", node, got, want)
			}
		}
		if paid, all := paidRefunds(w); paid != 1 || all != 1 {
			t.Errorf("paid %d of %d refunds, want 1 of 1", paid, all)
		}
		run = w.startIn(map[string]any{"amount": 150}, fid, vid, "bob", "", "k150")
		if got := w.ends(run); got != fl.RunCompleted {
			t.Fatalf("150: %s: %v", got, w.steps(run))
		}
		for _, node := range []string{"mk", "hold", "expire", "pay"} {
			if got := statusOf(w, run, node); got != fl.StepCompleted {
				t.Errorf("150: %s is %q", node, got)
			}
		}
		if paid, all := paidRefunds(w); paid != 2 || all != 4 {
			t.Errorf("paid %d of %d refunds, want 2 of 4", paid, all)
		}
	})
}

// TestUndeterminedWhenIsIncident: a `when` that reads only a step that was skipped cannot be computed: the run is an incident (why: when), the
// step has no row and does nothing.
//
//testhygiene:serial slog.SetDefault: it reads the process log
func TestUndeterminedWhenIsIncident(t *testing.T) {
	onPostgres(t, func(t *testing.T, mk appMaker) {
		got := whys(t)
		w := newFlowWorld(t, mk)
		look := `{"stepId":"look","when":{"field":"$steps.hold.hs","eq":"open"},"operationId":"create_refund","requestBody":{"amount":3}}`
		fid, vid := w.flow("refund", defT(stepHold, look))
		w.rows(fid)
		run := w.startIn(map[string]any{"amount": 50}, fid, vid, "bob", "", "k1")
		if s := w.ends(run); s != fl.RunIncident {
			t.Fatalf("%s: %v", s, w.steps(run))
		}
		if statusOf(w, run, "hold") != fl.StepSkipped || w.steps(run)["look"] != nil || len(w.refunds()) != 0 {
			t.Errorf("rows %v refunds %v", w.steps(run), w.refunds())
		}
		if g := got(); len(g) != 1 || g[0] != fl.IncidentWhen {
			t.Errorf("why %v", g)
		}
	})
}

// TestValueReadingSkippedIsIncident: a parameter that reads a step that did not run cannot be sent: the run is an incident (why: value), nothing is
// made.
//
//testhygiene:serial slog.SetDefault: it reads the process log
func TestValueReadingSkippedIsIncident(t *testing.T) {
	onPostgres(t, func(t *testing.T, mk appMaker) {
		got := whys(t)
		w := newFlowWorld(t, mk)
		pay := `{"stepId":"pay","operationId":"pay_refund","parameters":{"id":"$steps.hold.hid"}}`
		fid, vid := w.flow("refund", defT(stepHold, pay))
		w.rows(fid)
		run := w.startIn(map[string]any{"amount": 50}, fid, vid, "bob", "", "k1")
		if s := w.ends(run); s != fl.RunIncident {
			t.Fatalf("%s: %v", s, w.steps(run))
		}
		if w.steps(run)["pay"] != nil || len(w.refunds()) != 0 {
			t.Errorf("rows %v refunds %v", w.steps(run), w.refunds())
		}
		if g := got(); len(g) != 1 || g[0] != fl.IncidentValue {
			t.Errorf("why %v", g)
		}
	})
}

// shortPayDenied is the rows of the refunds where the table answers deny for the payment of a refund under 100, to the flow too.
func shortPayDenied(grant string) string {
	deny := `{"key":"short","when":{"all":[{"field":"$request.action","eq":"pay"},{"field":"amount","lt":100}]},"then":{"effect":"deny"}}`
	return "[" + deny + "," + refundRows(grant)[1:]
}

// evalWorld is a world whose flow asks the table of the refunds before it pays ("chờ đủ phiếu"): the run ends completed, quietly, when the table says deny.
func evalWorld(t *testing.T, mk appMaker) (w *flowWorld, flowID, version string) {
	t.Helper()
	w = newFlowWorld(t, mk, withOpenFlowRules("decision"))
	_, page := w.call("GET", "/decisions?resource=refund", "")
	items, _ := page["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("the table of the refunds: %v", page)
	}
	name, _ := items[0].(map[string]any)["name"].(string)
	create := `{"stepId":"mk","operationId":"create_refund","requestBody":{"amount":"$input.amount"},"outputs":{"rid":"$response.body#/id"}}`
	check := `{"stepId":"check","operationId":"evaluate_decision","parameters":{"id":"` + name + `"},"requestBody":{"record_id":"$steps.mk.rid","action":"pay"},` +
		`"outputs":{"effect":"$response.body#/effect"},"end":{"field":"$steps.check.effect","eq":"deny"}}`
	flowID, version = w.flow("refund", defT(create, check, stepPayMk))
	activate(t, w.app, "", Refund{}, shortPayDenied(flowID))
	return w, flowID, version
}

// TestEvaluateDenyEndIsDone: the table says deny, so `end` is TRUE: the run is done, the payment never made, no incident; where it says allow the run pays.
func TestEvaluateDenyEndIsDone(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w, fid, vid := evalWorld(t, mk)
		run := w.startIn(map[string]any{"amount": 40}, fid, vid, "bob", "", "k40")
		if s := w.ends(run); s != fl.RunCompleted {
			t.Fatalf("%s: %v", s, w.steps(run))
		}
		if statusOf(w, run, "pay") != "" || statusOf(w, run, "check") != fl.StepCompleted {
			t.Errorf("rows %v", w.steps(run))
		}
		if paid, all := paidRefunds(w); paid != 0 || all != 1 {
			t.Errorf("paid %d of %d", paid, all)
		}
		run = w.startIn(map[string]any{"amount": 500}, fid, vid, "bob", "", "k500")
		if s := w.ends(run); s != fl.RunCompleted {
			t.Fatalf("500: %s: %v", s, w.steps(run))
		}
		if paid, _ := paidRefunds(w); paid != 1 || statusOf(w, run, "pay") != fl.StepCompleted {
			t.Errorf("paid %d, rows %v", paid, w.steps(run))
		}
	})
}

// TestEvaluateStoresRowAndVersion: the step of a table keeps what its `outputs` ask, and the row that answered and the version of the table.
func TestEvaluateStoresRowAndVersion(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		var returned atomic.Value
		tap(t, func(next http.Handler, rw http.ResponseWriter, r *http.Request) {
			if !strings.HasSuffix(r.URL.Path, "/evaluate") {
				next.ServeHTTP(rw, r)
				return
			}
			rec := httptest.NewRecorder()
			next.ServeHTTP(rec, r)
			var m map[string]any
			if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
				t.Error(err)
				rw.WriteHeader(500)
				return
			}
			returned.Store(m["version_id"])
			m["table"] = "table-content"
			rw.Header().Set("Content-Type", "application/json")
			rw.WriteHeader(rec.Code)
			_ = json.NewEncoder(rw).Encode(m)
		})
		w, fid, vid := evalWorld(t, mk)
		run := w.startIn(map[string]any{"amount": 40}, fid, vid, "bob", "", "k40")
		if s := w.ends(run); s != fl.RunCompleted {
			t.Fatalf("%s: %v", s, w.steps(run))
		}
		out, _ := w.steps(run)["check"]["outcome"].(map[string]any)
		ok, _ := out["ok"].(map[string]any)
		if len(out) != 1 || len(ok) != 3 || ok["effect"] != "deny" || ok["row"] != "short" || ok["version_id"] == nil || ok["version_id"] == "" || ok["version_id"] != returned.Load() {
			t.Errorf("the outcome keeps %v", out)
		}
	})
}

// TestEvaluateKeepsIdsOnly: a row object instead of its key is a failed answer, and no part of the table is kept.
func TestEvaluateKeepsIdsOnly(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		tap(t, func(next http.Handler, w http.ResponseWriter, r *http.Request) {
			if r.Method != "POST" || !strings.HasSuffix(r.URL.Path, "/evaluate") {
				next.ServeHTTP(w, r)
				return
			}
			rec := httptest.NewRecorder()
			next.ServeHTTP(rec, r)
			var m map[string]any
			_ = json.Unmarshal(rec.Body.Bytes(), &m)
			m["row"] = map[string]any{"key": "short", "then": map[string]any{"effect": "deny"}, "note": "table-content"} // the content of a row
			m["table"] = "table-content"
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(rec.Code)
			_ = json.NewEncoder(w).Encode(m)
		})
		w, fid, vid := evalWorld(t, mk)
		run := w.startIn(map[string]any{"amount": 40}, fid, vid, "bob", "", "k40")
		if s := w.ends(run); s != fl.RunIncident {
			t.Fatalf("%s: %v", s, w.steps(run))
		}
		out, _ := w.steps(run)["check"]["outcome"].(map[string]any)
		no, _ := out["no"].(map[string]any)
		b, _ := json.Marshal(out)
		if strings.Contains(string(b), "table-content") {
			t.Errorf("the step keeps what the table says: %s", b)
		}
		if no["code"] != fl.IncidentValue || out["ok"] != nil {
			t.Errorf("the outcome keeps %s", b)
		}
	})
}

// TestSkipIsOneWrite: a step whose `when` is FALSE is written once, already skipped: where the second write of a skip never lands, the run still
// goes on and the step is skipped.
func TestSkipIsOneWrite(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		tap(t, func(next http.Handler, w http.ResponseWriter, r *http.Request) {
			if r.Method == "PATCH" && strings.HasPrefix(r.URL.Path, "/flow_steps/") {
				w.WriteHeader(http.StatusServiceUnavailable) // the crash after the first write
				return
			}
			next.ServeHTTP(w, r)
		})
		w := newFlowWorld(t, mk)
		fid, vid := w.flow("refund", defT(stepHold))
		w.rows(fid)
		run := w.startIn(map[string]any{"amount": 50}, fid, vid, "bob", "", "k1")
		if s := w.ends(run); s != fl.RunCompleted || statusOf(w, run, "hold") != fl.StepSkipped {
			t.Fatalf("%s: %v", s, w.steps(run))
		}
	})
}

// TestARowThatExistsDecides: `when` is judged only for a step with no row; a row that is there (made when `when` was TRUE) is never judged again,
// whatever `when` says now: the step is sent, not skipped.
func TestARowThatExistsDecides(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		fid, vid := w.flow("refund", defT(stepHold))
		w.rows(fid)
		tuneOf(t).FlowStopped.Store(true)
		t.Cleanup(func() { tuneOf(t).FlowStopped.Store(false) })
		run := w.startIn(map[string]any{"amount": 50}, fid, vid, "bob", "", "k1") // `when` (amount above 100) is FALSE
		ctx := w.app.carry(t.Context())
		// a row is decided at an instant it keeps, required: one without it is refused at the write, never met later as an incident
		if code, _, b := apiReq(ctx, w.app.engineAPI, "POST", "/flow_steps", `{"flow_run_id":"`+run+`","node":"hold","try":1,"status":"active"}`); code != 400 || !strings.Contains(b, `"code":"required","detail":"field \"decided_at\" is required","field":"/decided_at"`) {
			t.Fatalf("a row with no instant: %d %s", code, b)
		}
		if code, _, b := apiReq(ctx, w.app.engineAPI, "POST", "/flow_steps", `{"flow_run_id":"`+run+`","node":"hold","try":1,"status":"active",`+decidedNow+`}`); code != 201 {
			t.Fatalf("the row: %d %s", code, b)
		}
		tuneOf(t).FlowStopped.Store(false)
		// the run's own delivery may land after the driver is let go and drive it too (a send under one key meets itself and asks to come again): the
		// drive may then be told to wait, and the state it leaves is the same
		var wait *outbox.WaitError
		if err := (&driver.Runner{Engine: w.app.flow, Ctx: ctx, API: w.app.engineAPI, ID: run}).Drive(); err != nil && !errors.As(err, &wait) {
			t.Fatal(err)
		}
		eventually(t, "the step is sent once", func() bool { return statusOf(w, run, "hold") == fl.StepCompleted })
		if len(w.refunds()) != 1 {
			t.Errorf("rows %v refunds %v", w.steps(run), w.refunds())
		}
	})
}

// TestTwoRunnersOneAnswer: a runner that read a step before another runner wrote its answer is refused by the step's own rule (422 answered), not
// by the version (412). That is the other runner being first: the step is answered, the drive reads the rows again, the run ends and the step was
// sent once. (A delivery that lands late, with the test's drive or another delivery on the same run, makes this window real.)
func TestTwoRunnersOneAnswer(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		fid, vid := w.flow("refund", defT(stepHold))
		w.rows(fid)
		tuneOf(t).FlowStopped.Store(true)
		t.Cleanup(func() { tuneOf(t).FlowStopped.Store(false) })
		run := w.startIn(map[string]any{"amount": 50}, fid, vid, "bob", "", "k1")
		ctx := w.app.carry(t.Context())
		if code, _, b := apiReq(ctx, w.app.engineAPI, "POST", "/flow_steps", `{"flow_run_id":"`+run+`","node":"hold","try":1,"status":"active",`+decidedNow+`}`); code != 201 {
			t.Fatalf("the row: %d %s", code, b)
		}
		var once sync.Once
		api := http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
			if r.Method == "PATCH" && strings.HasPrefix(r.URL.Path, "/flow_steps/") {
				once.Do(func() { // the other runner sends and answers the step after this one read it and before it writes
					if err := (&driver.Runner{Engine: w.app.flow, Ctx: ctx, API: w.app.engineAPI, ID: run}).Drive(); err != nil {
						t.Error(err)
					}
				})
			}
			w.app.engineAPI.ServeHTTP(rw, r)
		})
		if err := (&driver.Runner{Engine: w.app.flow, Ctx: ctx, API: api, ID: run}).Drive(); err != nil {
			t.Fatal(err)
		}
		if s := w.ends(run); s != fl.RunCompleted || statusOf(w, run, "hold") != fl.StepCompleted || len(w.refunds()) != 1 {
			t.Errorf("%s: rows %v refunds %v", s, w.steps(run), w.refunds())
		}
	})
}

// tapPay answers the next payments of a refund with status in place of the api (a refusal the state does not explain).
func tapPay(t *testing.T, status int, code string) {
	t.Helper()
	tap(t, func(next http.Handler, w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || !strings.HasSuffix(r.URL.Path, "/pay") {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/problem+json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]any{"status": status, "code": code})
	})
}

// again pays the refund `rid` of an earlier step, which is paid already, and `after` says which way the run goes on.
func againDef(expect string) string {
	again := `{"stepId":"again","operationId":"pay_refund","parameters":{"id":"$steps.mk.rid"}` + expect + `}`
	when := ""
	if expect != "" {
		when = `"when":{"field":"$steps.again.code","eq":"action_refused"},`
	}
	after := `{"stepId":"after",` + when + `"operationId":"create_refund","requestBody":{"amount":9}}`
	return defT(stepMk, stepPayMk, again, after)
}

// TestExpectedConflictIsOutcome: the refund is answered already; the step lists action_refused, so the refusal is its normal outcome: the step is
// failed with the code, the later `when` reads $steps.again.code, the run goes on and is done.
func TestExpectedConflictIsOutcome(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		fid, vid := w.flow("escalate", againDef(`,"expect":["action_refused"]`))
		w.rows(fid)
		run := w.startIn(map[string]any{"amount": 1}, fid, vid, "bob", "", "k1")
		if s := w.ends(run); s != fl.RunCompleted {
			t.Fatalf("%s: %v", s, w.steps(run))
		}
		b, _ := json.Marshal(w.steps(run)["again"]["outcome"])
		if statusOf(w, run, "again") != fl.StepFailed || !strings.Contains(string(b), `"code":"action_refused"`) || statusOf(w, run, "after") != fl.StepCompleted {
			t.Errorf("rows %v", w.steps(run))
		}
	})
}

// TestUnexpectedConflictIsIncident: the same refusal, but the step lists another code (or none): the run is an incident and the later step is not run.
func TestUnexpectedConflictIsIncident(t *testing.T) {
	t.Parallel()
	for name, expect := range map[string]string{"none": "", "another code": `,"expect":["unique_conflict"]`} {
		t.Run(name, func(t *testing.T) {
			onPostgres(t, func(t *testing.T, mk appMaker) {
				w := newFlowWorld(t, mk)
				fid, vid := w.flow("escalate", againDef(expect))
				w.rows(fid)
				run := w.startIn(map[string]any{"amount": 1}, fid, vid, "bob", "", "k1")
				if s := w.ends(run); s != fl.RunIncident {
					t.Fatalf("%s: %v", s, w.steps(run))
				}
				if statusOf(w, run, "again") != fl.StepFailed || w.steps(run)["after"] != nil {
					t.Errorf("rows %v", w.steps(run))
				}
			})
		})
	}
}

// TestForbiddenNeverExpected: a 403 at the send is never a normal outcome, whatever the step lists: the run is an incident.
func TestForbiddenNeverExpected(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		tapPay(t, http.StatusForbidden, "forbidden")
		w := newFlowWorld(t, mk)
		fid, vid := w.flow("escalate", defT(stepMk, `{"stepId":"again","operationId":"pay_refund","parameters":{"id":"$steps.mk.rid"},"expect":["action_refused","precondition_failed"]}`,
			`{"stepId":"after","operationId":"create_refund","requestBody":{"amount":9}}`))
		w.rows(fid)
		run := w.startIn(map[string]any{"amount": 1}, fid, vid, "bob", "", "k1")
		if s := w.ends(run); s != fl.RunIncident {
			t.Fatalf("%s: %v", s, w.steps(run))
		}
		b, _ := json.Marshal(w.steps(run)["again"]["outcome"])
		if statusOf(w, run, "again") != fl.StepFailed || !strings.Contains(string(b), `"code":"forbidden"`) || w.steps(run)["after"] != nil {
			t.Errorf("rows %v", w.steps(run))
		}
	})
}

// ---- flow_stored ----

// maskedRefunds is the table of the refunds for a flow whose get shows the fields of shown (a JSON list) and hides the rest: people do
// everything, the flow reads, and it does what the row given says (the action, with the fields it lists: a JSON list, "" for none).
func maskedRefunds(fid, shown, action, fields string) map[string]any {
	then := `"effect":"allow"`
	if fields != "" {
		then += `,"fields":` + fields
	}
	rows := []string{
		`{"key":"people","when":{"field":"$request.kind","eq":"person"},"then":{"effect":"allow"}}`,
		`{"key":"flow-reads","when":{"all":[{"field":"$actor.id","eq":"` + fid + `"},{"field":"$request.action","in":["get","list"]}]},"then":{"effect":"allow","fields":` + shown + `}}`,
		`{"key":"flow-does","when":{"all":[{"field":"$actor.id","eq":"` + fid + `"},{"field":"$request.action","eq":"` + action + `"}]},"then":{` + then + `}}`,
	}
	t := tableOf("[" + strings.Join(rows, ",") + "]")
	t["outputs"] = []any{map[string]any{"name": "effect", "values": []string{"deny", "allow"}}, map[string]any{"name": "fields", "type": "list"}}
	return t
}

// A flow's step is asked of the rules as the real request is: on the record as stored, not on the copy its account's get shows. An account whose
// get hides fields patches under a row that lists fields, and moves a record under a row that names the move only; neither step is refused for
// the fields the get hid (a patch is the stored record with the patch laid over it).
func TestAFlowStepOfAnAccountWhoseGetHidesFieldsRunsAsTheRealRequest(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		for _, c := range []struct {
			name, shown, action, fields, step, field string // the step names the refund by %s
			want                                     any
		}{
			{"patch", `["amount"]`, "patch", `["note"]`, `{"stepId":"fix","operationId":"patch_refund","parameters":{"id":"%s"},"requestBody":{"note":"m"}}`, "note", "m"},
			{"move", `["note"]`, "pay", "", `{"stepId":"pay","operationId":"pay_refund","parameters":{"id":"%s"}}`, "status", "paid"},
		} {
			t.Run(c.name, func(t *testing.T) {
				w := newFlowWorld(t, mk)
				id := w.make("/refunds", `{"amount":40,"note":"a"}`)
				fid, vid := w.flow("refund", defOf(fmt.Sprintf(c.step, id)))
				activateTable(t, w.app, "", Refund{}, maskedRefunds(fid, c.shown, c.action, c.fields))
				run := w.start(fid, vid, "bob", "", "k1")
				if got := w.ends(run); got != fl.RunCompleted {
					t.Fatalf("%s: %v", got, w.steps(run))
				}
				if _, r := w.call("GET", "/refunds/"+id, ""); r[c.field] != c.want {
					t.Errorf("the step made no effect: %v", r)
				}
			})
		}
	})
}

// ---- flow_terms ----

// The values of a step as terms, and the one instant of a step (docs/flow.md, "The definition"; laws: FlowSteps).

// Booking is what the steps of these tests make: a quantity its create requires, a due instant and a JSON field.
type Booking struct{ Schema }

func (Booking) Fields() []Field {
	return []Field{Int("qty"), Time("due").Optional(), JSON("meta").Optional()}
}

func init() { rowsOf[reflect.TypeOf(Booking{})] = "[" + allowRow + "]" }

// termWorld is a world of the refunds and the bookings.
func termWorld(t *testing.T, mk appMaker, extra ...Option) *flowWorld {
	t.Helper()
	return worldOf(t, mk, []Interface{Refund{}, Booking{}}, append([]Option{owned, withOpenFlowRules(), asAnnUnlessOwner}, extra...)...)
}

// grant lets the flow fid do everything to the refunds and the bookings (a person too).
func (w *flowWorld) grant(fid string) {
	w.rows(fid)
	activate(w.t, w.app, "", Booking{}, refundRows(fid))
}

// bookings are the bookings there are.
func (w *flowWorld) bookings() []map[string]any {
	_, page := w.call("GET", "/bookings", "")
	items, _ := page["items"].([]any)
	var out []map[string]any
	for _, x := range items {
		out = append(out, x.(map[string]any))
	}
	return out
}

// flowOf makes a flow of the steps, started by the update of a refund, and grants it.
func (w *flowWorld) flowOf(name string, steps ...string) (fid, vid string) {
	w.t.Helper()
	fid, vid = w.flow(name, defT(steps...))
	w.grant(fid)
	return fid, vid
}

// runOf is flowOf and a run of the flow on the input.
func (w *flowWorld) runOf(name string, input map[string]any, steps ...string) string {
	w.t.Helper()
	fid, vid := w.flowOf(name, steps...)
	return w.startIn(input, fid, vid, "bob", "", "k-"+name)
}

// decidedAt is the instant the row of the node of the run keeps.
func (w *flowWorld) decidedAt(run, node string) time.Time {
	w.t.Helper()
	return fl.DecidedAt(w.steps(run)[node])
}

const (
	// priceStep makes a refund of 7 and keeps its amount as the price.
	priceStep = `{"stepId":"p","operationId":"create_refund","requestBody":{"amount":7},"outputs":{"price":"$response.body#/amount"}}`
	// product is the order story: the quantity of the input times the price.
	product = `{"*":[{"ref":"$input.amount"},{"ref":"$steps.p.price"}]}`
)

// orderStep makes an order of the quantity qty.
func orderStep(qty string) string {
	return `{"stepId":"o","operationId":"create_booking","requestBody":{"qty":` + qty + `}}`
}

// incidentAt waits for the run to be an incident and fails the test unless its why and node are those given and the node has no row.
func (w *flowWorld) incidentAt(run, why, node string) {
	w.t.Helper()
	if s := w.ends(run); s != fl.RunIncident {
		w.t.Fatalf("%s: %v", s, w.steps(run))
	}
	if r := w.run(run); r["incident_code"] != why || r["node"] != node || w.steps(run)[node] != nil {
		w.t.Errorf("the incident %v %v, rows %v, want %s at %s with no row", r["incident_code"], r["node"], w.steps(run), why, node)
	}
}

// FlowSteps order_story and per_head_story: {"*": [$input.qty, $steps.p.price]} with 3 and 7 sends 21 and the run is done; with the
// price step skipped the run is an incident `value` at the order, which has no row and sends nothing; a division by a quantity of 0 is the same
// incident, never a default.
// Law: FlowSteps.uncomputable_value_is_incident
func TestAStepValueIsATerm(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := termWorld(t, mk)
		done := w.runOf("order", map[string]any{"amount": 3}, priceStep, orderStep(product))
		if s := w.ends(done); s != fl.RunCompleted {
			t.Fatalf("%s: %v", s, w.steps(done))
		}
		if os := w.bookings(); len(os) != 1 || os[0]["qty"] != float64(21) {
			t.Fatalf("the orders %v, want one of 21", os)
		}
		skipped := `{"stepId":"p","when":{"field":"$input.amount","gt":100},"operationId":"create_refund","requestBody":{"amount":7},"outputs":{"price":"$response.body#/amount"}}`
		w.incidentAt(w.runOf("skipped", map[string]any{"amount": 3}, skipped, orderStep(product)), fl.IncidentValue, "o")
		w.incidentAt(w.runOf("heads", map[string]any{"amount": 0}, orderStep(`{"/":[300,{"ref":"$input.amount"}]}`)), fl.IncidentValue, "o")
		if os := w.bookings(); len(os) != 1 {
			t.Errorf("an incident sent an order: %v", os)
		}
	})
}

// A term over an empty field of a step that completed is NULL and is sent as null: a refund is made with no amount and the
// run is done; sent to a field the operation requires, the operation's own validation refuses it, and the run is an incident at that call,
// which made nothing.
func TestATermOverAnEmptyFieldIsSentAsNull(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := termWorld(t, mk)
		empty := `{"stepId":"p","operationId":"create_refund","requestBody":{"note":"empty"},"outputs":{"price":"$response.body#/amount"}}`
		twice := `{"*":[{"ref":"$steps.p.price"},2]}`
		run := w.runOf("null", map[string]any{"amount": 3}, empty, `{"stepId":"r","operationId":"create_refund","requestBody":{"note":"sent","amount":`+twice+`}}`)
		if s := w.ends(run); s != fl.RunCompleted {
			t.Fatalf("%s: %v", s, w.steps(run))
		}
		var sent []map[string]any
		for _, r := range w.refunds() {
			if r["note"] == "sent" {
				sent = append(sent, r)
			}
		}
		if len(sent) != 1 || sent[0]["amount"] != nil {
			t.Errorf("the refund the null made: %v", sent)
		}
		run = w.runOf("required", map[string]any{"amount": 3}, empty, orderStep(twice))
		if s := w.ends(run); s != fl.RunIncident || statusOf(w, run, "o") != fl.StepFailed || w.run(run)["node"] != "o" || len(w.bookings()) != 0 {
			t.Errorf("%s at %v: rows %v, orders %v", s, w.run(run)["node"], w.steps(run), w.bookings())
		}
	})
}

// An object in a value is a term, and {"literal": x} is x. An object with an operator key in a JSON field is refused at the save as the
// term it is; written {"literal": ...} it is sent as that object.
func TestALiteralObjectIsSentAsItIs(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := termWorld(t, mk)
		fid := w.make("/flows", `{"name":"meta"}`)
		bad := defT(`{"stepId":"o","operationId":"create_booking","requestBody":{"qty":1,"meta":{"ref":"x"}}}`)
		if code, m := w.call("POST", "/flow_versions", `{"flow_id":"`+fid+`","definition":`+bad+`}`); code == 201 || !strings.Contains(mustJSON(m), `"bad_reference"`) ||
			!strings.Contains(mustJSON(m), `/definition/steps/0/requestBody/meta`) {
			t.Errorf("an operator key in a JSON field: %d %v, want the term refused at its pointer", code, m)
		}
		run := w.runOf("literal", map[string]any{"amount": 3}, `{"stepId":"o","operationId":"create_booking","requestBody":{"qty":1,"meta":{"literal":{"ref":"x","*":[1,2]}}}}`)
		if s := w.ends(run); s != fl.RunCompleted {
			t.Fatalf("%s: %v", s, w.steps(run))
		}
		if os := w.bookings(); len(os) != 1 || !reflect.DeepEqual(os[0]["meta"], map[string]any{"ref": "x", "*": []any{float64(1), float64(2)}}) {
			t.Errorf("the orders %v", os)
		}
	})
}

// A body that holds {"now": "24h"} is bound at the step's instant: the send whose answer is lost and the
// send again under the same key, at a later clock, carry the same body, and its due is the row's instant plus 24 hours.
// Law: FlowSteps.redrive_same_body
func TestAResendCarriesTheBodyOfTheStepsInstant(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		var mu sync.Mutex
		var bodies []string
		tap(t, func(next http.Handler, w http.ResponseWriter, r *http.Request) {
			if r.Method != "POST" || r.URL.Path != "/bookings" {
				next.ServeHTTP(w, r)
				return
			}
			mu.Lock()
			bodies = append(bodies, bodyOf(r))
			first := len(bodies) == 1
			mu.Unlock()
			if first { // lost on the way: nothing landed, and the driver does not know it
				time.Sleep(5 * time.Millisecond)
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			next.ServeHTTP(w, r)
		})
		w := termWorld(t, mk)
		run := w.runOf("due", map[string]any{"amount": 3}, `{"stepId":"o","operationId":"create_booking","requestBody":{"qty":1,"due":{"now":"24h"}}}`)
		if s := w.ends(run); s != fl.RunCompleted {
			t.Fatalf("%s: %v", s, w.steps(run))
		}
		mu.Lock()
		defer mu.Unlock()
		want := model.TimeText(w.decidedAt(run, "o").Add(24 * time.Hour))
		if len(bodies) != 2 || bodies[0] != bodies[1] || !strings.Contains(bodies[0], want) {
			t.Errorf("the sends %q, want two of one body with the due %s", bodies, want)
		}
	})
}

// FlowSteps.end_rejudged_flips: a step whose `end` is "X before now" is decided done before X; the drive after X (a delay holds
// the run past it) reads the step back at its own instant, so the run goes on to the last step and is not ended at that step.
// Law: FlowSteps.redrive_extends
func TestAnEndReadBackKeepsItsAnswer(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := termWorld(t, mk)
		a := `{"stepId":"a","operationId":"create_refund","requestBody":{"amount":1},"end":{"field":"$input.created_at","lt":{"now":"0s"}}}`
		fid, vid := w.flowOf("end", a, `{"stepId":"b","delay":"3s"}`, `{"stepId":"c","operationId":"create_refund","requestBody":{"amount":2}}`)
		x := time.Now().Add(2 * time.Second) // after the set-up, which may take a while on a loaded machine
		run := w.startIn(map[string]any{"amount": 3, "created_at": model.TimeText(x)}, fid, vid, "bob", "", "k1")
		if s := w.ends(run); s != fl.RunCompleted {
			t.Fatalf("%s: %v", s, w.steps(run))
		}
		if statusOf(w, run, "c") != fl.StepCompleted || !w.decidedAt(run, "a").Before(x) || time.Now().Before(x) {
			t.Errorf("the run ended at a: rows %v", w.steps(run))
		}
	})
}

// The rules judge the body the step sends: a row of the orders that lets the flow make one only when its due is more than 23 hours
// away allows the call at the first drive, and the body judged is the body sent.
func TestTheRulesJudgeTheBodySent(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		var mu sync.Mutex
		var judged []any
		var sent []map[string]any
		tap(t, func(next http.Handler, w http.ResponseWriter, r *http.Request) {
			if r.Method == "POST" && r.URL.Path == "/bookings" {
				var m map[string]any
				_ = json.Unmarshal([]byte(bodyOf(r)), &m)
				mu.Lock()
				sent = append(sent, m)
				mu.Unlock()
			}
			next.ServeHTTP(w, r)
		})
		var fid string
		w := termWorld(t, mk, withSpy("booking", func(_ context.Context, req Request) {
			mu.Lock()
			defer mu.Unlock()
			if req.Actor == fid && req.Op == OpCreate && fid != "" {
				judged = append(judged, req.New["due"])
			}
		}))
		f, vid := w.flow("judged", defT(`{"stepId":"o","operationId":"create_booking","requestBody":{"qty":1,"due":{"now":"24h"}}}`))
		mu.Lock()
		fid = f
		mu.Unlock()
		w.rows(fid)
		activate(t, w.app, "", Booking{}, `[{"key":"flow","when":{"all":[{"field":"$actor.id","eq":"`+fid+`"},{"field":"due","gt":{"now":"23h"}}]},"then":{"effect":"allow"}}]`)
		run := w.startIn(map[string]any{"amount": 3}, fid, vid, "bob", "", "k1")
		if s := w.ends(run); s != fl.RunCompleted {
			t.Fatalf("%s: %v", s, w.steps(run))
		}
		mu.Lock()
		defer mu.Unlock()
		if len(judged) < 2 || len(sent) != 1 || judged[0] != sent[0]["due"] || judged[len(judged)-1] != sent[0]["due"] {
			t.Errorf("judged %v, sent %v: the rules judged another body", judged, sent)
		}
	})
}

// FlowSteps.wait_when_rejudged_pays: a wait whose `when` is "X after now" is registered before X and polled after it: it is not judged
// again, so it stays waiting and is never skipped; at its timeout the run is an incident, and the payout after it never runs.
// Law: FlowSteps.when_kept_at_stored_instant
func TestAWaitIsNotJudgedAgainWhileItWaits(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		quickPoll(t)
		w := termWorld(t, mk)
		refund := w.refund(`{"amount":1}`)
		wait := `{"stepId":"approval","when":{"field":"$input.created_at","gt":{"now":"0s"}},` +
			`"wait":{"record":{"resource":"refund","id":"$input.id"},"until":` + paidUntil + `,"timeout":"5s"}}`
		fid, vid := w.flowOf("wait", wait, mkStep)
		x := time.Now().Add(3 * time.Second) // after the set-up, which may take a while on a loaded machine
		run := w.startIn(map[string]any{"id": refund, "created_at": model.TimeText(x)}, fid, vid, "bob", refund, "k1")
		if s := w.ends(run); s != fl.RunIncident || w.run(run)["incident_code"] != fl.IncidentWaitTimeout || time.Now().Before(x) {
			t.Fatalf("%s %v: %v", s, w.run(run)["incident_code"], w.steps(run))
		}
		ws := w.waits(run)
		if len(ws) != 1 || !fl.DecidedAt(ws[0]).Before(x) || !fl.DecidedAt(ws[0]).Equal(w.decidedAt(run, "approval")) || w.steps(run)["mk"] != nil || w.liveRefunds(40) != 0 {
			t.Errorf("the wait %v, rows %v, refunds %v", ws, w.steps(run), w.refunds())
		}
	})
}

// The undo of a step reads the instant of its own row: an undo whose answer is lost is sent again, at a later clock, with the body bound
// at that instant. A retried step is a new row, decided anew: it sends its new instant.
func TestAnUndoAndARetryReadTheirOwnInstant(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		var mu sync.Mutex
		var patches, creates []string
		tap(t, func(next http.Handler, w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == "PATCH" && strings.HasPrefix(r.URL.Path, "/bookings/"):
				mu.Lock()
				patches = append(patches, bodyOf(r))
				first := len(patches) == 1
				mu.Unlock()
				if first {
					w.WriteHeader(http.StatusServiceUnavailable)
					return
				}
			case r.Method == "POST" && r.URL.Path == "/bookings" && strings.Contains(bodyOf(r), `"due"`):
				mu.Lock()
				creates = append(creates, bodyOf(r))
				first := len(creates) == 1
				mu.Unlock()
				if first { // a refusal: the run is an incident, and retry makes the next try
					w.Header().Set("Content-Type", "application/problem+json")
					w.WriteHeader(http.StatusUnprocessableEntity)
					_, _ = w.Write([]byte(`{"code":"nope"}`))
					return
				}
			}
			next.ServeHTTP(w, r)
		})
		w := termWorld(t, mk)
		undo := `{"stepId":"a","operationId":"create_booking","requestBody":{"qty":1},"outputs":{"oid":"$response.body#/id"},` +
			`"compensate":{"operationId":"patch_booking","parameters":{"id":"$steps.a.oid"},"requestBody":{"due":{"now":"1h"}}}}`
		paid := w.paidRefund()
		run := w.runOf("undo", map[string]any{"amount": 3}, undo, refused(paid))
		if s := w.ends(run); s != fl.RunIncident {
			t.Fatalf("%s: %v", s, w.steps(run))
		}
		if code := w.move(run, "compensate"); code != 200 {
			t.Fatalf("compensate: %d", code)
		}
		w.until(run, fl.RunCompensated)
		mu.Lock()
		want := model.TimeText(w.decidedAt(run, fl.UndoPrefix+"a").Add(time.Hour))
		if len(patches) != 2 || patches[0] != patches[1] || !strings.Contains(patches[0], want) {
			t.Errorf("the undos %q, want two of one body with the due %s", patches, want)
		}
		mu.Unlock()

		retried := w.runOf("retry", map[string]any{"amount": 3}, `{"stepId":"x","operationId":"create_booking","requestBody":{"qty":2,"due":{"now":"1h"}}}`)
		if s := w.ends(retried); s != fl.RunIncident {
			t.Fatalf("%s: %v", s, w.steps(retried))
		}
		time.Sleep(10 * time.Millisecond) // the next try's instant is another
		if code := w.move(retried, "retry"); code != 200 {
			t.Fatalf("retry: %d", code)
		}
		w.until(retried, fl.RunCompleted)
		mu.Lock()
		defer mu.Unlock()
		rows := w.stepRows(retried, "x")
		want = model.TimeText(fl.DecidedAt(rows[len(rows)-1]).Add(time.Hour))
		if len(creates) != 2 || creates[0] == creates[1] || !strings.Contains(creates[1], want) || len(rows) != 2 {
			t.Errorf("the tries %q, want the second with the due %s of its own row; rows %v", creates, want, rows)
		}
	})
}

// An each's filters are values too. A term computes its filter at the each's instant ("b" and the note of a step: the batch b1); one that
// reads a step that did not complete is an incident `value` at the each, and so is one that is NULL (a filter on NULL lists nothing it means):
// neither makes the list.
func TestAnEachFilterIsAValue(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := eachWorld(t, mk, "100")
		w.eachRows("b1", 5, 6)
		each := func(batch string) string {
			return `{"stepId":"e","each":{"operationId":"list_each_rows","parameters":{"batch":` + batch + `}},"steps":[` + itemMk + `]}`
		}
		noted := func(note string) string {
			return `{"stepId":"p","operationId":"create_refund","requestBody":{"amount":1` + note + `},"outputs":{"note":"$response.body#/note","amount":"$response.body#/amount"}}`
		}
		b1 := `{"concat":["b",{"ref":"$steps.p.note"}]}`
		run := w.eachRun(defOf(noted(`,"note":"1"`), each(b1)), "k1")
		if s := w.ends(run); s != fl.RunCompleted || !slices.Equal(snapAmounts(w, run), []int{5, 6}) {
			t.Fatalf("%s: %v", s, w.steps(run))
		}
		skipped := `{"stepId":"q","when":{"field":"$steps.p.amount","gt":100},"operationId":"create_refund","requestBody":{"amount":2},"outputs":{"note":"$response.body#/note"}}`
		for key, def := range map[string]string{
			"null":    defOf(noted(""), each(`{"ref":"$steps.p.note"}`)),
			"skipped": defOf(noted(`,"note":"1"`), skipped, each(`{"concat":["b",{"ref":"$steps.q.note"}]}`)),
		} {
			run := w.eachRun(def, key)
			if s := w.ends(run); s != fl.RunIncident || w.run(run)["incident_code"] != fl.IncidentValue || w.run(run)["node"] != "e" || w.steps(run)["e:items"] != nil {
				t.Errorf("%s: %s %v at %v, rows %v", key, s, w.run(run)["incident_code"], w.run(run)["node"], w.steps(run))
			}
		}
	})
}

// ---- flow_threshold ----

// The criteria of an event trigger read the row a write replaced as $old and the row it left as $new ($input is the same as $new), so a
// flow can start on a threshold crossing, not on a level.

const crossing = `{"all":[{"field":"$old.amount","gt":10},{"field":"$new.amount","lte":10}]}`

// crossingFlow makes a flow that may have several runs for a record (so a live run never hides an event), with the trigger, activated.
func (w *flowWorld) crossingFlow(name, trigger string) (fid string) {
	w.t.Helper()
	fid = w.make("/flows", `{"name":"`+name+`","one_run_per_record":false}`)
	vid := w.make("/flow_versions", `{"flow_id":"`+fid+`","definition":`+trigDef(trigger, "1h")+`}`)
	w.rows(fid)
	w.activateVersion(vid)
	return fid
}

// TestThresholdCrossingStartsOneRun: 12 to 8 crosses 10 and starts one run; 8 to 5 (already under) and 12 to 11 (still over) start none.
func TestThresholdCrossingStartsOneRun(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		fid := w.crossingFlow("crossing", `{"type":"refund.patch","criteria":`+crossing+`}`)
		a := w.make("/refunds", `{"amount":12}`)
		w.edit("PATCH", a, `{"amount":8}`)
		w.waitRuns(fid, 1)
		w.edit("PATCH", a, `{"amount":5}`)
		b := w.make("/refunds", `{"amount":12}`)
		w.edit("PATCH", b, `{"amount":11}`)
		w.quiet()
		if runs := w.runsOf(fid, 0); len(runs) != 1 || runs[0]["record_id"] != a {
			t.Errorf("runs %v, want one, for the record that crossed", runs)
		}
	})
}

// TestConcurrentCrossingsStartOneRun: two patches of one record, 12 to 9 and 12 to 8, race on one ETag; the loser is refused 412, reads again and
// patches again, so its $old is the row the winner left, and only the first write crossed: one run.
func TestConcurrentCrossingsStartOneRun(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		fid := w.crossingFlow("crossing", `{"type":"refund.patch","criteria":`+crossing+`}`)
		rec := w.make("/refunds", `{"amount":12}`)
		tag := w.etag("/refunds/" + rec)
		var wg sync.WaitGroup
		for _, body := range []string{`{"amount":9}`, `{"amount":8}`} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				code, _, b := hdo(t, "PATCH", w.base+"/refunds/"+rec, body, "If-Match", tag, "Content-Type", "application/merge-patch+json")
				if code == 412 { // the other won: read again
					code, _, b = hdo(t, "PATCH", w.base+"/refunds/"+rec, body, "If-Match", w.etag("/refunds/"+rec), "Content-Type", "application/merge-patch+json")
				}
				if code != 200 {
					t.Errorf("PATCH %s: %d %s", body, code, b)
				}
			}()
		}
		wg.Wait()
		w.quiet()
		if runs := w.runsOf(fid, 0); len(runs) != 1 {
			t.Errorf("%d runs, want 1", len(runs))
		}
	})
}

// TestFieldsAndOldTogether: `fields` still asks that a listed field changed; $old is read after it.
func TestFieldsAndOldTogether(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		fid := w.crossingFlow("both", `{"type":"refund.patch","fields":["amount"],"criteria":{"field":"$old.amount","gt":10}}`)
		rec := w.make("/refunds", `{"amount":12}`)
		w.edit("PATCH", rec, `{"note":"x"}`) // $old.amount is 12, but amount did not change
		w.quiet()
		if runs := w.runsOf(fid, 0); len(runs) != 0 {
			t.Fatalf("a patch of another field started %v", runs)
		}
		w.edit("PATCH", rec, `{"amount":8}`)
		w.waitRuns(fid, 1)
		w.edit("PATCH", rec, `{"amount":7}`) // $old.amount is 8 now
		w.quiet()
		if runs := w.runsOf(fid, 0); len(runs) != 1 {
			t.Errorf("%d runs, want 1", len(runs))
		}
	})
}

// TestHandStartHasNoOld: a start by hand follows no write, so $old is undetermined and the criteria are not met (422 criteria_not_met); a flow
// that reads only $new starts, as one that reads $input does.
func TestHandStartHasNoOld(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		oldFlow := w.crossingFlow("old", `{"type":"refund.patch","criteria":{"field":"$old.amount","gt":10}}`)
		newFlow := w.crossingFlow("new", `{"type":"refund.patch","criteria":{"field":"$new.amount","gt":10}}`)
		w.rowsFor(oldFlow, newFlow)
		rec := w.make("/refunds", `{"amount":12}`)
		if code, m := w.call("POST", "/flow_runs", `{"flow_id":"`+oldFlow+`","record_id":"`+rec+`"}`); code != 422 || !strings.Contains(toJSON(m["errors"]), "criteria_not_met") {
			t.Errorf("a $old flow by hand: %d %v", code, m)
		}
		if code, m := w.call("POST", "/flow_runs", `{"flow_id":"`+newFlow+`","record_id":"`+rec+`"}`); code != 201 {
			t.Errorf("a $new flow by hand: %d %v", code, m)
		}
	})
}

// ---- flowname ----

// A flow named in a table ({"flow": name}) is resolved wherever a table judges, the start's own judging by the seed tables included,
// and on the stamps of a record.

// startBadger starts the app of Mailing with the plugin badger and the seed entries on the database u, with the owners given ("" for none),
// and closes it; the error says what the start wrote.
func startBadger(t *testing.T, u, owners string, entries ...string) error {
	t.Helper()
	c := newConfig(badgerOpts(entries...))
	rs, err := c.resources([]Interface{Mailing{}})
	if err != nil {
		t.Fatal(err)
	}
	var e syncBuffer
	a, err := newApp(t.Context(), rs, envOf("DATABASE_URL", u, "Z0_OWNER", owners), &e, c)
	if a != nil {
		a.Close()
	}
	if err != nil {
		return fmt.Errorf("%w %s", err, e.String())
	}
	return nil
}

func TestASeedTableNamesTheFlowByIDOnFirstInstall(t *testing.T) {
	t.Parallel()
	flowGets := `{"key":"flow-gets","when":{"all":[{"field":"$actor.id","in":[{"flow":"reads_badge"}]},{"field":"$request.action","eq":"get"}]},"then":{"effect":"allow"}}`
	entries := []string{badgeTable(flowGets, badgerCreates), flowEntry("reads_badge", "seed_badge")}
	for name, owners := range map[string]string{"no owner": "", "an owner": "ann"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			u := pgDB(t, []Interface{Mailing{}}, badgerOpts(entries...)...)
			if err := startBadger(t, u, owners, entries...); err != nil {
				t.Fatalf("the first install: %v", err)
			}
			if got := badgeCodes(t, u); len(got) != 0 {
				t.Errorf("the install made records: %v", got)
			}
			if n := holding(t, u, oneText(t, u, `SELECT id::text FROM flows WHERE name = 'reads_badge'`)); n != 1 {
				t.Errorf("tables in force holding the flow's id: %d, want 1", n)
			}
		})
	}
}

// A seed row that names a flow no seed makes stops the first install: the save of the seed table refuses it (unknown_flow, the version
// Hook's resolve, internal/decision/decisions.go, spec Check), so nothing is made. The start's own judging never reads such a table as open:
// a name it cannot resolve keeps the table closed (TestShippedTableNamingAFlow in internal/decision).
func TestASeedRowNamingAnUnknownFlowStopsTheInstall(t *testing.T) {
	t.Parallel()
	deny := `{"key":"not-nope","when":{"all":[{"field":"$actor.id","eq":{"flow":"nope"}},{"field":"$request.action","eq":"create"}]},"then":{"effect":"deny"}}`
	entries := []string{badgeTable(deny, badgerCreates)}
	u := pgDB(t, []Interface{Mailing{}}, badgerOpts(entries...)...)
	err := startBadger(t, u, "", entries...)
	if err == nil || !strings.Contains(err.Error(), "unknown_flow") || !strings.Contains(err.Error(), "seed_badge") {
		t.Fatalf("the start: %v, want refused with unknown_flow naming seed_badge", err)
	}
	if got := badgeCodes(t, u); len(got) != 0 {
		t.Errorf("the refused install made %v", got)
	}
}

// Rows name the flow that wrote a record on its stamps, created_by eq {"flow"} and $old.created_by in [{"flow"}]: they match the
// remittance the flow's run wrote, and neither one a service client wrote nor one a person wrote (created_kind eq service matches
// every service client).
func TestARowNamesTheFlowThatWroteARecord(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		quickPoll(t)
		w := newAuthWorld(t, mk)
		fid, vid := w.flow("refunds", cbDef(cbRemit1))
		svcReads := `{"key":"svc-reads","when":{"all":[{"field":"$request.kind","eq":"service"},{"field":"$request.action","eq":"get"}]},"then":{"effect":"allow"}}`
		activate(t, w.app, "", Chargeback{}, "["+strings.Join(append(chargebackBase(fid), svcReads), ",")+"]")
		activate(t, w.app, "", Remittance{}, `[`+
			`{"key":"run-kept","when":{"all":[{"field":"$request.action","eq":"delete"},{"field":"created_by","eq":{"flow":"refunds"}}]},"then":{"effect":"deny"}},`+
			`{"key":"run-frozen","when":{"all":[{"field":"$request.action","eq":"patch"},{"field":"$old.created_by","in":["nobody",{"flow":"refunds"}]}]},"then":{"effect":"deny"}},`+
			`{"key":"anyone","when":{"field":"$request.kind","in":["person","service"]},"then":{"effect":"allow"}}]`)
		w.activateVersion(vid)
		cb := w.chargeback("bob:person", 5)
		if got := w.ends(w.theRun(fid)); got != fl.RunCompleted {
			t.Fatalf("the run: %s", got)
		}
		for _, who := range []string{"svc:service", "ann:person"} {
			if code, _, b := w.as(who, "POST", "/remittances", `{"chargeback_id":"`+cb+`","amount":2}`); code != 201 {
				t.Fatalf("%s makes a remittance: %d %s", who, code, b)
			}
		}
		by := map[string]string{} // the remittance by who wrote it
		for _, r := range w.remittances() {
			by[r["created_by"].(string)] = "/remittances/" + r["id"].(string)
		}
		if len(by) != 3 || by[fid] == "" {
			t.Fatalf("the remittances by writer: %v", by)
		}
		try := func(method, path, body string) (int, string) {
			t.Helper()
			code, _, b := w.as("ann:person", method, path, body, "If-Match", w.etag(path))
			var out struct{ Row string }
			_ = json.Unmarshal([]byte(b), &out)
			return code, out.Row
		}
		if code, row := try("PATCH", by[fid], `{"amount":3}`); code != 403 || row != "run-frozen" {
			t.Errorf("a patch of the run's remittance: %d %q, want 403 run-frozen", code, row)
		}
		if code, row := try("DELETE", by[fid], ""); code != 403 || row != "run-kept" {
			t.Errorf("a delete of the run's remittance: %d %q, want 403 run-kept", code, row)
		}
		for _, who := range []string{"svc", "ann"} {
			if code, row := try("PATCH", by[who], `{"amount":3}`); code != 200 {
				t.Errorf("a patch of %s's remittance: %d %q, want 200", who, code, row)
			}
			if code, row := try("DELETE", by[who], ""); code != 204 {
				t.Errorf("a delete of %s's remittance: %d %q, want 204", who, code, row)
			}
		}
	})
}

// ---- flows ----

// flowResources are the seven resources the flow engine keeps its records in, by name.
var flowResources = []string{"flow", "flow_version", "flow_run", "flow_step", "flow_wait", "flow_scan", "flow_task"}

// withOpenFlowRules opens the named flow resources (all seven when none is named) to every request: an allow-all table each, put beside the
// seed the options before it gave.
func withOpenFlowRules(names ...string) Option {
	if len(names) == 0 {
		names = flowResources
	}
	return func(c *config) {
		var ts []map[string]any
		for _, r := range names {
			ts = append(ts, map[string]any{"name": "allow-" + r, "resource": r, "table": tableOf("[" + allowRow + "]")})
		}
		b, _ := json.Marshal(ts)
		FixtureTables(b)(c)
	}
}

// asAnn makes every request of a test app come from the person ann: the hooks of core's rows ask the rules about an actor.
var asAnn = WithMiddleware(func(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r.WithContext(model.WithActor(r.Context(), model.Actor{ID: "ann", Kind: KindPerson})))
	})
})

// TestASettlerFitsTheStepRow: the step row records who settled it as the run records who started it: settled_by is as wide as started_by (an
// actor id; an OpenID subject is at most 255 characters), and settled_kind, 40 characters in the OpenAPI document, holds every kind of principal.
func TestASettlerFitsTheStepRow(t *testing.T) {
	t.Parallel()
	width := func(fs []Field, name string) int {
		t.Helper()
		for _, f := range fs {
			if m, _, err := f.build(); err == nil && m.Name == name {
				return m.MaxLength
			}
		}
		t.Fatalf("no field %s", name)
		return 0
	}
	by, started, kind := width(flowStep{}.Fields(), fl.FieldSettledBy), width(flowRun{}.Fields(), "started_by"), width(flowStep{}.Fields(), fl.FieldSettledKind)
	if by != started || by != 255 || kind != 40 {
		t.Errorf("settled_by %d, started_by %d, settled_kind %d; want 255, 255, 40", by, started, kind)
	}
	for _, k := range []model.Kind{model.KindPerson, model.KindAgent, model.KindService} {
		if len(k) > kind {
			t.Errorf("the kind %s does not fit settled_kind", k)
		}
	}
}

// TestFlowResourcesClosed: the seven flow resources are core's, and with no table in force every road to them is 403, whichever the method.
func TestFlowResourcesClosed(t *testing.T) {
	t.Parallel()
	_, ts := postgresApp(t, []Interface{Bare{}})
	id := "5b7c0f0e-3a0e-4f35-9d1a-0d6a3a4f9a11"
	for plural, c := range map[string]struct {
		moves []string
		body  string
	}{
		"flows":         {[]string{"activate"}, `{"name":"a"}`},
		"flow_versions": {nil, `{"flow_id":"` + id + `","definition":{}}`},
		"flow_runs":     {[]string{"retry", "pause", "resume", "compensate", "terminate", "settle"}, `{"flow_id":"` + id + `","flow_version_id":"` + id + `"}`},
		"flow_steps":    {nil, `{"flow_run_id":"` + id + `","node":"n","try":1,` + decidedNow + `}`},
		"flow_waits":    {nil, `{"flow_run_id":"` + id + `","node":"w","try":1,"resource":"wicket","record_id":"` + id + `","until":{},"deadline":"2026-12-07T00:00:00Z","deadline_kind":"duration",` + decidedNow + `}`},
		"flow_scans":    {nil, `{"flow_version_id":"` + id + `"}`},
		"flow_tasks":    {nil, `{"flow_id":"` + id + `","schedule_started_at":"2026-12-07T00:00:00Z","due_at":"2026-12-07T01:00:00Z"}`},
	} {
		moves := c.moves
		roads := []struct{ method, path, body string }{
			{"GET", "/" + plural, ""}, {"GET", "/" + plural + "/" + id, ""}, {"POST", "/" + plural, c.body}, {"PUT", "/" + plural + "/" + id, c.body},
			{"PATCH", "/" + plural + "/" + id, `{"node":"a"}`}, {"DELETE", "/" + plural + "/" + id, ""}, {"POST", "/" + plural + "/" + id + "/restore", ""},
		}
		for _, m := range moves {
			roads = append(roads, struct{ method, path, body string }{"POST", "/" + plural + "/" + id + "/" + m, ""})
		}
		for _, r := range roads {
			h := []string{"If-Match", `"1"`}
			if r.method == "PATCH" {
				h = append(h, "Content-Type", "application/merge-patch+json")
			}
			code, _, body := hdo(t, r.method, ts.URL+r.path, r.body, h...)
			// a road to a record that is not there may answer 404 (no table can have made one), never a record
			byID := strings.Contains(r.path, id) && r.method != "GET"
			// an immutable version has no road to write it: the method is not taken
			noRoad := (plural == "flow_versions" || plural == "flow_tasks") && (r.method == "PUT" || r.method == "PATCH") && code == 405
			if code != 403 && !noRoad && (!byID || code != 404) || strings.Contains(body, `"id":"`) {
				t.Errorf("%s %s: %d %.200s, want 403", r.method, r.path, code, body)
			}
		}
	}
}

// policy_test.go pins the immutable version and the activate of the parent, for decisions and for flows.

// apiReq is one request through the api of a handler; it returns the status, the headers and the body.
func apiReq(ctx context.Context, api http.Handler, method, path, body string, h ...string) (int, http.Header, string) {
	req := httptest.NewRequestWithContext(ctx, method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	for i := 0; i < len(h); i += 2 {
		req.Header.Set(h[i], h[i+1])
	}
	w := httptest.NewRecorder()
	api.ServeHTTP(w, req)
	return w.Code, w.Header(), w.Body.String()
}

// flowFixture makes a flow and a version of it, as ann.
func flowFixture(t *testing.T, base, name string) (flow, version string) {
	t.Helper()
	made := func(path, body string) string {
		code, _, b := hdo(t, "POST", base+path, body)
		var r struct{ ID string }
		if err := json.Unmarshal([]byte(b), &r); code != 201 || err != nil {
			t.Fatalf("POST %s: %d %s", path, code, b)
		}
		return r.ID
	}
	flow = made("/flows", `{"name":"`+name+`"}`)
	return flow, made("/flow_versions", `{"flow_id":"`+flow+`","definition":{"steps":[{"stepId":"d","delay":"1h"}]}}`)
}

// engineApp serves an App with the five flow resources open to every request, calls setup with its address, and runs one handler of each
// name in names, one after another, once each, on the first write of a Wicket, with its own api; it returns once all have run.
func engineApp(t *testing.T, mk appMaker, names []string, setup func(base string), handlers map[string]func(ctx context.Context, api http.Handler)) *httptest.Server {
	t.Helper()
	var opts []Option
	var wg sync.WaitGroup
	var prev chan struct{}
	tuneOf(t).FlowStopped.Store(true) // these tests write the rows of a run themselves; core's own handler z0_flow would drive them
	t.Cleanup(func() { tuneOf(t).FlowStopped.Store(false) })
	for _, n := range names {
		if n == fl.HandlerName { // core's handler is registered by the app: its api is the one that runs below, last
			continue
		}
		wg.Add(1)
		var once sync.Once
		wait, done := prev, make(chan struct{})
		prev = done
		opts = append(opts, withHandler(Handler{Name: n, Resources: []string{"wicket"}, Func: func(ctx context.Context, api http.Handler, _ Event) error {
			once.Do(func() {
				if wait != nil {
					<-wait
				}
				handlers[n](ctx, api)
				close(done)
				wg.Done()
			})
			return nil
		}}))
	}
	app, ts := mk(t, []Interface{Wicket{}}, append(append([]Option{withTuning(tuneOf(t))}, opts...), withOpenFlowRules(), asAnn)...)
	setup(ts.URL)
	if c, b := send(t, "POST", ts.URL+"/wickets", `{"title":"wake"}`, ""); c != 201 {
		t.Fatalf("%d %s", c, b)
	}
	ok := make(chan struct{})
	go func() { wg.Wait(); close(ok) }()
	select {
	case <-ok:
	case <-time.After(pgtest.Patience):
		t.Fatal("the handlers did not run")
	}
	if f := handlers[fl.HandlerName]; slices.Contains(names, fl.HandlerName) {
		f(app.carry(t.Context()), app.engineAPI)
	}
	return ts
}

// TestFlowRunsEngineOnly: a run, a step and a wait are written by the handler z0_flow through its api and by nobody else: not a client, not
// another handler, not that handler without the mark (WithoutInternal). A client's move of a run is a patch of its status and nothing else.
func TestFlowRunsEngineOnly(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		var fid, vid string
		const target = "7c9e6679-7425-40de-944b-e07fc1f90ae7"
		var run, step, wait string
		got := map[string]int{}
		var mu sync.Mutex
		note := func(k string, c int) { mu.Lock(); got[k] = c; mu.Unlock() }
		body := func(rid string) map[string]string {
			return map[string]string{
				"flow_runs":  `{"flow_id":"` + fid + `","flow_version_id":"` + vid + `","trigger_key":"k-` + rid + `"}`,
				"flow_steps": `{"flow_run_id":"` + rid + `","node":"n","try":1,` + decidedNow + `}`,
				"flow_waits": `{"flow_run_id":"` + rid + `","node":"w","try":1,"resource":"wicket","record_id":"` + target + `","until":{"field":"title","eq":"x"},"deadline":"2026-12-07T00:00:00Z","deadline_kind":"duration",` + decidedNow + `}`,
			}
		}
		id := func(b string) string { var r struct{ ID string }; _ = json.Unmarshal([]byte(b), &r); return r.ID }
		ts := engineApp(t, mk, []string{"other", "z0_flow"}, func(base string) { fid, vid = flowFixture(t, base, "engine") }, map[string]func(context.Context, http.Handler){
			"other": func(ctx context.Context, api http.Handler) { // an Internal request of another handler: refused
				for _, p := range []string{"flow_runs", "flow_steps", "flow_waits"} {
					c, _, _ := apiReq(ctx, api, "POST", "/"+p, body("5b7c0f0e-3a0e-4f35-9d1a-0d6a3a4f9a11")[p])
					note("other "+p, c)
				}
			},
			"z0_flow": func(ctx context.Context, api http.Handler) {
				c, _, b := apiReq(ctx, api, "POST", "/flow_runs", body("")["flow_runs"])
				note("engine flow_runs", c)
				run = id(b)
				c, _, b = apiReq(ctx, api, "POST", "/flow_steps", body(run)["flow_steps"])
				note("engine flow_steps", c)
				step = id(b)
				c, _, b = apiReq(ctx, api, "POST", "/flow_waits", body(run)["flow_waits"])
				note("engine flow_waits", c)
				wait = id(b)
				c, _, _ = apiReq(WithAuthority(ctx, As(Principal{})), api, "POST", "/flow_runs", body("")["flow_runs"])
				note("unmarked", c)
			},
		})
		for _, k := range []string{"engine flow_runs", "engine flow_steps"} {
			if got[k] != 201 {
				t.Errorf("%s: %d, want 201", k, got[k])
			}
		}
		// the engine's wait is judged by the Hook of the wait: the node of this fixture is no wait step of its version, so the create is refused as one
		// of a wait that is not there; the waits the engine does make are in flow_wait_test.go
		if got["engine flow_waits"] != 422 {
			t.Errorf("engine flow_waits: %d, want 422 (not_a_wait)", got["engine flow_waits"])
		}
		for _, k := range []string{"other flow_runs", "other flow_steps", "other flow_waits", "unmarked"} {
			if got[k] < 400 || got[k] >= 500 {
				t.Errorf("%s: %d, want a refusal", k, got[k])
			}
		}
		// a client creates, patches and deletes none of them
		for p, rid := range map[string]string{"flow_runs": run, "flow_steps": step, "flow_waits": wait} {
			if code, _, b := hdo(t, "POST", ts.URL+"/"+p, body(run)[p]); code < 400 || code >= 500 {
				t.Errorf("a client created %s: %d %s", p, code, b)
			}
			_, h, _ := hdo(t, "GET", ts.URL+"/"+p+"/"+rid, "")
			for _, r := range []struct{ method, body string }{{"PATCH", `{"node":"x"}`}, {"DELETE", ""}} {
				path := "/" + p + "/" + rid
				if code, _, b := hdo(t, r.method, ts.URL+path, r.body, "If-Match", h.Get("ETag"), "Content-Type", "application/merge-patch+json"); code < 400 || code >= 500 {
					t.Errorf("a client made %s %s: %d %s", r.method, path, code, b)
				}
			}
		}
		_, h, _ := hdo(t, "GET", ts.URL+"/flow_runs/"+run, "")
		patch := func(body string) int {
			code, _, _ := hdo(t, "PATCH", ts.URL+"/flow_runs/"+run, body, "If-Match", h.Get("ETag"), "Content-Type", "application/merge-patch+json")
			return code
		}
		if code := patch(`{"status":"completed"}`); code < 400 || code >= 500 {
			t.Errorf("a client ended a run: %d (no move leads there)", code)
		}
		if code := patch(`{"status":"paused","node":"x"}`); code < 400 || code >= 500 {
			t.Errorf("a client paused a run and changed its node: %d", code)
		}
		if code, _, b := hdo(t, "POST", ts.URL+"/flow_runs/"+run+"/pause", "", "If-Match", h.Get("ETag")); code != 200 || !strings.Contains(b, `"status":"paused"`) {
			t.Errorf("the move pause: %d %s", code, b)
		}
	})
}

// TestOneLiveRunIndex: a flow has one live run (running, paused, incident or compensating) for a record, among the runs that ask for it; a
// run that is done frees the slot; with the flag off, or for another flow, there is no limit. The second is the 409 unique_conflict of the
// index of PostgreSQL (the partial index).
func TestOneLiveRunIndex(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		const rec1, rec2 = "7c9e6679-7425-40de-944b-e07fc1f90ae7", "9f1c2d3e-4a5b-4c6d-8e7f-0a1b2c3d4e5f"
		got := map[string]string{}
		var fa, va, fb, vb, fc, vc string
		engineApp(t, mk, []string{fl.HandlerName}, func(base string) {
			fa, va = flowFixture(t, base, "one")
			fb, vb = flowFixture(t, base, "two")
			code, _, b := hdo(t, "POST", base+"/flows", `{"name":"three","one_run_per_record":false}`) // the option is the flow's: the body of a run cannot turn it off
			var f struct{ ID string }
			if err := json.Unmarshal([]byte(b), &f); code != 201 || err != nil {
				t.Fatalf("POST /flows: %d %s", code, b)
			}
			fc = f.ID
			code, _, b = hdo(t, "POST", base+"/flow_versions", `{"flow_id":"`+fc+`","definition":{"steps":[{"stepId":"d","delay":"1h"}]}}`)
			if err := json.Unmarshal([]byte(b), &f); code != 201 || err != nil {
				t.Fatalf("POST /flow_versions: %d %s", code, b)
			}
			vc = f.ID
		}, map[string]func(context.Context, http.Handler){
			fl.HandlerName: func(ctx context.Context, api http.Handler) {
				create := func(key, flow, version, rec string, one bool) (string, string) {
					flag := "false"
					if one {
						flag = "true"
					}
					c, _, b := apiReq(ctx, api, "POST", "/flow_runs", `{"flow_id":"`+flow+`","flow_version_id":"`+version+`","record_id":"`+rec+`","one_run_per_record":`+flag+`,"trigger_key":"`+key+`"}`)
					var r struct{ ID, Code string }
					_ = json.Unmarshal([]byte(b), &r)
					got[key] = http.StatusText(c)
					if c == 201 {
						got[key] = "201"
					}
					if c == 409 {
						got[key] = "409 " + r.Code
					}
					return r.ID, got[key]
				}
				setStatus := func(id, status string) {
					_, h, _ := apiReq(ctx, api, "GET", "/flow_runs/"+id, "")
					if c, _, b := apiReq(ctx, api, "PATCH", "/flow_runs/"+id, `{"status":"`+status+`"}`, "If-Match", h.Get("ETag"), "Content-Type", "application/merge-patch+json"); c != 200 {
						t.Errorf("status %s: %d %s", status, c, b)
					}
				}
				first, _ := create("a1", fa, va, rec1, true)
				create("a2", fa, va, rec1, true)  // the second live run of one (flow, record): 409
				create("b1", fb, vb, rec1, true)  // another flow, the same record
				create("c1", fc, vc, rec2, false) // the flow's option is off:
				create("c2", fc, vc, rec2, false) // no limit
				setStatus(first, fl.RunPaused)
				create("a3", fa, va, rec1, true) // a paused run is live
				setStatus(first, fl.RunIncident)
				create("a4", fa, va, rec1, true) // so is an incident
				setStatus(first, fl.RunCompleted)
				create("a5", fa, va, rec1, true) // a done run frees the slot
				create("a6", fa, va, rec1, true) // and the new one holds it
			},
		})
		want := map[string]string{"a1": "201", "a2": "409 unique_conflict", "b1": "201", "c1": "201", "c2": "201", "a3": "409 unique_conflict", "a4": "409 unique_conflict", "a5": "201", "a6": "409 unique_conflict"}
		for k, w := range want {
			if got[k] != w {
				t.Errorf("run %s: %q, want %q", k, got[k], w)
			}
		}
	})
}

// TestOnePerRecordDefault: a flow asks for one live run per record unless it says otherwise (the column is TRUE at its creation), and the option
// changes only while no run of the flow is live (running, paused, incident or compensating); a run that is done frees it.
func TestOnePerRecordDefault(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		var base, fid, vid string
		got := map[string]string{}
		engineApp(t, mk, []string{fl.HandlerName}, func(b string) { base = b; fid, vid = flowFixture(t, b, "opt") }, map[string]func(context.Context, http.Handler){
			fl.HandlerName: func(ctx context.Context, api http.Handler) {
				_, _, b := apiReq(ctx, api, "GET", "/flows/"+fid, "")
				var f struct {
					One bool `json:"one_run_per_record"`
				}
				_ = json.Unmarshal([]byte(b), &f)
				got["default"] = strconv.FormatBool(f.One)
				set := func(key string, on bool) { // a request of ann: no code writes a flow, the engine's neither
					_, h, _ := hdo(t, "GET", base+"/flows/"+fid, "")
					c, _, b := hdo(t, "PATCH", base+"/flows/"+fid, `{"one_run_per_record":`+strconv.FormatBool(on)+`}`, "If-Match", h.Get("ETag"), "Content-Type", "application/merge-patch+json")
					got[key] = strconv.Itoa(c)
					if c == 422 && strings.Contains(b, "run_live") {
						got[key] = "run_live"
					}
				}
				set("off, no run", false)
				set("on again", true)
				_, _, b = apiReq(ctx, api, "POST", "/flow_runs", `{"flow_id":"`+fid+`","flow_version_id":"`+vid+`","record_id":"7c9e6679-7425-40de-944b-e07fc1f90ae7","one_run_per_record":true,"trigger_key":"r1"}`)
				var r struct{ ID string }
				_ = json.Unmarshal([]byte(b), &r)
				for _, s := range []string{"", fl.RunPaused, fl.RunIncident} {
					if s != "" {
						_, h, _ := apiReq(ctx, api, "GET", "/flow_runs/"+r.ID, "")
						apiReq(ctx, api, "PATCH", "/flow_runs/"+r.ID, `{"status":"`+s+`"}`, "If-Match", h.Get("ETag"), "Content-Type", "application/merge-patch+json")
					}
					set("off while "+s, false)
				}
				_, h, _ := apiReq(ctx, api, "GET", "/flow_runs/"+r.ID, "")
				apiReq(ctx, api, "PATCH", "/flow_runs/"+r.ID, `{"status":"completed"}`, "If-Match", h.Get("ETag"), "Content-Type", "application/merge-patch+json")
				set("off after done", false)
			},
		})
		want := map[string]string{"default": "true", "off, no run": "200", "on again": "200", "off while ": "run_live", "off while paused": "run_live", "off while incident": "run_live", "off after done": "200"}
		for k, w := range want {
			if got[k] != w {
				t.Errorf("%s: %q, want %q", k, got[k], w)
			}
		}
	})
}

// ---- the marks of the actions of a run ----

// What undoes a run or ends it for good asks the person first; what lets it go on does not.
func TestWhatUndoesOrEndsARunIsHighImpact(t *testing.T) {
	t.Parallel()
	ops, err := Operations([]Interface{Purchase{}})
	if err != nil {
		t.Fatal(err)
	}
	for action, want := range map[string]Effect{fl.ActionCompensate: EffectHighImpact, fl.ActionTerminate: EffectHighImpact, fl.ActionRetry: EffectWrite, fl.ActionPause: EffectWrite, fl.ActionResume: EffectWrite, fl.ActionSettle: EffectWrite} {
		if got := mustOp(t, ops, action+"_flow_run").Effect; got != want {
			t.Errorf("%s of a run is %s, want %s", action, got, want)
		}
	}
}

// TestTheWordsOfAFlowAreFixed: the words docs/stability.md promises, by their letters and not by a constant of the code: the codes of an incident, the
// states of a run, the keys of the settings (a pin and a stored override name them) and the fields a client reads.
func TestTheWordsOfAFlowAreFixed(t *testing.T) {
	t.Parallel()
	for word, is := range map[string]string{
		"value": fl.IncidentValue, "wait_timeout": fl.IncidentWaitTimeout, "wait_deadline_invalid": fl.IncidentWaitDeadlineInvalid,
		"each_too_many": fl.IncidentEachTooMany, "each_too_large": fl.IncidentEachTooLarge, "nothing_to_undo": fl.IncidentNothingToUndo,
		"not_landed": fl.IncidentNotLanded, "outcome_unknown": fl.IncidentOutcomeUnknown,
		"running": fl.RunRunning, "paused": fl.RunPaused, "incident": fl.RunIncident, "compensating": fl.RunCompensating,
		"completed": fl.RunCompleted, "compensated": fl.RunCompensated, "terminated": fl.RunTerminated,
		"z0.flow.wait_timeout": flowWaitTimeout.Key, "z0.flow.wait_poll": flowWaitPoll.Key, "z0.flow.each_max": flowEachMax.Key,
	} {
		if is != word {
			t.Errorf("the word %q is %q now", word, is)
		}
	}
	want := map[string][]string{
		"flow":      {"name", "active_version_id", "one_run_per_record"},
		"flow_run":  {"flow_id", "flow_version_id", "one_run_per_record", "trigger_key", "record_id", "input", "status", "node", "incident_code", "started_by", "started_via", "due_at"},
		"flow_task": {"flow_id", "due_at"},
	}
	for _, r := range resourcesOf(t, Order{}) {
		for _, name := range want[r.Name] {
			if !slices.ContainsFunc(r.Fields, func(f model.Field) bool { return f.Name == name }) {
				t.Errorf("a %s has no field %q any more", r.Name, name)
			}
		}
		delete(want, r.Name)
	}
	if len(want) != 0 {
		t.Errorf("no resource of the flows: %v", want)
	}
}

// The answers kept by two calls must be JSON numbers even after the first
// call's result was stored and its numeric field read as a term.
func TestDecisionBridge(t *testing.T) {
	t.Parallel()
	boot := pgBoot(t, []Interface{Refund{}}, owned, withOpenFlowRules(), asAnnUnlessOwner, withOpenFlowRules("decision", "decision_version"))
	w, ts := boot()
	prices := w.make("/decisions", `{"name":"prices"}`)
	quote := w.make("/decisions", `{"name":"quote"}`)
	activateTable := func(id, table string, want int) string {
		t.Helper()
		v := w.make("/decision_versions", `{"decision_id":"`+id+`","table":`+table+`}`)
		_, h, _ := hdo(t, "GET", w.base+"/decisions/"+id, "")
		code, ans := w.call("POST", "/decisions/"+id+"/activate", `{"active_version_id":"`+v+`"}`, "If-Match", h.Get("ETag"))
		if code != want {
			t.Fatalf("activate: %d, %v", code, ans)
		}
		return v
	}
	const original = `{"hit":"FIRST","inputs":[{"name":"amount","type":"int"},{"name":"heads","type":"int"}],"outputs":[{"name":"per","type":"decimal"}],"default":{"per":0},"rows":[{"key":"r1","then":{"per":{"/":[{"ref":"$input.amount"},{"ref":"$input.heads"}]}}}]}`
	source := activateTable(prices, original, 200)
	const echo = `{"hit":"FIRST","inputs":[{"name":"price","type":"decimal"}],"outputs":[{"name":"received","type":"decimal"}],"default":{"received":0},"rows":[{"key":"r1","then":{"received":{"ref":"$input.price"}}}]}`
	target := activateTable(quote, echo, 200)
	t.Run("ComputeFeeSentTwice", func(t *testing.T) {
		fid, vid := w.flow("fees", defOf(
			`{"stepId":"fee","compute":{"total":{"round":[{"/":[105,2]},0]}}}`,
			`{"stepId":"one","operationId":"evaluate_decision","parameters":{"id":"quote"},"requestBody":{"inputs":{"price":"$steps.fee.total"}},"outputs":{"echo":"$response.body#/outputs/received"}}`,
			`{"stepId":"two","operationId":"evaluate_decision","parameters":{"id":"quote"},"requestBody":{"inputs":{"price":{"ref":"$steps.fee.total"}}},"outputs":{"echo":"$response.body#/outputs/received"}}`))
		run := w.start(fid, vid, "bob", "", "fees")
		if w.ends(run) != fl.RunCompleted || len(w.stepRows(run, "fee")) != 1 {
			t.Fatal(w.run(run), w.steps(run))
		}
		rows := w.steps(run)
		for _, id := range []string{"one", "two"} {
			if got := rows[id]["outcome"].(map[string]any)["ok"].(map[string]any)["echo"]; got != float64(52) {
				t.Fatal(rows)
			}
		}
	})
	const ask = `{"stepId":"ask","operationId":"evaluate_decision","parameters":{"id":"prices"},"requestBody":{"inputs":{"amount":21,"heads":2}},"outputs":{"price":"$response.body#/outputs/per"}}`
	flowID := w.make("/flows", `{"name":"check_prices"}`)
	save := func(step, term string, want int) string {
		t.Helper()
		code, ans := w.call("POST", "/flow_versions", `{"flow_id":"`+flowID+`","definition":{"steps":[`+step+`,{"stepId":"again","operationId":"evaluate_decision","parameters":{"id":"quote"},"requestBody":{"inputs":{"price":`+term+`}},"outputs":{"echo":"$response.body#/outputs/received"}}]}}`)
		if code != want {
			t.Fatalf("save: %d, %v", code, ans)
		}
		vid, _ := ans["id"].(string)
		return vid
	}
	const direct = `"$steps.ask.price"`
	cases := []struct{ term, want string }{
		{direct, "10.5"}, {`{"ref":"$steps.ask.price"}`, "10.5"}, {`{"+":[{"ref":"$steps.ask.price"},1]}`, "11.5"},
	}
	versions := make([]string, len(cases))
	for i, tc := range cases {
		versions[i] = save(ask, tc.term, 201)
	}
	w = restarted(t, w, ts, boot)
	for i, tc := range append(cases, cases[:2]...) {
		if i == len(cases) {
			target = activateTable(quote, strings.Replace(echo, `{"ref":"$input.price"}`, `{"+":[{"ref":"$input.price"},1]}`, 1), 200)
		}
		if i >= len(cases) {
			tc.want = "11.5"
		}
		id := w.start(flowID, versions[i%len(cases)], "bob", "", fmt.Sprintf("case-%d", i))
		if state := w.ends(id); state != "completed" {
			t.Fatalf("%s %s %v", tc.term, state, w.steps(id))
		}
		rows := w.steps(id)
		for _, s := range []struct{ step, key, want, version string }{{"ask", "price", "10.5", source}, {"again", "echo", tc.want, target}} {
			raw, _ := json.Marshal(rows[s.step]["outcome"])
			var outcome struct{ OK map[string]json.RawMessage }
			if err := json.Unmarshal(raw, &outcome); err != nil || string(outcome.OK[s.key]) != s.want || string(outcome.OK["version_id"]) != `"`+s.version+`"` {
				t.Fatalf("%s %s %s", tc.term, s.step, raw)
			}
		}
	}
	save(ask, `"10.5"`, 422)
	save(strings.Replace(ask, "outputs/per", "effect", 1), direct, 422)
	save(strings.Replace(ask, `"amount":21`, `"amount":10.5`, 1), direct, 422)
	v := save(ask, direct, 201)
	_, h, _ := hdo(t, "GET", w.base+"/flows/"+flowID, "")
	if code, m := w.call("POST", "/flows/"+flowID+"/activate", `{"active_version_id":"`+v+`"}`, "If-Match", h.Get("ETag")); code != 200 {
		t.Fatal(code, m)
	}
	activateTable(prices, strings.ReplaceAll(original, `"per"`, `"each"`), 422)
	newSource := activateTable(prices, strings.Replace(original, `{"/":[{"ref":"$input.amount"},{"ref":"$input.heads"}]}`, `7.5`, 1), 200)
	id := w.start(flowID, v, "bob", "", "changed-source")
	if state := w.ends(id); state != fl.RunCompleted {
		t.Fatal(state, w.steps(id))
	}
	rows := w.steps(id)
	if got := mustJSON(rows["ask"]["outcome"]); !strings.Contains(got, `"price":7.5`) || !strings.Contains(got, newSource) {
		t.Fatalf("changed version did not answer: %s", got)
	}
	if got := mustJSON(rows["again"]["outcome"]); !strings.Contains(got, `"echo":8.5`) {
		t.Fatal(got)
	}
	checkBadDecisionAnswers(t, w, flowID, v, prices, quote)
	if code, doc := w.call("DELETE", "/decisions/"+prices, "", "If-Match", w.etag("/decisions/"+prices)); code/100 == 2 {
		t.Fatal("deleted a required table", doc)
	}
}

// Damage one actual response between the judge and the driver. The next
// table must receive no request, even if it would reject the input itself.
func checkBadDecisionAnswers(t *testing.T, w *flowWorld, flowID, version, source, target string) {
	t.Helper()
	var changed, called atomic.Int32
	var fault atomic.Value
	tap(t, func(next http.Handler, wr http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/decisions/"+target+"/evaluate" {
			called.Add(1)
		}
		if r.URL.Path != "/decisions/"+source+"/evaluate" {
			next.ServeHTTP(wr, r)
			return
		}
		rec := httptest.NewRecorder()
		next.ServeHTTP(rec, r)
		var body map[string]any
		d := json.NewDecoder(rec.Body)
		d.UseNumber()
		if err := d.Decode(&body); err != nil {
			t.Error(err)
			wr.WriteHeader(500)
			return
		}
		values, _ := body["outputs"].(map[string]any)
		if values["per"] != json.Number("7.5") {
			t.Error("unexpected producer result", body)
			wr.WriteHeader(500)
			return
		}
		switch fault.Load() {
		case "missing":
			delete(values, "per")
		case "null":
			values["per"] = nil
		case "string":
			values["per"] = "10.5"
		case "mixed":
			body["effect"] = "allow"
		case "version":
			body["version_id"] = "d9d327ce-33b4-4a06-8955-61de6c5d9b72"
		}
		changed.Add(1)
		wr.Header().Set("Content-Type", "application/json")
		wr.WriteHeader(rec.Code)
		_ = json.NewEncoder(wr).Encode(body)
	})
	for i, what := range []string{"missing", "null", "string", "version", "mixed"} {
		fault.Store(what)
		id := w.start(flowID, version, "bob", "", "broken-"+what)
		if state := w.ends(id); state != fl.RunIncident {
			t.Fatalf("%s: %s %v", what, state, w.steps(id))
		}
		rows := w.steps(id)
		if changed.Load() != int32(i+1) || called.Load() != 0 || rows["again"] != nil || rows["ask"]["status"] != fl.StepFailed || !strings.Contains(mustJSON(rows["ask"]["outcome"]), `"code":"value"`) {
			t.Fatalf("%s: changed %d, called %d, steps %v", what, changed.Load(), called.Load(), rows)
		}
		w.mustMove(id, "terminate") // an incident still holds the record
	}
}

// A parked version protects its producer after the flow has moved on. Its
// stored answer is read with its own version and no second ask.
func TestDecisionBridgeAcrossWait(t *testing.T) {
	t.Parallel()

	quickPoll(t)
	// Only the owner can get a decision version. The run may evaluate
	// a decision, without gaining read access to its versions.
	asOwner := WithMiddleware(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(rw, r.WithContext(model.WithActor(r.Context(), model.Actor{ID: tableOwner, Kind: KindPerson})))
		})
	})
	boot := pgBoot(t, []Interface{Refund{}}, owned, withOpenFlowRules(), asOwner)
	w, ts := boot()
	activate(t, w.app, "", decision{}, `[{"key":"owners","when":{"field":"$actor.id","eq":"`+tableOwner+`"},"then":{"effect":"allow"}},{"key":"read","when":{"all":[{"field":"$request.kind","eq":"service"},{"field":"$request.action","in":["get","evaluate"]}]},"then":{"effect":"allow"}}]`)
	ask := w.make("/decisions", `{"name":"rate"}`)
	next := w.make("/decisions", `{"name":"result"}`)
	var calls, downstream atomic.Int32
	tap(t, func(nextHandler http.Handler, wr http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/decisions/" + ask + "/evaluate":
			calls.Add(1)
		case "/decisions/" + next + "/evaluate":
			downstream.Add(1)
		}
		nextHandler.ServeHTTP(wr, r)
	})
	save := func(id, table string) string {
		return w.make("/decision_versions", `{"decision_id":"`+id+`","table":`+table+`}`)
	}
	activate := func(id, vid string, want int) {
		t.Helper()
		code, doc := w.call("POST", "/decisions/"+id+"/activate", `{"active_version_id":"`+vid+`"}`, "If-Match", w.etag("/decisions/"+id))
		if code != want {
			t.Fatalf("activation: %d %v", code, doc)
		}
	}
	const offer = `{"hit":"FIRST","outputs":[{"name":"n","type":"decimal"}],"default":{"n":0},"rows":[{"key":"give","then":{"n":9007199254740993}}]}`
	old := save(ask, offer)
	activate(ask, old, 200)
	if status, _, _ := apiReq(w.app.carry(t.Context()), w.app.engineAPI, "GET", "/decision_versions/"+old, ""); status != 403 && status != 404 {
		t.Fatal("flow handler may read the table version", status)
	}
	dst := save(next, `{"hit":"FIRST","inputs":[{"name":"x","type":"decimal"}],"outputs":[{"name":"total","type":"decimal"}],"default":{"total":0},"rows":[{"key":"give","then":{"total":{"+":[{"ref":"$input.x"},1]}}}]}`)
	activate(next, dst, 200)
	const first = `{"stepId":"first","operationId":"evaluate_decision","parameters":{"id":"rate"},"requestBody":{"inputs":{}},"outputs":{"old":"$response.body#/outputs/n"}}`
	refund := w.refund(`{"amount":100}`)
	const again = `{"stepId":"again","operationId":"evaluate_decision","parameters":{"id":"result"},"requestBody":{"inputs":{"x":{"ref":"$steps.first.old"}}},"outputs":{"new":"$response.body#/outputs/total"}}`
	_, run := w.waitOn(`{"trigger":{"type":"refund.patch"},"steps":[`+first+`,{"stepId":"hold","wait":{"record":{"resource":"refund","id":"$input.id"},"until":`+paidUntil+`,"timeout":"1h"}},`+again+`]}`, refund)
	eventually(t, "the table has answered and the run has parked", func() bool {
		if w.run(run)["status"] == fl.RunIncident {
			t.Fatal(w.run(run), w.steps(run))
		}
		return w.waitStatus(run) == fl.WaitWaiting
	})
	changed := save(ask, strings.ReplaceAll(offer, `"n"`, `"per"`))
	activate(ask, changed, 422)
	replacement := save(ask, strings.Replace(offer, "9007199254740993", "9", 1))
	activate(ask, replacement, 200)
	w = restarted(t, w, ts, boot)
	w.pay(refund)
	if got := w.ends(run); got != fl.RunCompleted {
		t.Fatalf("after wait: %s %v", got, w.steps(run))
	}
	if calls.Load() != 1 || downstream.Load() != 1 {
		t.Fatal("calls across restart", calls.Load(), downstream.Load())
	}
	code, _, text := hdo(t, "GET", w.base+"/flow_steps?flow_run_id="+run, "")
	var page struct {
		Items []struct {
			Node    string
			Outcome struct{ OK map[string]json.RawMessage }
		}
	}
	if err := json.Unmarshal([]byte(text), &page); err != nil || code != 200 {
		t.Fatal(code, err)
	}
	want := map[string]struct{ key, number, version string }{"first": {"old", "9007199254740993", old}, "again": {"new", "9007199254740994", dst}}
	for _, row := range page.Items {
		if row.Node == "hold" {
			continue
		}
		check, found := want[row.Node]
		ok := row.Outcome.OK
		if !found || len(ok) != 3 || string(ok[check.key]) != check.number || string(ok["version_id"]) != strconv.Quote(check.version) || string(ok["row"]) != `"give"` {
			t.Fatal(row.Node, text)
		}
		delete(want, row.Node)
	}
	if len(want) != 0 {
		t.Fatal(want)
	}
	activate(ask, changed, 200)
}

// The flow has checked its interface but has not yet made its pointer
// visible. A concurrent change of declaration must not leave both active.
// Law: Expression.active_and_live
func TestDecisionBridgeConcurrentActivation(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		seen, release := make(chan struct{}), make(chan struct{})
		var once sync.Once
		resume := sync.OnceFunc(func() { close(release) })
		defer resume()
		hold := func() {
			once.Do(func() {
				close(seen)
				select {
				case <-release:
				case <-t.Context().Done():
				}
			})
		}
		barrier := WithMiddleware(func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == "POST" && strings.HasPrefix(r.URL.Path, "/flows/") && strings.HasSuffix(r.URL.Path, "/activate") {
					r = r.WithContext(fl.WithHold(r.Context(), hold))
				}
				next.ServeHTTP(w, r)
			})
		})
		w := newFlowWorld(t, mk, withOpenFlowRules("decision", "decision_version"), barrier)
		id := w.make("/decisions", `{"name":"offer"}`)
		put := func(column string) string {
			return w.make("/decision_versions", `{"decision_id":"`+id+`","table":{"hit":"FIRST","outputs":[{"name":"`+column+`","type":"decimal"}],"default":{"`+column+`":0},"rows":[{"key":"yes","then":{"`+column+`":1}}]}}`)
		}
		activate := func(v string) {
			t.Helper()
			code, doc := w.call("POST", "/decisions/"+id+"/activate", `{"active_version_id":"`+v+`"}`, "If-Match", w.etag("/decisions/"+id))
			if code != 200 {
				t.Fatalf("activate: %d %v", code, doc)
			}
		}
		activate(put("old"))
		changed := put("new")
		fid, vid := w.flow("asks", `{"steps":[{"stepId":"ask","operationId":"evaluate_decision","parameters":{"id":"offer"},"outputs":{"answer":"$response.body#/outputs/old"}}]}`)
		done := make(chan int, 1)
		tag := w.etag("/flows/" + fid)
		go func() {
			c, _ := w.call("POST", "/flows/"+fid+"/activate", `{"active_version_id":"`+vid+`"}`, "If-Match", tag)
			done <- c
		}()
		select {
		case <-seen:
		case c := <-done:
			t.Fatalf("flow activation did not stop at check: %d", c)
		case <-time.After(pgtest.Patience):
			t.Fatal("activation did not reach the barrier")
		}
		activate(changed)
		resume()
		select {
		case c := <-done:
			if c != 422 && c != 409 {
				t.Fatalf("flow activate: %d", c)
			}
		case <-time.After(pgtest.Patience):
			t.Fatal("activation did not finish")
		}
		if c, row := w.call("GET", "/flows/"+fid, ""); c != 200 || row["active_version_id"] != nil {
			t.Fatalf("both changes committed: %d %v", c, row)
		}
	})
}

// The declaration saved with a call grants no right to evaluate. A flow that
// could read the table before a wait must ask again when it wakes.
func TestDecisionBridgeRevokedDuringWait(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		quickPoll(t)
		w := newFlowWorld(t, mk, withOpenFlowRules("decision", "decision_version"))
		id := w.make("/decisions", `{"name":"rate"}`)
		v := w.make("/decision_versions", `{"decision_id":"`+id+`","table":{"hit":"FIRST","outputs":[{"name":"n","type":"decimal"}],"default":{"n":0},"rows":[{"key":"give","then":{"n":21}}]}}`)
		if code, doc := w.call("POST", "/decisions/"+id+"/activate", `{"active_version_id":"`+v+`"}`, "If-Match", w.etag("/decisions/"+id)); code != 200 {
			t.Fatal(code, doc)
		}
		const first = `{"stepId":"first","operationId":"evaluate_decision","parameters":{"id":"rate"},"requestBody":{"inputs":{}},"outputs":{"old":"$response.body#/outputs/n"}}`
		refund := w.refund(`{"amount":100}`)
		_, run := w.waitOn(`{"trigger":{"type":"refund.patch"},"steps":[`+first+`,{"stepId":"hold","wait":{"record":{"resource":"refund","id":"$input.id"},"until":`+paidUntil+`,"timeout":"1h"}},`+strings.Replace(first, "first", "second", 1)+`]}`, refund)
		eventually(t, "the first call has succeeded and the run has parked", func() bool { return w.waitStatus(run) == fl.WaitWaiting })
		activate(t, w.app, "", decision{}, denyAction("evaluate"))
		w.pay(refund)
		if state := w.ends(run); state != fl.RunIncident || statusOf(w, run, "first") != fl.StepCompleted || statusOf(w, run, "second") != fl.StepFailed {
			t.Fatalf("%s %v", state, w.steps(run))
		}
		out, _ := w.steps(run)["second"]["outcome"].(map[string]any)
		no, _ := out["no"].(map[string]any)
		if out["ok"] != nil || no["code"] != "not_allowed" {
			t.Fatalf("the second call: %v", out)
		}
	})
}

// Keep the final result small. Whether we can send it depends on the
// intermediate product, including a possible minus sign.
func TestExpressionEdges(t *testing.T) {
	t.Parallel()
	boot := pgBoot(t, []Interface{Refund{}}, owned, withOpenFlowRules(), asAnnUnlessOwner, withOpenFlowRules("decision", "decision_version"))
	w, _ := boot()
	id := w.make("/decisions", `{"name":"echo"}`)
	v := w.make("/decision_versions", `{"decision_id":"`+id+`","table":{"hit":"FIRST","inputs":[{"name":"n","type":"decimal"}],"outputs":[{"name":"row","type":"decimal"}],"default":{"row":0},"rows":[{"key":"line","then":{"row":{"ref":"$input.n"}}}]}}`)
	_, h, _ := hdo(t, "GET", w.base+"/decisions/"+id, "")
	if code, doc := w.call("POST", "/decisions/"+id+"/activate", `{"active_version_id":"`+v+`"}`, "If-Match", h.Get("ETag")); code != 200 {
		t.Fatal(code, doc)
	}
	fid := w.make("/flows", `{"name":"wide"}`)
	for _, tc := range []struct{ name, x, y, want string }{
		{"limit", "1e501", "1e501", fl.RunCompleted},
		{"wide", "1e501", "1e502", fl.RunIncident},
		{"negative", "-1e501", "1e501", fl.RunIncident},
	} {
		x := strings.ReplaceAll(tc.x, "1e501", "1"+strings.Repeat("0", 501))
		y := strings.ReplaceAll(strings.ReplaceAll(tc.y, "1e501", "1"+strings.Repeat("0", 501)), "1e502", "1"+strings.Repeat("0", 502))
		ver := w.make("/flow_versions", `{"flow_id":"`+fid+`","definition":{"steps":[
   {"stepId":"first","operationId":"evaluate_decision","parameters":{"id":"echo"},"requestBody":{"inputs":{"n":`+x+`}},"outputs":{"answer":"$response.body#/outputs/row"}},
   {"stepId":"again","operationId":"evaluate_decision","parameters":{"id":"echo"},"requestBody":{"inputs":{"n":{"/":[{"*":[{"ref":"$steps.first.answer"},`+y+`]},`+y+`]}}},"outputs":{"answer":"$response.body#/outputs/row"}}]}}`)
		run := w.start(fid, ver, "bob", "", "limit-"+tc.name)
		got := w.ends(run)
		t.Log(tc.name, got)
		if got != tc.want || statusOf(w, run, "first") != fl.StepCompleted {
			t.Fatalf("%s: %s %v", tc.name, got, w.steps(run))
		}
		// Read raw numbers. The generic test helper reads into float64.
		code, _, raw := hdo(t, "GET", w.base+"/flow_steps?flow_run_id="+run, "")
		var page struct {
			Items []struct {
				Node    string
				Outcome struct{ OK map[string]json.RawMessage }
			}
		}
		if err := json.Unmarshal([]byte(raw), &page); err != nil || code != 200 {
			t.Fatalf("%d: %v", code, err)
		}
		found := false
		for _, item := range page.Items {
			if item.Node != "first" {
				continue
			}
			found = true
			trace := item.Outcome.OK
			if string(trace["row"]) != `"line"` || string(trace["answer"]) != x || string(trace["version_id"]) != `"`+v+`"` {
				t.Fatalf("alias of row lost its value or trace: %s", raw)
			}
		}
		if !found {
			t.Fatal("missing source step")
		}
		if got == fl.RunIncident {
			w.incidentAt(run, fl.IncidentValue, "again")
			w.mustMove(run, "terminate")
		}
	}
}

// A trigger binds the source record, even if a table elsewhere has a named
// input with the same spelling. A reference in a request uses the slot.
func TestFlowInputSlot(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := termWorld(t, mk)
		fid, vid := w.flow("slot", `{"trigger":{"type":"booking.update"},"steps":[`+orderStep(`{"+":[{"ref":"$input.qty"},1]}`)+`]}`)
		w.grant(fid)
		run := w.startIn(map[string]any{"qty": 7}, fid, vid, "bob", "", "slot-qty")
		if got := w.ends(run); got != fl.RunCompleted {
			t.Fatal(got, w.steps(run))
		}
		rows := w.bookings()
		if len(rows) != 1 || rows[0]["qty"] != float64(8) {
			t.Fatal(rows)
		}
		t.Log("qty=7 became 8")
	})
}

// An intermediate may fit arithmetic but exceed the transfer limit. Refuse
// the projected result as a value, without leaving the source step active.
func TestDecisionBridgeTransferLimit(t *testing.T) {
	t.Parallel()
	boot := pgBoot(t, []Interface{Refund{}}, owned, withOpenFlowRules(), asAnnUnlessOwner, withOpenFlowRules("decision", "decision_version"))
	w, ts := boot()
	source := w.make("/decisions", `{"name":"product"}`)
	target := w.make("/decisions", `{"name":"receiver"}`)
	install := func(id, table string) {
		t.Helper()
		v := w.make("/decision_versions", `{"decision_id":"`+id+`","table":`+table+`}`)
		if status, m := w.call("POST", "/decisions/"+id+"/activate", `{"active_version_id":"`+v+`"}`, "If-Match", w.etag("/decisions/"+id)); status != 200 {
			t.Fatal(status, m)
		}
	}
	install(target, `{"hit":"FIRST","inputs":[{"name":"x","type":"decimal"}],"outputs":[{"name":"n","type":"decimal"}],"default":{"n":0},"rows":[{"key":"copy","then":{"n":{"ref":"$input.x"}}}]}`)
	var calls, received atomic.Int32
	tap(t, func(next http.Handler, rw http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/decisions/" + source + "/evaluate":
			calls.Add(1)
		case "/decisions/" + target + "/evaluate":
			received.Add(1)
		}
		next.ServeHTTP(rw, r)
	})
	product := func(a, b int) string {
		return `{"*":[1` + strings.Repeat("0", a) + `,1` + strings.Repeat("0", b) + `]}`
	}
	var failed string
	for _, tc := range []struct{ name, kind, term, want string }{
		{"smallest", "int", `{"+":[-9223372036854775807,-1]}`, "-9223372036854775808"},
		{"largest", "int", `{"+":[9223372036854775806,1]}`, "9223372036854775807"},
		{"fits", "decimal", product(500, 499), "1" + strings.Repeat("0", 999)},
		{"too_wide", "decimal", product(501, 501), ""},
	} {
		install(source, `{"hit":"FIRST","outputs":[{"name":"n","type":"`+tc.kind+`"}],"default":{"n":0},"rows":[{"key":"one","then":{"n":`+tc.term+`}}]}`)
		fid, vid := w.flow(tc.name, `{"steps":[{"stepId":"ask","operationId":"evaluate_decision","parameters":{"id":"product"},"requestBody":{"inputs":{}},"outputs":{"price":"$response.body#/outputs/n"}},{"stepId":"again","operationId":"evaluate_decision","parameters":{"id":"receiver"},"requestBody":{"inputs":{"x":"$steps.ask.price"}},"outputs":{"paid":"$response.body#/outputs/n"}}]}`)
		before, sent := calls.Load(), received.Load()
		run := w.start(fid, vid, "bob", "", tc.name)
		state := w.ends(run)
		if calls.Load() != before+1 {
			t.Fatal(tc.name, "source calls", calls.Load()-before)
		}
		if tc.want == "" {
			if state != fl.RunIncident || received.Load() != sent {
				t.Fatal(state, received.Load()-sent)
			}
			if r := w.run(run); r["incident_code"] != fl.IncidentValue || r["node"] != "ask" {
				t.Fatal(r)
			}
			failed = run
			continue
		}
		if state != fl.RunCompleted || received.Load() != sent+1 {
			t.Fatal(tc.name, state, w.run(run))
		}
		var got string
		if err := w.pool.QueryRow(t.Context(), `SELECT outcome->'ok'->>'paid' FROM flow_steps WHERE flow_run_id=$1 AND node='again'`, run).Scan(&got); err != nil || got != tc.want {
			t.Fatal(tc.name, err, got)
		}
	}
	w = restarted(t, w, ts, boot)
	if r := w.run(failed); r["status"] != fl.RunIncident || r["incident_code"] != fl.IncidentValue || r["node"] != "ask" {
		t.Fatal(r)
	}
	rows := w.steps(failed)
	if len(rows) != 1 || rows["ask"]["status"] != fl.StepFailed || calls.Load() != 4 || received.Load() != 3 {
		t.Fatal(rows, calls.Load(), received.Load())
	}
}

// A flow version which previously ran cannot be activated on a missing or
// changed declaration. The upgrade check must name it before any run starts.
func TestDecisionBridgeUpgradeCheck(t *testing.T) {
	t.Parallel()
	const table = `{"hit":"FIRST","outputs":[{"name":"n","type":"decimal"}],"default":{"n":0},"rows":[{"key":"one","then":{"n":1}}]}`
	const steps = `{"steps":[{"stepId":"ask","operationId":"evaluate_decision","parameters":{"id":"rate"},"requestBody":{"inputs":{}},"outputs":{"price":"$response.body#/outputs/n"}}]}`
	u, a := oldBuild(t, firstTableOf("umbrella", allowRow), firstTableOf("cloakroom", allowRow))
	if err := ownerAs(t, a, "ann", func(tx Tx) error {
		d, err := tx.Create("decision", map[string]any{"name": "rate"})
		if err != nil {
			return err
		}
		_, err = tx.Create("decision_version", map[string]any{"decision_id": d["id"], "table": defOfJSON(t, table)})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	decisionID := oneText(t, u, `SELECT id::text FROM decisions WHERE name='rate'`)
	activateBy(t, a, decisionID, oneText(t, u, `SELECT id::text FROM decision_versions WHERE decision_id='`+decisionID+`'`))
	var fid, vid string
	if err := ownerAs(t, a, "ann", func(tx Tx) error {
		f, err := tx.Create("flow", map[string]any{"name": "quotes"})
		if err != nil {
			return err
		}
		fid = f["id"].(string)
		v, err := tx.Create("flow_version", map[string]any{"flow_id": fid, "definition": defOfJSON(t, steps)})
		if err != nil {
			return err
		}
		vid = v["id"].(string)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := ownerAs(t, a, "ann", func(tx Tx) error {
		_, err := tx.Action("flow", fid, "activate", map[string]any{"active_version_id": vid})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	a.Close()
	version := oneText(t, u, `SELECT active_version_id::text FROM flows WHERE name='quotes'`)
	check := func(reason string) {
		t.Helper()
		code, found, errs := look(t, u, "ann", []Interface{Umbrella{}, Cloakroom{}, Harbour{}}, seedOf(harbourTable))
		if reason == "" {
			if code != 0 {
				t.Fatalf("%d: %v %s", code, found, errs)
			}
			return
		}
		if code != 1 {
			t.Fatalf("%d: %v %s", code, found, errs)
		}
		tells(t, found, version+"|/steps/0|"+reason)
	}
	check("")
	exec(t, u, `UPDATE flow_versions SET definition=jsonb_set(definition, '{steps,0,signature,revision}',to_jsonb(repeat('a',64)))`)
	check("incompatible_signature")
	exec(t, u, `UPDATE flow_versions SET definition=definition #- '{steps,0,signature}'`)
	check("missing_signature")
}

// A successful read of a deleted version is not evidence for replay.
func TestFlowAnswerNeedsALiveVersion(t *testing.T) {
	t.Parallel()
	if _, err := flowAnswerSource(t.Context(), model.NewID()); err == nil {
		t.Fatal("the reader needs the app of this run")
	}
	boot := pgBoot(t, []Interface{Refund{}}, owned, asTestActor, withOpenFlowRules("decision", "decision_version"))
	w, _ := boot()
	ctx := w.app.carry(t.Context())
	id := w.make("/decisions", `{"name":"rate"}`)
	vid := w.make("/decision_versions", `{"decision_id":"`+id+`","table":{"hit":"FIRST","outputs":[{"name":"n","type":"decimal"}],"rows":[{"key":"amount","then":{"n":7}}]}}`)
	if got, err := flowAnswerSource(ctx, vid); err != nil || got.Version != vid || got.Decision != id {
		t.Fatalf("live version: %+v, %v", got, err)
	}
	href := "/decision_versions/" + vid
	if code, doc := w.call("DELETE", href, "", "If-Match", w.etag(href)); code/100 != 2 {
		t.Fatalf("delete: %d %v", code, doc)
	}
	for _, old := range []string{vid, model.NewID()} {
		if got, err := flowAnswerSource(ctx, old); err != nil || got.Version != "" || got.Decision != "" {
			t.Errorf("unavailable version: %+v, %v", got, err)
		}
	}
}

func TestARecordProjectionKeepsNestedNulls(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := termWorld(t, mk)
		const makeRow = `{"stepId":"make","operationId":"create_booking","requestBody":{"qty":1,"meta":{"literal":{"n":0,"b":false,"s":"","nested":{"nil":null},"items":[]}}},"outputs":{"meta":"$response.body#/meta","due":"$response.body#/due"}}`
		run := w.runOf("snapshot", map[string]any{"amount": 1}, makeRow)
		if w.ends(run) != fl.RunCompleted {
			t.Fatalf("run failed: %v", w.steps(run))
		}
		if got := mustJSON(w.steps(run)["make"]["outcome"]); got != `{"ok":{"meta":{"b":false,"items":[],"n":0,"nested":{"nil":null},"s":""}}}` {
			t.Errorf("projection changed the JSON or supplied absent due: %s", got)
		}
	})
}

// ---- flow_branches ----

// flowRefusal is a definition that the save refuses, with the code and the place of each fault; the tests of the SDK read the same file.
type flowRefusal struct {
	Name       string
	Definition json.RawMessage
	Errors     []struct{ Code, Field string }
}

func flowRefusals(t *testing.T) (out []flowRefusal) {
	t.Helper()
	b, err := os.ReadFile("contrib/ui/web/packages/sdk/src/__fixtures__/flow-refusals.json")
	if err == nil {
		err = json.Unmarshal(b, &out)
	}
	if err != nil || len(out) < 5 {
		t.Fatalf("%d refusals: %v", len(out), err)
	}
	return out
}

// TestAReferenceThatCannotBeReadIsRefusedAlikeEverywhere: a version whose step reads the output of a branch that never ran with it, of a later step, of none, or
// a record that its trigger does not give is refused at the place of the reference, and one that reads a step that may be skipped is kept with a warning there:
// the same over REST, in a dry run of a batch and through MCP.
func TestAReferenceThatCannotBeReadIsRefusedAlikeEverywhere(t *testing.T) {
	t.Parallel()
	ts, save := definitionApp(t)
	_, plain := save(`{"steps":[{"stepId":"a","delay":"1h"}]}`)
	flow := flowOf(t, plain)
	cs := mcpSession(t, ts.URL+"/mcp")
	versions := hrefOf(t, cs, "/flow_versions")
	each := func(def string, check func(how, answer string)) {
		_, rest := save(def)
		check("REST", rest)
		body := `{"flow_id":"` + flow + `","definition":` + def + `}`
		_, _, batch := hdo(t, "POST", ts.URL+"/batch", `{"dry_run":true,"operations":[{"resource":"flow_versions","op":"create","body":`+body+`}]}`)
		check("a dry run", batch)
		var input map[string]any
		if err := json.Unmarshal([]byte(body), &input); err != nil {
			t.Fatal(err)
		}
		said, _ := tool(t, cs, "run", map[string]any{"href": versions, "control": "create", "input": input})
		check("MCP", said)
	}
	for _, c := range flowRefusals(t) {
		each(string(c.Definition), func(how, answer string) {
			if got := flowFaults(answer, "errors"); !slices.Equal(got, c.Errors) {
				t.Errorf("%s by %s: %v, want %v: %s", c.Name, how, got, c.Errors, answer)
			}
		})
	}
	each(`{`+onCreate+`"steps":[{"stepId":"a","when":{"field":"$input.amount","gt":100},"operationId":"create_payout","requestBody":{"refund_request_id":"$input.id","amount":1},"outputs":{"x":"$response.body#/amount"}},`+
		`{"stepId":"b","delay":"1h","end":{"field":"$steps.a.x","eq":1}}]}`, func(how, answer string) {
		if got := fmt.Sprint(flowFaults(answer, "warnings")); got != "[{step_may_be_skipped /definition/steps/1/end/field}]" {
			t.Errorf("the warnings by %s: %s: %s", how, got, answer)
		}
	})
}

// TestACaseNestsTwoLevelsWhereAnotherFollows: the `all` and the `not` that the later cases put around the condition of a case count among the four levels of a
// condition, so one of two levels is saved and one of three is too_deep at the second case, and is saved with an else alone.
func TestACaseNestsTwoLevelsWhereAnotherFollows(t *testing.T) {
	t.Parallel()
	_, save := definitionApp(t)
	const (
		x, y  = `{"field":"$input.amount","gt":1}`, `{"field":"$input.channel","eq":"web"}`
		two   = `{"all":[` + x + `,{"any":[` + x + `,` + y + `]}]}`
		three = `{"all":[` + x + `,{"any":[` + x + `,{"not":` + y + `}]}]}`
	)
	def := func(whens ...string) string {
		steps := make([]string, len(whens))
		for i, when := range whens {
			steps[i] = fmt.Sprintf(`{"stepId":"s%d","when":%s,"delay":"1h"}`, i, when)
		}
		return `{` + onCreate + `"steps":[` + strings.Join(steps, ",") + `]}`
	}
	elseIf := func(c string) string {
		return def(c, `{"all":[{"not":`+c+`},`+y+`]}`, `{"all":[{"not":`+c+`},{"not":`+y+`}]}`)
	}
	for name, d := range map[string]string{"two levels and another case": elseIf(two), "three and an else": def(three, `{"not":`+three+`}`)} {
		if code, body := save(d); code != 201 {
			t.Errorf("%s: %d %s", name, code, body)
		}
	}
	code, body := save(elseIf(three))
	refusedAt(t, code, body, "too_deep", "/definition/steps/1/when/all/0/not/all/1/any/1/not")
}

// TestASaveListsAHundredSkippedSteps: a version with 101 references to a step that may be skipped is saved, with the first 100 warnings.
func TestASaveListsAHundredSkippedSteps(t *testing.T) {
	t.Parallel()
	_, save := definitionApp(t)
	const read = `{"field":"$steps.a.x","gt":1}`
	steps := `{"stepId":"a","when":{"field":"$input.amount","gt":100},"operationId":"create_payout","requestBody":{"refund_request_id":"$input.id","amount":1},"outputs":{"x":"$response.body#/amount"}}`
	for i := range 51 {
		when := `{"all":[` + read + `,` + read + `]}`
		if i == 50 {
			when = read
		}
		steps += fmt.Sprintf(`,{"stepId":"b%d","when":%s,"delay":"1h"}`, i, when)
	}
	code, body := save(`{` + onCreate + `"steps":[` + steps + `]}`)
	if got := flowFaults(body, "warnings"); code != 201 || len(got) != 100 {
		t.Errorf("%d with %d warnings, want 201 with 100", code, len(got))
	}
}

// flowFaults are the code and the field of each entry of the first member so named in the answer, at any depth.
func flowFaults(answer, member string) (out []struct{ Code, Field string }) {
	i := strings.Index(answer, `"`+member+`":[`)
	if i < 0 {
		return nil
	}
	_ = json.NewDecoder(strings.NewReader(answer[i+len(member)+3:])).Decode(&out)
	return out
}

// TestTheFirstTrueCaseRuns: "if, else if, else" as the `when` of plain steps, c1, all[not c1, c2] and all[not c1, not c2]: with each of the two true, false or
// undetermined, the first case that is true runs and no other, whatever a later one is; where the answer hangs on one that is undetermined the run stops at
// that step with the code `when`, runs no else and writes nothing. So does a step whose condition is the not of one. It is the same after a restart, and after a
// retry that follows it.
func TestTheFirstTrueCaseRuns(t *testing.T) {
	t.Parallel()
	conds := map[byte]string{'T': `{"field":"$input.amount","gt":3}`, 'F': `{"field":"$input.amount","lt":3}`, 'U': `{"field":"$input.note","eq":"x"}`}
	boot := pgBoot(t, []Interface{Refund{}}, owned, withOpenFlowRules(), asAnnUnlessOwner)
	w, ts := boot()
	fid := w.make("/flows", `{"name":"cases"}`)
	w.rows(fid)
	type result struct{ name, run, stops string }
	var runs []result
	wrote := map[float64]bool{}
	start := func(name, want string, whens ...string) {
		first := float64(10 * (len(runs) + 1))
		defs := make([]string, len(whens))
		for i, when := range whens {
			defs[i] = fmt.Sprintf(`{"stepId":"s%d","when":%s,"operationId":"create_refund","requestBody":{"amount":%v}}`, i, when, first+float64(i))
		}
		defs = append(defs, fmt.Sprintf(`{"stepId":"after","operationId":"create_refund","requestBody":{"amount":%v}}`, first+9))
		vid := w.make("/flow_versions", `{"flow_id":"`+fid+`","definition":`+defT(defs...)+`}`)
		r := result{name: name, run: w.startIn(map[string]any{"amount": 5}, fid, vid, "bob", model.NewID(), "k-"+name)}
		if step, stops := strings.CutPrefix(want, "stops "); stops {
			r.stops = step
		} else {
			wrote[first+9] = true
			if want != "" {
				wrote[first+float64(want[1]-'0')] = true
			}
		}
		runs = append(runs, r)
	}
	for pair, want := range map[string]string{"TT": "s0", "TF": "s0", "TU": "s0", "FT": "s1", "FF": "s2", "FU": "stops s1", "UT": "stops s0", "UF": "stops s0", "UU": "stops s0"} {
		a, b := conds[pair[0]], conds[pair[1]]
		start(pair, want, a, `{"all":[{"not":`+a+`},`+b+`]}`, `{"all":[{"not":`+a+`},{"not":`+b+`}]}`)
	}
	for c, want := range map[byte]string{'T': "", 'F': "s0", 'U': "stops s0"} {
		start("not "+string(c), want, `{"not":`+conds[c]+`}`)
	}
	check := func(when string) {
		t.Helper()
		for _, r := range runs {
			if r.stops != "" {
				w.incidentAt(r.run, fl.IncidentWhen, r.stops)
			} else if status := w.ends(r.run); status != fl.RunCompleted {
				t.Errorf("%s, %s: %s %v", r.name, when, status, w.run(r.run))
			}
		}
		got := map[float64]bool{}
		_, page := w.call("GET", "/refunds?limit=100", "")
		items, _ := page["items"].([]any)
		for _, x := range items {
			got[x.(map[string]any)["amount"].(float64)] = true
		}
		if len(items) != len(wrote) || !maps.Equal(got, wrote) {
			t.Errorf("%s: %d were made, of %v, want %v", when, len(items), got, wrote)
		}
	}
	check("at first")
	w = restarted(t, w, ts, boot)
	check("after a restart")
	for _, r := range runs {
		if r.stops != "" && w.move(r.run, "retry") != 200 {
			t.Errorf("%s: no retry", r.name)
		}
	}
	check("after a retry")
}

// ---- compute ----

func TestComputeRestartTwoWorkers(t *testing.T) {
	t.Parallel()
	tuneOf(t).FlowStopped.Store(true)
	t.Cleanup(func() { tuneOf(t).FlowStopped.Store(false) })
	boot := pgBoot(t, []Interface{Refund{}}, owned, withOpenFlowRules(), asAnnUnlessOwner)
	w, ts := boot()
	fid, vid := w.flow("clock", defOf(`{"stepId":"stamp","compute":{"a":{"now":"0s"},"b":{"now":"0s"},"n":9007199254740993},"end":{"field":"$steps.stamp.a","eq":{"now":"0s"}}}`, reserve("late", 1)))
	id := w.start(fid, vid, "bob", "", "clock")
	d := decideWorld{w: w}
	drive := func(r *driver.Runner) (bool, error) { return false, r.Drive() }
	got := d.race(t, id, drive, drive)
	if got.firstErr != nil || got.secondErr != nil {
		t.Fatal(got)
	}
	w = restarted(t, w, ts, boot)
	rows := w.steps(id)
	if len(rows) != 1 || len(w.stepRows(id, "stamp")) != 1 || w.run(id)["status"] != fl.RunCompleted {
		t.Fatal(rows, w.run(id))
	}
	row := rows["stamp"]
	if row["sends"] != nil && row["sends"] != float64(0) {
		t.Fatal(row)
	}
	var ok struct {
		OK struct {
			A, B string
			N    json.Number
		}
	}
	_, _, raw := hdo(t, "GET", w.base+"/flow_steps/"+row["id"].(string), "")
	var step struct{ Outcome json.RawMessage }
	if json.Unmarshal([]byte(raw), &step) != nil || json.Unmarshal(step.Outcome, &ok) != nil || ok.OK.A != row["decided_at"] || ok.OK.A != ok.OK.B || ok.OK.N != "9007199254740993" {
		t.Fatal(raw)
	}
}

func TestComputeNullZeroFalseEmpty(t *testing.T) {
	t.Parallel()
	quickPoll(t)
	boot := pgBoot(t, []Interface{Refund{}}, owned, withOpenFlowRules(), asAnnUnlessOwner)
	w, ts := boot()
	rec := w.refund(`{"amount":1}`)
	_, run := w.waitOn(`{"trigger":{"type":"refund.patch"},"steps":[
 {"stepId":"a","compute":{"n":null,"z":0,"f":false,"s":"","d":{"/":[21,2]}}},
 {"stepId":"hold","wait":{"record":{"resource":"refund","id":"$input.id"},"until":`+paidUntil+`,"timeout":"1h"}},
 {"stepId":"direct","compute":{"n":"$steps.a.n","z":"$steps.a.z","f":"$steps.a.f","s":"$steps.a.s","d":"$steps.a.d"}},
 {"stepId":"term","compute":{"n":{"ref":"$steps.a.n"},"z":{"ref":"$steps.a.z"},"f":{"ref":"$steps.a.f"},"s":{"ref":"$steps.a.s"},"d":{"ref":"$steps.a.d"}}}
 ]}`, rec)
	eventually(t, "parked after computing", func() bool {
		if w.run(run)["status"] == fl.RunIncident {
			t.Fatal(w.steps(run))
		}
		return w.waitStatus(run) == fl.WaitWaiting
	})
	w = restarted(t, w, ts, boot)
	w.pay(rec)
	if state := w.ends(run); state != fl.RunCompleted {
		t.Fatal(state, w.steps(run))
	}
	rows := w.steps(run)
	for _, k := range []string{"a", "direct", "term"} {
		if got := mustJSON(rows[k]["outcome"]); got != `{"ok":{"d":10.5,"f":false,"n":null,"s":"","z":0}}` {
			t.Errorf("%s: %s", k, got)
		}
	}
}

func failedStep(t *testing.T, w *flowWorld, run, code, node string) {
	t.Helper()
	w.until(run, fl.RunIncident)
	if r := w.run(run); r["incident_code"] != code || r["node"] != node || w.steps(run)[node]["status"] != fl.StepFailed {
		t.Fatal(r, w.steps(run))
	}
}

func TestComputeAtomicValue(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		for name, term := range map[string]string{"divide": `{"/":[1,0]}`, "skipped": `"$steps.first.x"`, "nested": `{"ref":"$steps.first.x"}`} {
			fid, vid := w.flow(name, defT(`{"stepId":"first","when":{"field":"$input.amount","lt":0},"compute":{"x":1}}`,
				`{"stepId":"calc","compute":{"a":1,"wrong":`+term+`,"z":{"/":[2,0]}}}`, reserve("late", 5)))
			w.rows(fid)
			run := w.startIn(map[string]any{"amount": 1}, fid, vid, "bob", model.NewID(), name)
			failedStep(t, w, run, "value", "calc")
			rows := w.steps(run)
			if got := mustJSON(rows["calc"]["outcome"]); got != `{"no":{"cell":"wrong","code":"value"}}` || rows["late"] != nil || rows["first"]["status"] != fl.StepSkipped || len(w.refunds()) != 0 {
				t.Fatal(rows)
			}
		}
	})
}

func TestComputeEachUndo(t *testing.T) {
	t.Parallel()
	boot := pgBoot(t, []Interface{Refund{}, EachRow{}}, owned, withOpenFlowRules(), asAnnUnlessOwner)
	w, ts := boot()
	w.eachRows("b", 10, 20)
	run := w.eachRun(eachDef("b", `{"stepId":"copy","compute":{"n":{"ref":"$item.amount"}}},
 {"stepId":"mk","operationId":"create_refund","requestBody":{"amount":1},
 "compensate":{"operationId":"create_refund","requestBody":{"amount":"$steps.copy.n","note":"undo"}}}`, refused(w.paidRefund())), "items")
	failedStep(t, w, run, "invalid_record", "boom")
	w = restarted(t, w, ts, boot)
	want := snapAmounts(w, run)
	slices.Reverse(want)
	var mu sync.Mutex
	var made []int
	tap(t, func(next http.Handler, rw http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" && r.URL.Path == "/refunds" {
			var b struct{ Amount int }
			if err := json.Unmarshal([]byte(bodyOf(r)), &b); err != nil {
				t.Error(err)
			}
			mu.Lock()
			made = append(made, b.Amount)
			mu.Unlock()
		}
		next.ServeHTTP(rw, r)
	})
	w.mustMove(run, "compensate")
	w.until(run, fl.RunCompensated)
	mu.Lock()
	defer mu.Unlock()
	if len(want) != 2 || !slices.Equal(made, want) || len(fl.PlanOf(w.run(run))) != 2 {
		t.Fatal(made, want, w.steps(run))
	}
}

func TestComputeBrokenTable(t *testing.T) {
	t.Parallel()
	boot := pgBoot(t, []Interface{Refund{}}, owned, withOpenFlowRules(), asAnnUnlessOwner, withOpenFlowRules("decision", "decision_version"))
	w, _ := boot()
	table := w.make("/decisions", `{"name":"price"}`)
	v := w.make("/decision_versions", `{"decision_id":"`+table+`","table":{"hit":"FIRST","outputs":[{"name":"n","type":"decimal"}],"default":{"n":0},"rows":[{"key":"one","then":{"n":1}}]}}`)
	if c, b := w.call("POST", "/decisions/"+table+"/activate", `{"active_version_id":"`+v+`"}`, "If-Match", w.etag("/decisions/"+table)); c != 200 {
		t.Fatal(c, b)
	}
	fid, vid := w.flow("broken", defOf(`{"stepId":"ask","operationId":"evaluate_decision","parameters":{"id":"price"},"requestBody":{"inputs":{}},"outputs":{"price":"$response.body#/outputs/n"}}`, `{"stepId":"calc","compute":{"fee":{"+":[{"ref":"$steps.ask.price"},1]}}}`, reserve("late", 5)))
	tap(t, func(next http.Handler, rw http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/decisions/"+table+"/evaluate" {
			next.ServeHTTP(rw, r)
			return
		}
		rec := httptest.NewRecorder()
		next.ServeHTTP(rec, r)
		var body map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Error(err)
		}
		body["outputs"] = map[string]any{}
		rw.Header().Set("Content-Type", "application/json")
		rw.WriteHeader(rec.Code)
		_ = json.NewEncoder(rw).Encode(body)
	})
	run := w.start(fid, vid, "bob", "", "broken")
	failedStep(t, w, run, "value", "ask")
	rows := w.steps(run)
	if len(rows) != 1 || mustJSON(rows["ask"]["outcome"]) != `{"no":{"alias":"price","cell":"fee","code":"value"}}` {
		t.Fatal(rows)
	}
}

func TestRequirementOrigins(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := worldOf(t, mk, []Interface{Refund{}, RefundLine{}}, owned, withOpenFlowRules(), asTestActor)
		fid, vid := w.flow("origins", `{"trigger":{"type":"refund.patch"},"steps":[
 {"stepId":"a","operationId":"create_refund","requestBody":{"note":"one"}},
 {"stepId":"b","operationId":"create_refund","requestBody":{"note":"two"}},
 {"stepId":"e","each":{"operationId":"list_refunds"},"steps":[
 {"stepId":"sub","operationId":"create_refund_line","requestBody":{"refund_id":"$item.id"},"compensate":{"operationId":"delete_refund","parameters":{"id":"$item.id"}}}]},
 {"stepId":"w","wait":{"record":{"resource":"refund","id":"$input.id"},"until":`+paidUntil+`}}]}`)
		activate(t, w.app, "", Refund{}, `[`+peopleRow+`,{"key":"no-create","when":{"all":[{"field":"$actor.id","eq":"`+fid+`"},{"field":"$request.action","eq":"create"}]},"then":{"effect":"deny"}}]`)
		activate(t, w.app, "", RefundLine{}, "["+peopleRow+"]")
		path := "/flow_versions/" + vid + "/requirements"
		if c, _, hidden := w.as("ann", "POST", path, "{}"); c != 200 || strings.Count(hidden, "unseen") != 1 || strings.Contains(hidden, "sources") || strings.Contains(hidden, "no-create") {
			t.Fatal(c, hidden)
		}
		c, _, b := w.as(tableOwnerActor, "POST", path, "{}")
		var report struct {
			Requirements []struct {
				Phase, Resource, Operation, Row string
				Sources                         []struct {
					Step  string `json:"step_id"`
					Field string
				}
			}
		}
		if c != 200 || json.Unmarshal([]byte(b), &report) != nil {
			t.Fatal(c, b)
		}
		seen := map[string]bool{}
		for _, r := range report.Requirements {
			if len(r.Sources) == 0 {
				t.Error(b)
				break
			}
			if r.Operation == "create" && r.Resource == "refund" {
				if len(r.Sources) != 2 || r.Row != "no-create" {
					t.Error(b)
				}
			} else if r.Row != "" {
				t.Error(b)
			}
			for _, s := range r.Sources {
				seen[r.Phase+" "+r.Resource+" "+r.Operation+" "+s.Step+" "+s.Field] = true
			}
		}
		for _, want := range []string{"step refund create a /definition/steps/0/requestBody/note", "step refund create b /definition/steps/1/requestBody/note", "each refund list e /definition/steps/2/each/operationId", "step refund get sub /definition/steps/2/steps/0/requestBody/refund_id", "compensate refund_line delete sub /definition/steps/2/steps/0/compensate/operationId", "wait refund get w /definition/steps/3/wait/record/resource"} {
			if !seen[want] {
				t.Errorf("missing %s in %s", want, b)
			}
		}
	})
}

func TestComputeHiddenSource(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := worldOf(t, mk, []Interface{Refund{}}, owned, withOpenFlowRules(), asTestActor)
		activate(t, w.app, "", Refund{}, "["+peopleRow+"]")
		_, vid := w.flow("hidden", defT(`{"stepId":"copy","compute":{"n":{"ref":"$input.note"}}}`))
		path := "/flow_versions/" + vid
		c, _, warnings := w.as(tableOwnerActor, "GET", path, "")
		if c != 200 {
			t.Fatal(c, warnings)
		}
		if c, _, hidden := w.as("ann", "GET", path, ""); c != 200 || strings.Contains(hidden, "source_may_be_hidden") {
			t.Fatal(c, hidden)
		}
		if !strings.Contains(warnings, `"code":"source_may_be_hidden"`) || !strings.Contains(warnings, `"field":"/definition/steps/0/compute/n/ref"`) {
			t.Fatal(warnings)
		}
	})
}

func TestComputeWarningReplay(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := worldOf(t, mk, []Interface{Refund{}}, owned, withOpenFlowRules(), asTestActor)
		activate(t, w.app, "", Refund{}, "["+peopleRow+"]")
		fid := w.make("/flows", `{"name":"source"}`)
		body := `{"flow_id":"` + fid + `","definition":` + defT(`{"stepId":"copy","compute":{"n":"$input.note"}}`) + `}`
		save := func(warn bool) {
			t.Helper()
			c, _, b := w.as(tableOwnerActor, "POST", "/flow_versions", body, "Idempotency-Key", "save-source")
			if c != 201 || strings.Contains(b, "source_may_be_hidden") != warn {
				t.Fatal(c, b)
			}
		}
		save(true)
		activate(t, w.app, "", Refund{}, `[`+peopleRow+`,{"key":"read","when":{"field":"$actor.id","eq":"`+fid+`"},"then":{"effect":"allow"}}]`)
		save(false)
	})
}

func TestComputeIntegerCalls(t *testing.T) {
	t.Parallel()
	w := newFlowWorld(t, postgresApp)
	for i, cell := range []string{"5", "1e3", `{"+":[2,1]}`, "1.5"} {
		for j, ref := range []string{`"$steps.a.k"`, `{"ref":"$steps.a.k"}`} {
			name := fmt.Sprintf("number%d%d", i, j)
			fid, vid := w.flow(name, defOf(`{"stepId":"a","compute":{"k":`+cell+`}}`, `{"stepId":"make","operationId":"create_refund","requestBody":{"amount":`+ref+`},"outputs":{"n":"$response.body#/amount"}}`))
			w.rows(fid)
			run := w.start(fid, vid, "bob", "", name)
			status := w.ends(run)
			row := w.steps(run)["make"]
			if cell == "1.5" {
				if status != fl.RunIncident || !strings.Contains(mustJSON(row["outcome"]), `"status":400`) {
					t.Fatal(row)
				}
			} else if status != fl.RunCompleted || mustJSON(row["outcome"]) != []string{`{"ok":{"n":5}}`, `{"ok":{"n":1000}}`, `{"ok":{"n":3}}`}[i] {
				t.Fatal(status, row)
			}
		}
	}
}

// ---- flow_delivery ----

type deliveryCase struct {
	*flowWorld
	fid, vid string
	ev       Event
	due      time.Time
}

func deliveryFor(t *testing.T, mk appMaker, date bool) *deliveryCase {
	w := newAtWorld(t, mk)
	d := &deliveryCase{flowWorld: w, ev: Event{Actor: "ann", ID: model.NewID(), Op: OpPatch}}
	if date {
		fid, vid, began := w.atFlow("bill", "due_at", "")
		d.fid, d.vid, d.due = fid, vid, atDue(began, 0)
		d.ev.Resource, d.ev.Tags = "receipt", []string{"due:" + vid}
		d.ev.RecordID = w.invoice("due_at", d.due, "")
		w.quiet()
	} else {
		d.fid, d.vid = w.flow("bill", trigDef(`{"type":"refund.patch"}`, "1h"))
		w.rows(d.fid)
		w.activateVersion(d.vid)
		d.ev.Resource, d.ev.Tags = "refund", []string{"start:" + d.vid}
		d.ev.RecordID = w.make("/refunds", `{"amount":1}`)
	}
	return d
}

func (d *deliveryCase) deliverEvent(ctx context.Context, ev Event) error {
	return d.app.flow.Deliver(d.app.carry(ctx), d.app.engineAPI, ev)
}

func (d *deliveryCase) again() {
	d.t.Helper()
	if err := d.deliverEvent(d.t.Context(), d.ev); err != nil {
		d.t.Fatal(err)
	}
}

func (d *deliveryCase) first() {
	if d.due.IsZero() {
		d.again()
		return
	}
	d.setNow(d.due.Add(time.Hour))
	d.fired(d.vid)
}

func (d *deliveryCase) phase(status string) {
	d.t.Helper()
	if tag, err := d.pool.Exec(d.t.Context(), `UPDATE flow_runs SET status=$1 WHERE flow_id=$2`, status, d.fid); err != nil || tag.RowsAffected() != 1 {
		d.t.Fatalf("move to %s: %v %v", status, tag, err)
	}
}

func (d *deliveryCase) next() {
	d.ev.ID = model.NewID()
	if !d.due.IsZero() {
		d.due = d.due.Add(24 * time.Hour)
		d.patchInvoice(d.ev.RecordID, `{"due_at":"`+stored("due_at", d.due)+`"}`)
		d.quiet()
	}
}

func (d *deliveryCase) replay() {
	if !d.due.IsZero() {
		d.patchInvoice(d.ev.RecordID, `{"amount":9}`)
		d.quiet()
	}
	d.again()
}

func deliveries(t *testing.T, test func(*testing.T, *deliveryCase)) {
	t.Helper()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		for _, kind := range []string{"event", "date"} {
			t.Run(kind, func(t *testing.T) { test(t, deliveryFor(t, mk, kind == "date")) })
		}
	})
}

func TestFE051LiveStates(t *testing.T) {
	t.Parallel()
	deliveries(t, func(t *testing.T, d *deliveryCase) {
		d.first()
		d.waitRuns(d.fid, 1)
		for _, status := range []string{"running", "paused", "incident", "compensating"} {
			d.phase(status)
			d.next()
			d.first()
			if got := d.keys(d.fid); len(got) != 1 {
				t.Fatalf("%s did not block: %v", status, got)
			}
			d.phase("completed")
			d.replay()
			if got := d.keys(d.fid); len(got) != 1 {
				t.Fatalf("delivery skipped during %s started late: %v", status, got)
			}
		}
		path := "/flows/" + d.fid
		if c, _, b := hdo(t, "PATCH", d.base+path, `{"one_run_per_record":false}`, "If-Match", d.etag(path), "Content-Type", "application/merge-patch+json"); c != 200 {
			t.Fatal(c, b)
		}
		d.again()
		if got := d.keys(d.fid); len(got) != 1 {
			t.Fatal("late after limit off", got)
		}
		for range 2 {
			d.next()
			d.first()
		}
		if got := d.keys(d.fid); len(got) != 3 {
			t.Fatal("limit off", got)
		}
	})
}

func TestFE051Unread(t *testing.T) {
	t.Parallel()
	deliveries(t, func(t *testing.T, d *deliveryCase) {
		var res Interface = Refund{}
		if !d.due.IsZero() {
			res = Receipt{}
		}
		activate(t, d.app, "", res, invoiceRows(model.NewID()))
		d.first()
		d.check("unread", true)
		d.skips("unread")
		if got := d.keys(d.fid); len(got) != 0 {
			t.Fatal("started while denied", got)
		}
		activate(t, d.app, "", res, invoiceRows(d.fid))
		d.replay()
		if got := d.keys(d.fid); len(got) != 0 {
			t.Fatal("started after grant", got)
		}
	})
}

// deliveryStore stops a single worker at the boundary of the real transaction.
type deliveryStore struct {
	model.Store
	before   func() error
	after    error
	snapshot func(model.Tx) error
}

func (s deliveryStore) Do(ctx context.Context, fn func(model.Tx) error) error {
	err := s.Store.Do(ctx, func(tx model.Tx) error {
		if s.snapshot != nil {
			if err := s.snapshot(tx); err != nil {
				return err
			}
		}
		if err := fn(tx); err != nil {
			return err
		}
		return s.before()
	})
	if err != nil {
		return err
	}
	return s.after
}

func (d *deliveryCase) worker(before func() error, after error) error {
	return d.using(deliveryStore{Store: d.app.store, before: before, after: after})
}
func (d *deliveryCase) using(s deliveryStore) error {
	a := &App{store: s, peers: d.app.peers, marks: d.app.marks, snap: d.app.snap, flow: d.app.flow}
	return a.flow.Deliver(a.carry(d.t.Context()), d.app.engineAPI, d.ev)
}

func (d *deliveryCase) reach() {
	if !d.due.IsZero() {
		if _, err := d.pool.Exec(d.t.Context(), `UPDATE flow_scans SET scan_reach=$1 WHERE flow_version_id=$2`, d.due, d.vid); err != nil {
			d.t.Fatal(err)
		}
	}
}

func (d *deliveryCase) key() string {
	if !d.due.IsZero() {
		return model.DateDigest(d.fid, d.ev.RecordID, d.due)
	}
	return d.ev.ID + ":" + d.vid
}

func (d *deliveryCase) check(result string, details bool) {
	d.t.Helper()
	var got string
	var has bool
	err := d.pool.QueryRow(d.t.Context(), `SELECT result, decided_at IS NOT NULL OR version_id IS NOT NULL OR record_id IS NOT NULL OR run_id IS NOT NULL FROM z0_flow_triggers WHERE trigger_key=$1`, d.key()).Scan(&got, &has)
	if result == "" && errors.Is(err, pgx.ErrNoRows) {
		return
	}
	if err != nil || got != result || has != details {
		d.t.Fatalf("outcome %q details %t: %v, want %q details %t", got, has, err, result, details)
	}
}

func TestFE052Crash(t *testing.T) {
	t.Parallel()
	deliveries(t, func(t *testing.T, d *deliveryCase) {
		d.reach()
		if err := d.worker(func() error { return model.ErrOutcomeUnknown }, nil); !isDeliveryWait(err) || len(d.keys(d.fid)) != 0 {
			t.Fatalf("before commit: %v", err)
		}
		d.check("", false)
		if err := d.worker(func() error { return nil }, model.ErrOutcomeUnknown); !isDeliveryWait(err) || len(d.keys(d.fid)) != 1 {
			t.Fatalf("lost reply: %v", err)
		}
		d.check("started", true)
		d.again()
		d.next()
		d.reach()
		both := d.ev
		both.Tags = append(both.Tags, "start:"+model.NewID())
		if err := d.deliverEvent(t.Context(), both); err == nil {
			t.Fatal("acknowledged failed second tag")
		}
		d.check("live_run", true)
		d.phase("completed")
		if err := d.deliverEvent(t.Context(), both); err == nil || len(d.keys(d.fid)) != 1 {
			t.Fatalf("replay of two tags: %v", err)
		}
	})
}

func TestFE052OtherErrors(t *testing.T) {
	t.Parallel()
	deliveries(t, func(t *testing.T, d *deliveryCase) {
		d.reach()
		for _, fault := range []error{
			&model.Answer{Status: 429}, model.ErrTimeout, &model.Answer{Status: 409}, model.ErrContention,
			&pgconn.PgError{Code: "23505"}, &pgconn.PgError{Code: "23P01"}, &pgconn.PgError{Code: "08006"},
			&pgconn.PgError{Code: "53100"}, &pgconn.PgError{Code: "57014"}, &pgconn.PgError{Code: "58030"}, &pgconn.PgError{Code: "25006"}, &pgconn.PgError{Code: "55P03"},
			&pgconn.PgError{Severity: "FATAL"}, io.EOF, context.DeadlineExceeded, context.Canceled,
		} {
			tries := 0
			err := d.worker(func() error { tries++; return fault }, nil)
			if !isDeliveryWait(err) || len(d.keys(d.fid)) != 0 {
				t.Fatalf("acknowledged %v", fault)
			}
			if pe, ok := fault.(*pgconn.PgError); ok && (pe.Code == "23505" || pe.Code == "23P01") && tries != 2 {
				t.Fatalf("unique tried %d times", tries)
			}
			d.check("", false)
		}
		for _, fault := range []error{&model.Answer{Status: 400}, model.FieldError{Code: "invalid"}, &model.Refusal{}, &pgconn.PgError{Code: "23503"}, errors.New("invalid body")} {
			err := d.worker(func() error { return fault }, nil)
			if d.due.IsZero() && err != fault || !d.due.IsZero() && err != nil {
				t.Fatalf("permanent failure %v: %v", fault, err)
			}
			d.check("", false)
		}
		d.again()
		d.check("started", true)
	})
}

// A separate clock puts the message beyond the app runner's reach.
// Hold the scan row aside so Step claims just the delivery under test.
func TestFE052Pending(t *testing.T) {
	t.Parallel()
	deliveries(t, func(t *testing.T, d *deliveryCase) {
		d.reach()
		d.quiet()
		ctx := t.Context()
		hold, err := d.pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			if err := hold.Rollback(ctx); err != nil && !errors.Is(err, pgx.ErrTxClosed) {
				t.Error(err)
			}
		}()
		if _, err = hold.Exec(ctx, `SELECT id FROM z0_outbox WHERE status='pending' FOR UPDATE`); err != nil {
			t.Fatal(err)
		}
		now := time.Now().Add(24 * time.Hour)
		if _, err = d.pool.Exec(ctx, `INSERT INTO z0_outbox(id,handler,resource,record_id,op,actor,tags,version,created_at,status,attempts,due_at)
 VALUES ($1,'z0_flow',$2,$3,'patch','ann',$4,2,now(),'pending',0,$5)`, d.ev.ID, d.ev.Resource, d.ev.RecordID, d.ev.Tags, now); err != nil {
			t.Fatal(err)
		}
		for _, fault := range []error{&model.Answer{Status: 429}, model.ErrTimeout, &model.Answer{Status: 409}, &pgconn.PgError{Code: "23505"}} {
			r := outbox.New(d.app.store, fl.HandlerName, func(_ context.Context, m model.Message) error {
				return d.worker(func() error { return fault }, nil)
			})
			r.Now = func() time.Time { return now }
			if worked, err := r.Step(ctx); !worked || err != nil {
				t.Fatal(worked, err)
			}
			var status string
			var attempts int
			if err := d.pool.QueryRow(ctx, `SELECT status,attempts,due_at FROM z0_outbox WHERE id=$1`, d.ev.ID).Scan(&status, &attempts, &now); err != nil || status != "pending" || attempts != 0 {
				t.Fatalf("after %v: %s %d %v", fault, status, attempts, err)
			}
			d.check("", false)
		}
	})
}

// Start a competing delivery after the first worker has its snapshot.
func (d *deliveryCase) raceDelivery(compete func()) {
	d.t.Helper()
	held, release := make(chan struct{}), make(chan struct{})
	done := make(chan error, 1)
	var once sync.Once
	key := d.key()
	go func() {
		done <- d.using(deliveryStore{Store: d.app.store, before: func() error { return nil }, snapshot: func(tx model.Tx) error {
			if _, err := tx.(model.TriggerTx).TriggerDecided(key); err != nil {
				return err
			}
			once.Do(func() { close(held); <-release })
			return nil
		}})
	}()
	select {
	case <-held:
	case err := <-done:
		d.t.Fatalf("no transaction: %v", err)
	case <-time.After(pgtest.Patience):
		close(release)
		d.t.Fatal("no worker")
	}
	func() { defer close(release); compete() }()
	if err := <-done; err != nil {
		d.t.Fatal(err)
	}
}

func TestFE052TwoWorkers(t *testing.T) {
	t.Parallel()
	deliveries(t, func(t *testing.T, d *deliveryCase) {
		d.reach()
		d.raceDelivery(d.again)
		if len(d.keys(d.fid)) != 1 {
			t.Fatal("workers disagreed")
		}
		d.check("started", true)
		d.next()
		d.reach()
		d.raceDelivery(func() { d.phase("completed"); d.again() })
		d.check("started", true)
		if len(d.keys(d.fid)) != 2 {
			t.Fatal("the losing skip survived")
		}
	})
	onPostgres(t, func(t *testing.T, mk appMaker) {
		d := deliveryFor(t, mk, false)
		other := d.ev
		other.ID = model.NewID()
		d.raceDelivery(func() {
			if err := d.deliverEvent(t.Context(), other); err != nil {
				t.Fatal(err)
			}
		})
		d.check("live_run", true)
		if len(d.keys(d.fid)) != 1 {
			t.Fatal("two live runs")
		}
	})
}

func (d *deliveryCase) skips(want string) {
	d.t.Helper()
	code, _, b := hdo(d.t, "POST", d.base+"/flow_versions/"+d.vid+"/skips", `{"record_id":"`+d.ev.RecordID+`"}`)
	if code != 200 || strings.Contains(b, d.ev.RecordID) || strings.Contains(b, "_id") || (want == "" && strings.TrimSpace(b) != `{"items":[]}`) || (want != "" && (!strings.Contains(b, `"reason":"`+want+`"`) || !strings.Contains(b, `"at":`))) {
		d.t.Fatalf("skips: %d %s", code, b)
	}
}

// The usual test server serves the schemas alone. Include the outbox
// view and its overrides here, as New does, for the owner's retry.
func deliveryApp(t *testing.T, schemas []Interface, opts ...Option) (*App, *httptest.Server) {
	t.Helper()
	opts = append(allowAllSeed(schemas), opts...)
	opts = append(opts, asTestActor)
	c := newConfig(append([]Option{pgStore(t, schemas, opts...)}, opts...))
	rs, err := c.resources(schemas)
	if err != nil {
		t.Fatal(err)
	}
	a, err := newApp(t.Context(), rs, ownedEnv(os.Getenv, opts), os.Stderr, c)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(a)
	t.Cleanup(func() { ts.Close(); a.Close() })
	return a, ts
}

func (d *deliveryCase) redrive() {
	t := d.t
	t.Helper()
	var message string
	err := d.pool.QueryRow(t.Context(), `INSERT INTO z0_outbox(id,handler,resource,record_id,op,actor,tags,version,created_at,status,attempts,due_at)
 VALUES ($1,'z0_flow',$2,$3,'patch','ann',$4,2,now(),'dead',10,now()) RETURNING message_id::text`, d.ev.ID, d.ev.Resource, d.ev.RecordID, d.ev.Tags).Scan(&message)
	if err != nil {
		t.Fatal(err)
	}
	if c, _, b := d.as(tableOwnerActor, "POST", "/outbox_messages/"+message+"/retry", ""); c != 204 {
		t.Fatal(c, b)
	}
	eventually(t, "the dead message is delivered", func() bool {
		var status string
		return d.pool.QueryRow(t.Context(), `SELECT status FROM z0_outbox WHERE message_id=$1`, message).Scan(&status) == nil && status == "delivered"
	})
	d.check("live_run", false)
	if len(d.keys(d.fid)) != 1 {
		t.Fatal("started after redelivery")
	}
}

func (d *deliveryCase) eraseSource() {
	t := d.t
	t.Helper()
	path := "/" + d.ev.Resource + "s/" + d.ev.RecordID
	if c, _, b := hdo(t, "DELETE", d.base+path, "", "If-Match", d.etag(path)); c != 204 {
		t.Fatal(c, b)
	}
	version := `"2"`
	if !d.due.IsZero() {
		version = `"3"`
	}
	if c, b := erase(t, d.base, d.ev.Resource+"s", d.ev.RecordID, version); c != 204 {
		t.Fatal(c, b)
	}
}

func TestFE053EraseRedrive(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"event", "date"} {
		t.Run(kind, func(t *testing.T) {
			d := deliveryFor(t, deliveryApp, kind == "date")
			d.first()
			d.next()
			d.first()
			d.phase("completed")
			d.skips("live_run")
			var res Interface = Refund{}
			if !d.due.IsZero() {
				res = Receipt{}
			}
			activate(t, d.app, "", res, `[{"key":"other","when":{"field":"$actor.id","eq":"other"},"then":{"effect":"allow"}}]`)
			d.skips("")
			if c, _, b := d.as("other:person", "POST", "/flow_versions/"+d.vid+"/skips", `{"record_id":"`+d.ev.RecordID+`"}`); c != 200 || !strings.Contains(b, `"reason":"live_run"`) {
				t.Fatal(c, b)
			}
			activate(t, d.app, "", res, invoiceRows(d.fid))
			d.eraseSource()
			d.check("live_run", false)
			d.redrive()
		})
	}
}

func TestFE053ExpiredRedrive(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"event", "date"} {
		t.Run(kind, func(t *testing.T) {
			d := deliveryFor(t, deliveryApp, kind == "date")
			d.first()
			d.next()
			d.first()
			d.phase("completed")
			d.skips("live_run")
			if _, err := d.pool.Exec(t.Context(), `UPDATE z0_flow_triggers SET decided_at=now()-interval '8 days' WHERE record_id=$1`, d.ev.RecordID); err != nil {
				t.Fatal(err)
			}
			d.skips("")
			d.app.retain(t.Context(), io.Discard)
			d.check("live_run", false)
			d.redrive()
		})
	}
}

func TestFE053EraseAndActor(t *testing.T) {
	t.Parallel()
	deliveries(t, func(t *testing.T, d *deliveryCase) {
		d.first()
		d.next()
		d.first()
		d.phase("completed")
		d.skips("live_run")
		var res Interface = Refund{}
		if !d.due.IsZero() {
			res = Receipt{}
		}
		activate(t, d.app, "", res, `[{"key":"other","when":{"field":"$actor.id","eq":"other"},"then":{"effect":"allow"}}]`)
		d.skips("")
		activate(t, d.app, "", res, invoiceRows(d.fid))
		d.skips("live_run")
		d.eraseSource()
		d.check("live_run", false)
		d.skips("")
		d.again()
		d.check("live_run", false)
	})
}

// Two starts can have the same blocker. A third, unread by the flow,
// must still be visible to someone who may see only the source.
func TestFE053VisibleHistory(t *testing.T) {
	t.Parallel()
	deliveries(t, func(t *testing.T, d *deliveryCase) {
		d.first()
		for range 2 {
			d.next()
			d.first()
		}
		var source Interface = Refund{}
		if !d.due.IsZero() {
			source = Receipt{}
		}
		d.next()
		activate(t, d.app, "", source, invoiceRows(model.NewID()))
		d.first()
		d.check("unread", true)
		path := "/flow_versions/" + d.vid + "/skips"
		body := `{"record_id":"` + d.ev.RecordID + `"}`
		history := func(live int) {
			t.Helper()
			code, _, b := hdo(t, "POST", d.base+path, body)
			if code != 200 || strings.Count(b, "live_run") != live || strings.Count(b, "unread") != 1 || strings.Index(b, "unread") > strings.LastIndex(b, "live_run") && live > 0 || strings.Contains(b, "count") || strings.Contains(b, "_id") {
				t.Fatal(code, b)
			}
		}
		history(2)
		activate(t, d.app, "", flowRun{}, `[{"key":"other","when":{"field":"$actor.id","eq":"other"},"then":{"effect":"allow"}}]`)
		history(0)
	})
}

func TestFE053HiddenEvidence(t *testing.T) {
	t.Parallel()
	deliveries(t, func(t *testing.T, d *deliveryCase) {
		d.first()
		d.next()
		d.first()
		d.skips("live_run")
		if !d.due.IsZero() {
			doc := tableOf(`[{"key":"partial","then":{"effect":"allow","fields":["amount"]}}]`)
			doc["outputs"] = append(doc["outputs"].([]any), map[string]any{"name": "fields", "type": "list"})
			activateTable(t, d.app, "", Receipt{}, doc)
			d.skips("")
			activate(t, d.app, "", Receipt{}, invoiceRows(d.fid))
		}
		activate(t, d.app, "", flowRun{}, `[{"key":"other","when":{"field":"$actor.id","eq":"other"},"then":{"effect":"allow"}}]`)
		d.skips("")
	})
}

func TestFE051EarlierRunWithoutLimit(t *testing.T) {
	t.Parallel()
	deliveries(t, func(t *testing.T, d *deliveryCase) {
		path := "/flows/" + d.fid
		for _, limit := range []string{"false", "true"} {
			if c, _, b := hdo(t, "PATCH", d.base+path, `{"one_run_per_record":`+limit+`}`, "If-Match", d.etag(path), "Content-Type", "application/merge-patch+json"); c != 200 {
				t.Fatal(c, b)
			}
			if limit == "true" {
				// Only an ended run permits the change. Put the old row
				// back in a live state to test the copied flag in the index.
				d.phase("running")
			}
			d.first()
			d.check("started", true)
			if limit == "false" {
				d.phase("completed")
				d.next()
			}
		}
		if len(d.keys(d.fid)) != 2 {
			t.Fatal("a run without the limit blocked the next one")
		}
	})
}

func TestFE053Duties(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		st := w.app.store.(*postgres.Store)
		if !st.Protected() {
			t.Skip("requires both runtime logins")
		}
		var ok bool
		err := w.pool.QueryRow(t.Context(), `SELECT bool_and(
 has_table_privilege(role,'z0_flow_triggers','SELECT') AND
 has_table_privilege(role,'z0_flow_triggers','INSERT')=(role=business) AND
 NOT has_table_privilege(role,'z0_flow_triggers','DELETE,TRUNCATE') AND
 NOT has_column_privilege(role,'z0_flow_triggers','result','UPDATE') AND
 NOT has_column_privilege(role,'z0_flow_triggers','trigger_key','UPDATE') AND
 has_column_privilege(role,'z0_flow_triggers','decided_at','UPDATE'))
 FROM z0_installation,unnest(ARRAY[business,control]) AS role`).Scan(&ok)
		if err != nil || !ok {
			t.Fatal("runtime grants", err)
		}
	})
}

//testhygiene:serial slog.SetDefault: count the retries of this burst.
func TestFlowDeliveryBurst(t *testing.T) {
	onPostgres(t, func(t *testing.T, mk appMaker) {
		d := deliveryFor(t, mk, false)
		var failures atomic.Int32
		was := slog.Default()
		slog.SetDefault(slog.New(recorder{func(r slog.Record) {
			r.Attrs(func(a slog.Attr) bool {
				if a.Key == "code" && a.Value.String() == "40001" {
					failures.Add(1)
				}
				return true
			})
		}}))
		t.Cleanup(func() { slog.SetDefault(was) })
		ctx := t.Context()
		ids := make(chan string, 200)
		for range 200 {
			ids <- d.make("/refunds", `{"amount":7}`)
		}
		close(ids)
		tx, err := d.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.Serializable})
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			if err := tx.Rollback(ctx); err != nil && !errors.Is(err, pgx.ErrTxClosed) {
				t.Error(err)
			}
		}()
		if _, err = tx.Exec(ctx, "SELECT id FROM flow_runs"); err != nil {
			t.Fatal(err)
		}
		start := time.Now()
		var wg sync.WaitGroup
		for range 8 {
			wg.Go(func() {
				for id := range ids {
					ev := d.ev
					ev.ID = model.NewID()
					ev.RecordID = id
					if err := d.deliverEvent(ctx, ev); err != nil {
						t.Error(err)
						return
					}
				}
			})
		}
		wg.Wait()
		elapsed := time.Since(start)
		if err = tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
		var n int
		if err = d.pool.QueryRow(ctx, `SELECT count(*) FROM z0_flow_triggers WHERE result='started'`).Scan(&n); err != nil || n != 200 {
			t.Fatal(n, err)
		}
		t.Logf("%d events, %d serialization failures, %s", n, failures.Load(), elapsed)
	})
}

func isDeliveryWait(err error) bool {
	var wait *outbox.WaitError
	return errors.As(err, &wait)
}

// Use the same message for every pass, with a clock beyond the app's runner.
func TestFE052ScanPending(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		d := deliveryFor(t, mk, true)
		for i := 1; i < 12; i++ {
			d.invoice("due_at", d.due.AddDate(0, 0, i), "")
		}
		d.quiet()
		ctx := t.Context()
		now := time.Now().Add(24 * time.Hour)
		ev := Event{ID: model.NewID(), Resource: model.ResFlow, RecordID: d.fid, At: d.activatedAt(d.vid), Tags: []string{"schedule:" + d.vid}}
		if _, err := d.pool.Exec(ctx, `INSERT INTO z0_outbox(id,handler,resource,record_id,op,actor,tags,version,created_at,status,attempts,due_at)
 VALUES ($1,'z0_flow','flow',$2,'patch','ann',$3,2,$4,'pending',0,$5)`, ev.ID, d.fid, ev.Tags, ev.At, now); err != nil {
			t.Fatal(err)
		}
		hold, err := d.pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			if err := hold.Rollback(ctx); err != nil {
				t.Error(err)
			}
		}()
		if _, err = hold.Exec(ctx, `SELECT id FROM z0_outbox WHERE status='pending' AND id<>$1 FOR UPDATE`, ev.ID); err != nil {
			t.Fatal(err)
		}
		d.ev = ev
		for i := range 12 {
			due := d.due.AddDate(0, 0, i)
			d.setNow(due.Add(time.Hour))
			for _, fault := range []error{model.ErrTimeout, nil} {
				r := outbox.New(d.app.store, fl.HandlerName, func(_ context.Context, m model.Message) error {
					if m.ID != ev.ID {
						return &outbox.WaitError{At: now.Add(48 * time.Hour)}
					}
					return d.worker(func() error { return fault }, nil)
				})
				r.Now = func() time.Time { return now }
				var status string
				var attempts int
				for {
					if worked, err := r.Step(ctx); !worked || err != nil {
						t.Fatal(worked, err)
					}
					prev := now
					if err := d.pool.QueryRow(ctx, `SELECT status,attempts,due_at FROM z0_outbox WHERE id=$1`, ev.ID).Scan(&status, &attempts, &now); err != nil || status != "pending" || attempts != 0 {
						t.Fatalf("pass %d after %v: %s %d %v", i, fault, status, attempts, err)
					}
					if now.After(prev) {
						break
					}
				}
				n := i
				if fault == nil {
					n++
				}
				if got := len(d.keys(d.fid)); got != n {
					t.Fatalf("pass %d after %v: %d runs, want %d", i, fault, got, n)
				}
			}
		}
	})
}

func TestFE052Resume(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		d := deliveryFor(t, mk, true)
		activate(t, d.app, "", Receipt{}, invoiceRows(model.NewID()))
		ctx := t.Context()
		if _, err := d.pool.Exec(ctx, `INSERT INTO receipts(id,version,created_at,updated_at,due_at)
 SELECT gen_random_uuid(),1,now(),now(),$1 FROM generate_series(1,400)`, d.due.Add(-atOffset)); err != nil {
			t.Fatal(err)
		}
		d.setNow(d.due)
		d.ev = Event{ID: model.NewID(), Resource: model.ResFlow, RecordID: d.fid, At: d.activatedAt(d.vid), Tags: []string{"schedule:" + d.vid}}
		for _, want := range []int{200, 400, 401} {
			calls := 0
			err := d.worker(func() error {
				calls++
				if calls > 1 {
					return model.ErrTimeout
				}
				return nil
			}, nil)
			var n int
			if e := d.pool.QueryRow(ctx, `SELECT count(*) FROM z0_flow_triggers WHERE result='unread'`).Scan(&n); e != nil || n != want || !isDeliveryWait(err) {
				t.Fatalf("after interruption: %d decisions, want %d: %v %v", n, want, e, err)
			}
		}
		d.fired(d.vid)
		if got := d.cursorOf(d.fid); !got.Equal(d.due) {
			t.Fatal(got)
		}
	})
}

func TestFE052DateConditions(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newAtWorld(t, mk)
		fid, vid, began := w.atFlow("conditional", "due_at", `,"criteria":{"field":"$input.amount","eq":1}`)
		due := atDue(began, 0)
		record := w.invoice("due_at", due, `,"amount":2`)
		w.quiet()
		w.setNow(due.AddDate(0, 0, 30))
		w.fired(vid)
		d := &deliveryCase{flowWorld: w, fid: fid, vid: vid, due: due, ev: Event{Resource: "receipt", RecordID: record, ID: model.NewID(), Tags: []string{"due:" + vid}}}
		w.patchInvoice(record, `{"amount":1}`)
		w.quiet()
		d.again()
		if got := w.keys(fid); len(got) != 0 {
			t.Error("late start", got)
		}
		d.skips("not_matched")
		d.check("not_matched", true)
		doc := tableOf(`[{"key":"partial","then":{"effect":"allow","fields":["due_at"]}}]`)
		doc["outputs"] = append(doc["outputs"].([]any), map[string]any{"name": "fields", "type": "list"})
		activateTable(t, d.app, "", Receipt{}, doc)
		d.skips("")
	})
}

func TestFE053DateDigest(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		d := deliveryFor(t, mk, true)
		d.first()
		var key string
		if err := d.pool.QueryRow(t.Context(), `SELECT trigger_key FROM z0_flow_triggers WHERE record_id=$1`, d.ev.RecordID).Scan(&key); err != nil || len(key) != 64 || strings.Contains(key, d.ev.RecordID) {
			t.Fatal(key, err)
		}
		if got := d.keys(d.fid); !slices.Equal(got, []string{fl.AtKey(d.fid, d.ev.RecordID, d.due)}) {
			t.Fatal(got)
		}
	})
}

//testhygiene:serial slog.SetDefault: read the identity of a skipped start.
func TestFE052Log(t *testing.T) {
	onPostgres(t, func(t *testing.T, mk appMaker) {
		d := deliveryFor(t, mk, false)
		d.first()
		d.next()
		var found atomic.Bool
		old := slog.Default()
		defer slog.SetDefault(old)
		slog.SetDefault(slog.New(recorder{func(r slog.Record) {
			if !strings.Contains(r.Message, "a trigger made no run") {
				return
			}
			fields := map[string]string{}
			r.Attrs(func(a slog.Attr) bool { fields[a.Key] = a.Value.String(); return true })
			found.Store(fields["version"] == d.vid && fields["flow"] == d.fid && fields["record"] == d.ev.RecordID && fields["event"] == d.ev.ID)
		}}))
		d.again()
		if !found.Load() {
			t.Fatal("missing launch details")
		}
	})
}

func TestFE053Newest(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		d := deliveryFor(t, mk, false)
		ctx := t.Context()
		insert := func(n int) {
			t.Helper()
			if _, err := d.pool.Exec(ctx, `INSERT INTO z0_flow_triggers(trigger_key,result,version_id,record_id,run_id,decided_at)
 SELECT gen_random_uuid()::text,'unread',$1,$2,NULL,now()-i*interval '1 second' FROM generate_series(1,$3::int) i`, d.vid, d.ev.RecordID, n); err != nil {
				t.Fatal(err)
			}
		}
		measure := func(n int) {
			d.skips("")
			start := time.Now()
			for range 3 {
				d.skips("")
			}
			t.Logf("%d hidden blockers: %s", n, time.Since(start)/3)
		}
		activate(t, d.app, "", flowRun{}, `[{"key":"other","when":{"field":"$actor.id","eq":"other"},"then":{"effect":"allow"}}]`)
		measure(0)
		if _, err := d.pool.Exec(ctx, `WITH blockers AS (
 INSERT INTO flow_runs(id,version,created_at,updated_at,record_id,one_run_per_record,status,try,planned,compensation_started,flow_id,flow_version_id)
 SELECT gen_random_uuid(),1,now(),now(),$1::uuid::text,true,'completed',1,false,false,$2,$3 FROM generate_series(1,1000)
 RETURNING id)
 INSERT INTO z0_flow_triggers(trigger_key,result,version_id,record_id,run_id,decided_at)
 SELECT gen_random_uuid()::text,'live_run',$3,$1,id,now() FROM blockers`, d.ev.RecordID, d.fid, d.vid); err != nil {
			t.Fatal(err)
		}
		measure(1000)
		// A get alone cannot disclose a blocker hidden by the list.
		activate(t, d.app, "", flowRun{}, `[{"key":"one","when":{"field":"$request.action","eq":"get"},"then":{"effect":"allow"}}]`)
		d.skips("")
		insert(150)
		c, _, b := hdo(t, "POST", d.base+"/flow_versions/"+d.vid+"/skips", `{"record_id":"`+d.ev.RecordID+`"}`)
		var newest, oldest time.Time
		if err := d.pool.QueryRow(ctx, `SELECT max(decided_at),min(decided_at) FROM (SELECT decided_at FROM z0_flow_triggers WHERE result='unread' ORDER BY decided_at DESC LIMIT 100) page`).Scan(&newest, &oldest); err != nil {
			t.Fatal(err)
		}
		if c != 200 || strings.Count(b, "unread") != 100 || !strings.Contains(b, model.TimeText(newest)) || !strings.Contains(b, model.TimeText(oldest)) || strings.Index(b, model.TimeText(newest)) >= strings.Index(b, model.TimeText(oldest)) {
			t.Fatal(c, b)
		}
	})
}

type expiryStore struct {
	model.Store
	after func() error
}

func (s expiryStore) ReadCommitted(ctx context.Context, fn func(model.OutboxTx) error) error {
	if err := s.Store.ReadCommitted(ctx, fn); err != nil {
		return err
	}
	return s.after()
}

func TestFE053ExpiryBatches(t *testing.T) {
	t.Parallel()
	pgtest.Own(t)
	onPostgres(t, func(t *testing.T, mk appMaker) {
		d := deliveryFor(t, mk, false)
		ctx := t.Context()
		if _, err := d.pool.Exec(ctx, `INSERT INTO z0_flow_triggers(trigger_key,result,record_id,decided_at)
 SELECT i::text,'unread',gen_random_uuid(),now()-interval '8 days' FROM generate_series(1,2500) i`); err != nil {
			t.Fatal(err)
		}
		// Neither runtime login may install a trigger. Observe each commit
		// from another transaction, and also check isolation on one login.
		if !d.app.store.(*postgres.Store).Protected() {
			if _, err := d.pool.Exec(ctx, `CREATE FUNCTION check_expiry() RETURNS trigger LANGUAGE plpgsql AS $$
 BEGIN
 IF current_setting('transaction_isolation') <> 'read committed' OR (SELECT count(*) FROM expired)>1000 THEN RAISE EXCEPTION 'wrong level or batch'; END IF;
 RETURN NULL;
 END $$;
 CREATE TRIGGER expiry AFTER UPDATE ON z0_flow_triggers REFERENCING NEW TABLE AS expired FOR EACH STATEMENT EXECUTE FUNCTION check_expiry()`); err != nil {
				t.Fatal(err)
			}
		}
		var cleared []int
		a := &App{store: expiryStore{d.app.store, func() error {
			var n int
			err := d.pool.QueryRow(ctx, `SELECT count(*) FROM z0_flow_triggers WHERE record_id IS NULL`).Scan(&n)
			cleared = append(cleared, n)
			return err
		}}}
		if err := a.expireTriggers(ctx); err != nil || !slices.Equal(cleared, []int{1000, 2000, 2500}) {
			t.Fatal(cleared, err)
		}
	})
}

//testhygiene:serial slog.SetDefault: count refusals of the first record.
func TestFE052RefusedCreate(t *testing.T) {
	onPostgres(t, func(t *testing.T, mk appMaker) {
		d := deliveryFor(t, mk, true)
		other := d.invoice("due_at", d.due, "")
		d.quiet()
		refused := logged(t)
		activate(t, d.app, "", flowRun{}, `[{"key":"held","when":{"all":[{"field":"$request.action","eq":"create"},{"field":"record_id","eq":"`+d.ev.RecordID+`"}]},"then":{"effect":"deny"}},`+allowRow+`]`)
		d.first()
		if got := d.keys(d.fid); !slices.Equal(got, []string{fl.AtKey(d.fid, other, d.due)}) || refused("a date's run was refused") != 1 || !d.cursorOf(d.fid).After(d.due) {
			t.Fatal(got)
		}
	})
}

//testhygiene:serial slog.SetDefault: count only warnings for this scan.
func TestFE052ScanWarning(t *testing.T) {
	onPostgres(t, func(t *testing.T, mk appMaker) {
		d := deliveryFor(t, mk, true)
		d.setNow(d.due)
		d.ev = Event{ID: model.NewID(), Resource: model.ResFlow, RecordID: d.fid, At: d.activatedAt(d.vid), Tags: []string{"schedule:" + d.vid}}
		warnings := d.warnings("")
		calls := 0
		err := d.worker(func() error {
			calls++
			if calls == 1 {
				return nil // the page
			}
			return model.ErrTimeout
		}, nil)
		if !isDeliveryWait(err) || warnings.Load() != 1 || !d.cursorOf(d.fid).Before(d.due) {
			t.Fatal(err, warnings.Load(), d.cursorOf(d.fid))
		}
	})
}

func (d *deliveryCase) warnings(record string) *atomic.Int32 {
	var count atomic.Int32
	old := slog.Default()
	d.t.Cleanup(func() { slog.SetDefault(old) })
	slog.SetDefault(slog.New(recorder{func(r slog.Record) {
		if r.Level != slog.LevelWarn {
			return
		}
		fields := map[string]string{}
		r.Attrs(func(a slog.Attr) bool { fields[a.Key] = a.Value.String(); return true })
		if fields["flow"] == d.fid && fields["version"] == d.vid && (record == "" || fields["record"] == record) {
			count.Add(1)
		}
	}}))
	return &count
}

//testhygiene:serial slog.SetDefault: check which record the scan passed over.
func TestFE052Permanent(t *testing.T) {
	for _, fault := range []string{"check", "missing_signature"} {
		t.Run(fault, func(t *testing.T) {
			pgtest.Own(t)
			deliveries(t, func(t *testing.T, d *deliveryCase) {
				d.permanentFailure(fault)
			})
		})
	}
}

func (d *deliveryCase) permanentFailure(fault string) {
	t := d.t
	ctx := t.Context()
	want := 0
	if fault == "check" {
		want = 20
		if !d.due.IsZero() {
			for range want {
				d.invoice("due_at", d.due, "")
			}
			d.quiet()
			if err := d.pool.QueryRow(ctx, `SELECT id FROM receipts ORDER BY id LIMIT 1`).Scan(&d.ev.RecordID); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := testdb.Fixture(t, d.pool).Exec(ctx, `ALTER TABLE flow_runs ADD CONSTRAINT rejected_run CHECK (record_id <> '`+d.ev.RecordID+`')`); err != nil {
			t.Fatal(err)
		}
	} else {
		// The stored call has lost the declaration of its value table.
		if _, err := testdb.Fixture(t, d.pool).Exec(ctx, `UPDATE flow_versions SET definition=jsonb_set(definition,'{steps}',
 '[{"stepId":"ask","operationId":"evaluate_decision","parameters":{"id":"price"},"requestBody":{"inputs":{}}}]') WHERE id=$1`, d.vid); err != nil {
			t.Fatal(err)
		}
	}
	if !d.due.IsZero() {
		warnings := d.warnings(d.ev.RecordID)
		d.first()
		if warnings.Load() != 1 || !d.cursorOf(d.fid).After(d.due) {
			t.Fatal("warnings", warnings.Load(), "cursor", d.cursorOf(d.fid))
		}
	} else {
		d.assertDead(fault)
		for range want {
			ev := d.ev
			ev.ID, ev.RecordID = model.NewID(), d.make("/refunds", `{"amount":7}`)
			if err := d.deliverEvent(ctx, ev); err != nil {
				t.Fatal(err)
			}
		}
	}
	d.check("", false)
	if got := len(d.keys(d.fid)); got != want {
		t.Fatalf("%d runs, want %d", got, want)
	}
}

func (d *deliveryCase) assertDead(fault string) {
	t := d.t
	t.Helper()
	ctx := t.Context()
	d.quiet()
	now := time.Now().Add(24 * time.Hour)
	if _, err := d.pool.Exec(ctx, `INSERT INTO z0_outbox(id,handler,resource,record_id,op,actor,tags,version,created_at,status,attempts,due_at)
 VALUES ($1,'z0_flow',$2,$3,'patch','ann',$4,2,now(),'pending',0,$5)`, d.ev.ID, d.ev.Resource, d.ev.RecordID, d.ev.Tags, now); err != nil {
		t.Fatal(err)
	}
	r := outbox.New(d.app.store, fl.HandlerName, func(ctx context.Context, m model.Message) error {
		return d.deliverEvent(ctx, m.Event)
	})
	r.Now = func() time.Time { return now }
	var status, last string
	for i := 1; i <= r.Max; i++ {
		if worked, err := r.Step(ctx); !worked || err != nil {
			t.Fatal(worked, err)
		}
		var attempts int
		if err := d.pool.QueryRow(ctx, `SELECT status,attempts,due_at,last_error FROM z0_outbox WHERE id=$1`, d.ev.ID).Scan(&status, &attempts, &now, &last); err != nil || attempts != i {
			t.Fatalf("attempt %d: %s %d %v", i, status, attempts, err)
		}
	}
	want := "rejected_run"
	if fault == "missing_signature" {
		want = "table declaration"
	}
	if status != model.MsgDead || !strings.Contains(last, want) {
		t.Fatal(status, last)
	}
}

func TestFE052PageLoad(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newAtWorld(t, mk)
		fid, vid, began := w.atFlow("bulk", "due_date", `,"criteria":{"field":"$input.amount","eq":1}`)
		ctx := t.Context()
		for i, reason := range []string{"not_matched", "unread"} {
			if i == 1 {
				activate(t, w.app, "", Receipt{}, invoiceRows(model.NewID()))
			}
			due := atDue(began, i)
			if _, err := w.pool.Exec(ctx, `INSERT INTO receipts(id,version,created_at,updated_at,due_date,amount)
 SELECT gen_random_uuid(),1,now(),now(),$1,2 FROM generate_series(1,20000)`, due.Add(-atOffset)); err != nil {
				t.Fatal(err)
			}
			w.setNow(due)
			start := time.Now()
			w.fired(vid)
			elapsed := time.Since(start)
			var n int
			if err := w.pool.QueryRow(ctx, `SELECT count(*) FROM z0_flow_triggers WHERE result=$1`, reason).Scan(&n); err != nil || n != 20000 || !w.cursorOf(fid).Equal(due) {
				t.Fatal(n, err)
			}
			t.Logf("%s: %d dates in %s", reason, n, elapsed)
		}
	})
}

func TestFE053ExpiryLoad(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		d := deliveryFor(t, mk, false)
		ctx := t.Context()
		if _, err := d.pool.Exec(ctx, `INSERT INTO z0_flow_triggers(trigger_key,result,record_id,decided_at)
 SELECT gen_random_uuid()::text,'unread',gen_random_uuid(),now()-interval '8 days' FROM generate_series(1,200000)`); err != nil {
			t.Fatal(err)
		}
		ready, stop := make(chan struct{}), make(chan struct{})
		done := make(chan int, 1)
		go func() {
			n := 0
			defer func() { done <- n }()
			for {
				select {
				case <-stop:
					return
				default:
				}
				ev := d.ev
				ev.ID = model.NewID()
				if err := d.deliverEvent(ctx, ev); err != nil {
					t.Error(err)
					return
				}
				n++
				if n == 1 {
					close(ready)
				}
			}
		}()
		select {
		case <-ready:
		case <-done:
			t.Fatal("no decisions")
		}
		start := time.Now()
		err := d.app.expireTriggers(ctx)
		elapsed := time.Since(start)
		close(stop)
		decisions := <-done
		if err != nil {
			t.Fatal(err)
		}
		var cleared, fresh int
		if err := d.pool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE decided_at IS NULL),count(decided_at) FROM z0_flow_triggers`).Scan(&cleared, &fresh); err != nil || cleared != 200000 || fresh != decisions {
			t.Fatal(cleared, fresh, decisions, err)
		}
		t.Logf("%d expired in %s alongside %d decisions", cleared, elapsed, decisions)
	})
}
