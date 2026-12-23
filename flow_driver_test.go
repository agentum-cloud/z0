// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgxpool"

	fl "github.com/agentum-cloud/z0/internal/flow"
	"github.com/agentum-cloud/z0/internal/flow/driver"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/pgtest"
)

// Refund is the resource the runs of these tests act on: it is made, and it is paid by a move.
type Refund struct{ Schema }

func (Refund) Fields() []Field {
	return []Field{Int("amount").Min(0).Optional(), String("note").MaxLen(20).Optional(), Enum("status").Values("open", "paid").Default("open")}
}
func (Refund) Actions() []Action { return []Action{Act("pay").Sets("status", "paid").From("open")} }

func init() { rowsOf[reflect.TypeOf(Refund{})] = "[" + allowRow + "]" }

// refundRows are the rows of the refunds: a person may do everything, and the flow of id grant only what those rows say.
func refundRows(grant string) string {
	rows := `{"key":"people","when":{"field":"$request.kind","eq":"person"},"then":{"effect":"allow"}}`
	if grant != "" {
		rows += `,{"key":"flow","when":{"field":"$actor.id","eq":"` + grant + `"},"then":{"effect":"allow"}}`
	}
	return "[" + rows + "]"
}

// asAnnUnlessOwner makes the requests of the test clients ann's, and leaves the actor a request already has (the owner of the tables, who activate acts as).
var asAnnUnlessOwner = WithMiddleware(func(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if model.ActorFrom(r.Context()).ID == "" {
			r = r.WithContext(model.WithActor(r.Context(), model.Actor{ID: "ann", Kind: KindPerson}))
		}
		next.ServeHTTP(w, r)
	})
})

// flowWorld is an App with the refunds, the five flow resources open to everyone and the refund table the test changes; every request is ann's.
type flowWorld struct {
	t    *testing.T
	app  *App
	base string
	pool *pgxpool.Pool // the app's own, read for the outbox (quiet)
}

func newFlowWorld(t *testing.T, mk appMaker, extra ...Option) *flowWorld {
	t.Helper()
	return worldOf(t, mk, []Interface{Refund{}}, append([]Option{owned, withOpenFlowRules(), asAnnUnlessOwner}, extra...)...)
}

// pollOf gives the world of t the 50 ms flowPoll that quiet is sound for, unless the test set its own: a world retries at once, and quiet counts that
// retry as busy. Every world is built through it (worldOf, pgBoot).
func pollOf(t *testing.T) {
	t.Helper()
	if tuneOf(t).FlowPoll.Get(0) == 0 {
		tuneOf(t).FlowPoll.Set(50 * time.Millisecond)
		t.Cleanup(func() { tuneOf(t).FlowPoll.Set(0) })
	}
}

// worldOf serves the app mk makes of the schemas and options as a flowWorld, which holds the app's pool.
func worldOf(t *testing.T, mk appMaker, schemas []Interface, opts ...Option) *flowWorld {
	t.Helper()
	pollOf(t)
	w := &flowWorld{t: t}
	take := func(c *config) { w.pool = c.pool }                                                // last, so after the WithPool of the maker
	a, ts := mk(t, schemas, append(append([]Option{withTuning(tuneOf(t))}, opts...), take)...) // the test's seams first: an option such as quick sets them
	w.app, w.base = a, ts.URL
	return w
}

// quiet waits until the outbox holds no row that is due, due within two polls, or claimed: every delivery that was started has ended and made what it
// makes, and a delivery that met a transient (its retry is due in one poll) is not at rest, so a test that says "nothing was made" says it of a
// world at rest, not of one that has not got to it yet. A test that waits for a retry due later than two polls waits on its condition or drives the clock.
//
// The look a waiting wait's own row takes every P is rest: it is due at its created_at plus whole periods, where a retry is due one poll after it failed.
// (To count it as due within two polls made quiet pass only while the runner's rounds and the looks were out of step, seconds later or never.)
func (w *flowWorld) quiet() {
	w.t.Helper()
	window, look := (2 * w.app.tune.poll()).Seconds(), w.app.tune.waitPoll().Microseconds()
	eventually(w.t, "the outbox has no row due or claimed", func() bool {
		var n int
		err := w.pool.QueryRow(w.t.Context(), `SELECT count(*) FROM z0_outbox WHERE status = 'claimed' OR (status = 'pending' AND due_at <= now() + make_interval(secs => $1)
			AND NOT coalesce('poll' = ANY(tags) AND attempts = 0 AND due_at > now() AND (extract(epoch FROM due_at - created_at) * 1000000)::bigint % nullif($2::bigint, 0) = 0, false))`, window, look).Scan(&n)
		return err == nil && n == 0
	})
}

// call makes a request as ann and answers the status and the decoded body.
func (w *flowWorld) call(method, path, body string, h ...string) (int, map[string]any) {
	w.t.Helper()
	code, _, b := hdo(w.t, method, w.base+path, body, h...)
	var m map[string]any
	_ = json.Unmarshal([]byte(b), &m)
	return code, m
}

func (w *flowWorld) make(path, body string) string {
	w.t.Helper()
	code, m := w.call("POST", path, body)
	if code != 201 {
		w.t.Fatalf("POST %s %s: %d %v", path, body, code, m)
	}
	return m["id"].(string)
}

// flow makes a flow and a version of the definition.
func (w *flowWorld) flow(name, def string) (flowID, version string) {
	w.t.Helper()
	flowID = w.make("/flows", `{"name":"`+name+`"}`)
	return flowID, w.make("/flow_versions", `{"flow_id":"`+flowID+`","definition":`+def+`}`)
}

func (w *flowWorld) rows(grant string) { activate(w.t, w.app, "", Refund{}, refundRows(grant)) }

// start makes a run of the version, as a trigger does (S08): through the api of the engine's handler. It answers the run, or "" when the run is skipped
// (a live run of the flow already holds the record).
func (w *flowWorld) start(flowID, version, starter, record, key string) string {
	w.t.Helper()
	return w.startIn(nil, flowID, version, starter, record, key)
}

// startIn is start with the input of the run: the record that started it, as its steps read it ($input.x).
func (w *flowWorld) startIn(input map[string]any, flowID, version, starter, record, key string) string {
	w.t.Helper()
	ctx := w.app.carry(w.t.Context())
	code, _, b := apiReq(ctx, w.app.engineAPI, "GET", "/flows/"+flowID, "")
	var f struct {
		One bool `json:"one_run_per_record"`
	}
	if err := json.Unmarshal([]byte(b), &f); code != 200 || err != nil {
		w.t.Fatalf("flow %s: %d %s", flowID, code, b)
	}
	in := map[string]any{"flow_id": flowID, "flow_version_id": version, "started_by": starter, "record_id": record, "trigger_key": key, "one_run_per_record": f.One}
	if input != nil {
		in["input"] = input
	}
	body, _ := json.Marshal(in)
	code, _, b = apiReq(ctx, w.app.engineAPI, "POST", "/flow_runs", string(body))
	switch code {
	case 201:
		var r struct{ ID string }
		_ = json.Unmarshal([]byte(b), &r)
		return r.ID
	case 409:
		return ""
	}
	w.t.Fatalf("start: %d %s", code, b)
	return ""
}

func (w *flowWorld) run(id string) map[string]any {
	_, m := w.call("GET", "/flow_runs/"+id, "")
	return m
}

// steps are the rows of the run by node.
func (w *flowWorld) steps(run string) map[string]map[string]any {
	_, page := w.call("GET", "/flow_steps?flow_run_id="+run, "")
	out := map[string]map[string]any{}
	items, _ := page["items"].([]any)
	for _, x := range items {
		m, _ := x.(map[string]any)
		out[m["node"].(string)] = m
	}
	return out
}

// ends waits for the run to leave running, and answers its status.
func (w *flowWorld) ends(run string) string {
	w.t.Helper()
	for end := time.Now().Add(pgtest.Patience); time.Now().Before(end); time.Sleep(25 * time.Millisecond) {
		if s, _ := w.run(run)["status"].(string); s != fl.RunRunning {
			return s
		}
	}
	w.t.Fatalf("the run did not end: %v %v", w.run(run), w.steps(run))
	return ""
}

func (w *flowWorld) refunds() []map[string]any {
	_, page := w.call("GET", "/refunds", "")
	items, _ := page["items"].([]any)
	var out []map[string]any
	for _, x := range items {
		out = append(out, x.(map[string]any))
	}
	return out
}

const (
	mkStep  = `{"stepId":"mk","operationId":"create_refund","requestBody":{"amount":40}}`
	delayed = `{"stepId":"wait","delay":"1s"}`
)

func payStep(id string) string {
	return `{"stepId":"pay","operationId":"pay_refund","parameters":{"id":"` + id + `"}}`
}
func defOf(steps ...string) string { return `{"steps":[` + strings.Join(steps, ",") + `]}` }

// TA1 (old TestARunActsAsItsFlowForItsStarter): the account of a run is its flow's id, a service with the token kind run and no scopes; the
// starter is its Via. old -> new: p.Via != run -> p.Via != "bob"; p.OnBehalfOf != "bob" is gone (no such field); len(p.Claims) != 2 -> the claims are
// token_kind and run_id, and for a call the kind of its key and its step.
func TestARunActsAsItsFlowForItsStarter(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		var mu sync.Mutex
		var seen []Request
		var principals []Principal
		w := newFlowWorld(t, mk, withSpy("refund", func(ctx context.Context, req Request) {
			p, _ := PrincipalFrom(ctx)
			mu.Lock()
			defer mu.Unlock()
			seen, principals = append(seen, req), append(principals, p)
		}))
		pay := w.make("/refunds", `{"amount":40}`)
		fid, vid := w.flow("refund", defOf(mkStep, payStep(pay)))
		w.rows(fid)
		run := w.start(fid, vid, "bob", "", "k1")
		if got := w.ends(run); got != fl.RunCompleted {
			t.Fatalf("%s: %v %v", got, w.run(run), w.steps(run))
		}
		mu.Lock()
		seen, principals = slices.Clone(seen), slices.Clone(principals) // the spy takes mu again for the read below
		mu.Unlock()
		var asked int
		for i, req := range seen {
			p := principals[i]
			if p.Actor != fid { // the people's requests of this test are ann's
				continue
			}
			asked++
			if p.Via != "bob" || p.Kind != KindService || len(p.Scopes) != 0 || p.CheckScopes || len(p.Claims) != 4 || p.Claims["token_kind"] != "run" || p.Claims["run_id"] != run || p.Claims["key"] != fl.KeyKindForward || p.Claims["node"] == "" ||
				req.Handler != "" || req.At.IsZero() {
				t.Fatalf("%+v handler %q", p, req.Handler)
			}
		}
		if asked < 2 {
			t.Fatalf("the rules were asked %d times for the flow: %v", asked, seen)
		}
		if _, m := w.call("GET", "/refunds/"+pay, ""); m["status"] != "paid" {
			t.Fatalf("the refund is %v", m["status"])
		}
	})
}

// TA2 (old TestAFlowHoldsOnlyWhatARowNamesItFor) and TestNoRowIs403ThenIncident: a flow holds nothing until a row names its id; the call the rules
// refuse has one failed row (18.38), the run is an incident and nothing was made.
func TestAFlowHoldsOnlyWhatARowNamesItFor(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		w.rows("")
		fid, vid := w.flow("refund", defOf(mkStep))
		run := w.start(fid, vid, "bob", "", "k1")
		if got := w.ends(run); got != fl.RunIncident {
			t.Fatalf("%s", got)
		}
		if st := w.steps(run); len(st) != 1 || st["mk"]["status"] != fl.StepFailed || codeOf(st["mk"]) != fl.IncidentNotAllowed { // 18.38: it had no row
			t.Errorf("a step the rules refuse has one failed row: %v", st)
		}
		if n := len(w.refunds()); n != 0 {
			t.Errorf("%d refunds were made", n)
		}
	})
}

// TA3 (old TestThePublisherPlaysNoPart): what the run may do is what the rows name its flow for, whoever published its version.
func TestThePublisherPlaysNoPart(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		fid, vid := w.flow("refund", defOf(mkStep))
		activate(w.t, w.app, "", Refund{}, `[{"key":"flow","when":{"field":"$actor.id","eq":"`+fid+`"},"then":{"effect":"allow"}},`+
			`{"key":"read","when":{"field":"$request.action","in":["get","list"]},"then":{"effect":"allow"}}]`) // not even ann may make a refund
		if code, _ := w.call("POST", "/refunds", `{"amount":1}`); code != 403 {
			t.Fatalf("ann (the publisher): %d", code)
		}
		run := w.start(fid, vid, "ann", "", "k1")
		if got := w.ends(run); got != fl.RunCompleted || len(w.refunds()) != 1 {
			t.Fatalf("%s %v", got, w.refunds())
		}
	})
}

// TA4 (old TestTheGrantFollowsTheIdNotTheName): a renamed flow keeps its rows; a flow made again under the name has none.
func TestTheGrantFollowsTheIdNotTheName(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		fid, vid := w.flow("refund", defOf(mkStep))
		w.rows(fid)
		_, h, _ := hdo(t, "GET", w.base+"/flows/"+fid, "")
		if code, _, b := hdo(t, "PATCH", w.base+"/flows/"+fid, `{"name":"renamed"}`, "If-Match", h.Get("ETag"), "Content-Type", "application/merge-patch+json"); code != 200 {
			t.Fatalf("rename: %d %s", code, b)
		}
		if run := w.start(fid, vid, "ann", "", "k1"); w.ends(run) != fl.RunCompleted {
			t.Fatalf("renamed: %v", w.steps(run))
		}
		again, v2 := w.flow("refund", defOf(mkStep))
		if run := w.start(again, v2, "ann", "", "k2"); w.ends(run) != fl.RunIncident {
			t.Fatalf("a flow made again under the name holds the rows of the old one")
		}
	})
}

// TestRefusalIsIncidentStepsKept: a call the api refuses (the refund is paid already) is kept on its step as status, code and field codes, never
// the sentence; the run is an incident and the steps before it stay.
func TestRefusalIsIncidentStepsKept(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		paid := w.make("/refunds", `{"amount":40}`)
		_, h, _ := hdo(t, "GET", w.base+"/refunds/"+paid, "")
		if code, _, b := hdo(t, "POST", w.base+"/refunds/"+paid+"/pay", "", "If-Match", h.Get("ETag")); code != 200 {
			t.Fatalf("pay: %d %s", code, b)
		}
		fid, vid := w.flow("refund", defOf(mkStep, `{"stepId":"again","operationId":"pay_refund","parameters":{"id":"`+paid+`"}}`))
		w.rows(fid)
		run := w.start(fid, vid, "bob", "", "k1")
		if got := w.ends(run); got != fl.RunIncident {
			t.Fatalf("%s: %v", got, w.steps(run))
		}
		st := w.steps(run)
		if st["mk"]["status"] != fl.StepCompleted || st["again"]["status"] != fl.StepFailed {
			t.Fatalf("%v", st)
		}
		b, _ := json.Marshal(st["again"]["outcome"])
		if !strings.Contains(string(b), `"code":"action_refused"`) || strings.Contains(string(b), "detail") {
			t.Errorf("the outcome keeps %s", b)
		}
	})
}

// tap wraps the api of the engine's handler for the next delivery: f sees each request and may answer in place of the api.
func tap(t *testing.T, f func(next http.Handler, w http.ResponseWriter, r *http.Request)) {
	t.Helper()
	was := tuneOf(t).FlowTap.Load()
	wrap := func(h http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { f(h, w, r) })
	}
	tuneOf(t).FlowTap.Store(&wrap)
	t.Cleanup(func() { tuneOf(t).FlowTap.Store(was) })
}

// TestUnknownOutcomeResendsSameKey: a send whose answer is lost (the effect landed, the caller was told 503) is sent again under the same
// Idempotency-Key: one refund, and the run goes on.
func TestUnknownOutcomeResendsSameKey(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		var mu sync.Mutex
		var keys []string
		var lost bool
		tuneOf(t).FlowPoll.Set(50 * time.Millisecond)
		t.Cleanup(func() { tuneOf(t).FlowPoll.Set(0) })
		tap(t, func(next http.Handler, w http.ResponseWriter, r *http.Request) {
			if r.Method != "POST" || r.URL.Path != "/refunds" {
				next.ServeHTTP(w, r)
				return
			}
			mu.Lock()
			keys = append(keys, r.Header.Get("Idempotency-Key"))
			first := !lost
			lost = true
			mu.Unlock()
			if first {
				next.ServeHTTP(httptest.NewRecorder(), r) // it lands
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			next.ServeHTTP(w, r)
		})
		w := newFlowWorld(t, mk)
		fid, vid := w.flow("refund", defOf(mkStep))
		w.rows(fid)
		run := w.start(fid, vid, "bob", "", "k1")
		if got := w.ends(run); got != fl.RunCompleted {
			t.Fatalf("%s: %v", got, w.steps(run))
		}
		mu.Lock()
		defer mu.Unlock()
		if len(keys) != 2 || keys[0] == "" || keys[0] != keys[1] || keys[0] != run+":mk:1" {
			t.Errorf("keys %v", keys)
		}
		if n := len(w.refunds()); n != 1 {
			t.Errorf("%d refunds", n)
		}
	})
}

// TestDelaySurvivesRestart: the row of a delay step is its timer, made once by whichever runner first reaches it: a second runner (another
// delivery of the run, as after a restart) finds it and waits for the same instant; the run ends once, after the delay.
func TestDelaySurvivesRestart(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		const delay = 5 * time.Second // the second runner below must come before it ends, on a loaded machine too
		fid, vid := w.flow("refund", defOf(`{"stepId":"wait","delay":"5s"}`, mkStep))
		w.rows(fid)
		t0 := time.Now()
		run := w.start(fid, vid, "bob", "", "k1")
		eventually(t, "the row of the delay", func() bool { return w.steps(run)["wait"] != nil })
		second := &driver.Runner{Engine: w.app.flow, Ctx: w.app.carry(t.Context()), API: w.app.engineAPI, ID: run}
		if err := second.Drive(); err == nil {
			t.Error("the second runner did not wait")
		}
		if n := len(w.steps(run)); n != 1 || len(w.refunds()) != 0 {
			t.Fatalf("the second runner made rows or refunds: %v %v", w.steps(run), w.refunds())
		}
		if got := w.ends(run); got != fl.RunCompleted || time.Since(t0) < delay || len(w.refunds()) != 1 {
			t.Fatalf("%s after %v: %v", got, time.Since(t0), w.refunds())
		}
	})
}

// TestOneRunPerRecordIsCopiedAndASecondTriggerIsSkipped (the rest of S03b): a run copies the option of its flow when it is made; while a run of the
// flow is live for a record a second trigger makes none, and a newer version that is activated meanwhile changes nothing; a flow that turned the
// option off has a run for each trigger.
func TestOneRunPerRecordIsCopiedAndASecondTriggerIsSkipped(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		const rec = "7c9e6679-7425-40de-944b-e07fc1f90ae7"
		fid, v1 := w.flow("one", defOf(`{"stepId":"hold","delay":"1h"}`))
		activate := w.activateVersion
		activate(v1)
		first := w.start(fid, v1, "bob", rec, "k1")
		if first == "" || w.run(first)["one_run_per_record"] != true {
			t.Fatalf("the first run %q: %v", first, w.run(first))
		}
		if second := w.start(fid, v1, "bob", rec, "k2"); second != "" {
			t.Errorf("a second trigger made the run %s", second)
		}
		v2 := w.make("/flow_versions", `{"flow_id":"`+fid+`","definition":`+defOf(`{"stepId":"hold","delay":"2h"}`)+`}`)
		activate(v2)
		if third := w.start(fid, v2, "bob", rec, "k3"); third != "" {
			t.Errorf("after the new version was activated a trigger made the run %s", third)
		}
		many := w.make("/flows", `{"name":"many","one_run_per_record":false}`)
		mv := w.make("/flow_versions", `{"flow_id":"`+many+`","definition":`+defOf(`{"stepId":"hold","delay":"1h"}`)+`}`)
		a, b := w.start(many, mv, "bob", rec, "m1"), w.start(many, mv, "bob", rec, "m2")
		if a == "" || b == "" || w.run(a)["one_run_per_record"] != false {
			t.Errorf("a flow that allows many: %q %q %v", a, b, w.run(a))
		}
	})
}

// A Bill is paid by a move whose Hook writes a Stub: the write of the Hook is made as whoever made the move.
type Bill struct{ Schema }

func (Bill) Fields() []Field {
	return []Field{Enum("status").Values("open", "paid").Default("open")}
}
func (Bill) Actions() []Action { return []Action{Act("pay").Sets("status", "paid").From("open")} }
func (Bill) Hook() Hook {
	return func(ctx context.Context, req Request, _ map[string]any) error {
		if req.Action != "pay" {
			return nil
		}
		_, err := WriterFrom(ctx).Create("stub", map[string]any{"note": "paid"})
		return err
	}
}

type Stub struct{ Schema }

func (Stub) Fields() []Field { return []Field{String("note").MaxLen(20).Default("")} }

func init() {
	rowsOf[reflect.TypeOf(Bill{})] = "[" + allowRow + "]"
	rowsOf[reflect.TypeOf(Stub{})] = "[" + allowRow + "]"
}

// stubReads let anyone read the stubs and nothing else.
const stubReads = `{"key":"read","when":{"field":"$request.action","in":["get","list"]},"then":{"effect":"allow"}}`

// TA5 (old TestAHooksWriteInAStepIsJudgedAsTheFlow): the write a Hook makes while a step's call runs is judged as the flow, not as a person and not
// as the core: its rows ask the flow's id and its Outer is the request of the move that hook belongs to. Where the rows of the stub name the flow the
// run pays; where they do not, the hook's write is refused, the move is rolled back and the step keeps the refusal.
func TestAHooksWriteInAStepIsJudgedAsTheFlow(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		var mu sync.Mutex
		var seen []Request
		w := worldOf(t, mk, []Interface{Bill{}, Stub{}}, owned, withOpenFlowRules(), asAnnUnlessOwner, withSpy("stub", func(_ context.Context, req Request) {
			mu.Lock()
			defer mu.Unlock()
			seen = append(seen, req)
		}))
		a := w.app
		fid, vid := w.flow("bills", defOf(`{"stepId":"pay","operationId":"pay_bill","parameters":{"id":"`+w.make("/bills", `{}`)+`"}}`))
		activate(t, a, "", Bill{}, refundRows(fid))
		activate(t, a, "", Stub{}, `[{"key":"flow","when":{"field":"$actor.id","eq":"`+fid+`"},"then":{"effect":"allow"}},`+stubReads+`]`)
		if code, _ := w.call("POST", "/stubs", `{}`); code != 403 {
			t.Fatalf("ann may make a stub herself: %d", code)
		}
		mu.Lock()
		seen = nil
		mu.Unlock()
		run := w.start(fid, vid, "bob", "", "k1")
		if got := w.ends(run); got != fl.RunCompleted {
			t.Fatalf("%s: %v", got, w.steps(run))
		}
		mu.Lock()
		if len(seen) != 1 {
			t.Fatalf("the rows of the stub were asked %d times: %v", len(seen), seen)
		}
		got := seen[0]
		mu.Unlock()
		if got.Actor != fid || got.Via != "bob" || got.Kind != KindService || got.Op != OpCreate || got.Outer == nil || got.Outer.Resource != "bill" ||
			got.Outer.Action != "pay" || got.Outer.Actor != fid || got.Outer.Outer != nil {
			t.Fatalf("the hook's write was judged as %+v (outer %+v)", got, got.Outer)
		}
		if _, page := w.call("GET", "/stubs", ""); len(page["items"].([]any)) != 1 {
			t.Fatalf("stubs: %v", page)
		}

		// the rows of the stub no longer name the flow: the hook's write is refused, so the move is too
		activate(t, a, "", Stub{}, `[`+stubReads+`]`)
		bill2 := w.make("/bills", `{}`)
		fid2, v2 := w.flow("bills2", defOf(`{"stepId":"pay","operationId":"pay_bill","parameters":{"id":"`+bill2+`"}}`))
		activate(t, a, "", Bill{}, refundRows(fid2))
		run2 := w.start(fid2, v2, "bob", "", "k2")
		if got := w.ends(run2); got != fl.RunIncident {
			t.Fatalf("%s: %v", got, w.steps(run2))
		}
		if st := w.steps(run2)["pay"]; st["status"] != fl.StepFailed {
			t.Fatalf("the step: %v", st)
		}
		if _, m := w.call("GET", "/bills/"+bill2, ""); m["status"] != "open" {
			t.Fatalf("the bill is %v: the refused hook write did not roll the move back", m["status"])
		}
		if _, page := w.call("GET", "/stubs", ""); len(page["items"].([]any)) != 1 {
			t.Fatalf("stubs: %v", page)
		}
	})
}

// TestTheSendClockDefaults: with no seam set, W is 23 hours and one send's deadline 30 seconds (docs/flow.md, "Retry and terminate"), so L, from which an
// unknown outcome may be settled, is a minute; each seam set changes its own, and Set(0) gives the default back.
func TestTheSendClockDefaults(t *testing.T) {
	t.Parallel()
	var none *tuning
	if got := none.sending(); got != (fl.Sending{Window: 23 * time.Hour, Deadline: 30 * time.Second}) || got.Landing() != time.Minute {
		t.Errorf("the defaults %+v, L %v", got, got.Landing())
	}
	tu := new(tuning)
	tu.FlowKeyWindow.Set(time.Hour)
	tu.FlowSendDeadline.Set(time.Second)
	if got := tu.sending(); got != (fl.Sending{Window: time.Hour, Deadline: time.Second}) {
		t.Errorf("the seams set: %+v", got)
	}
	tu.FlowSendDeadline.Set(0)
	if got := tu.sending(); got.Deadline != 30*time.Second {
		t.Errorf("Set(0): %+v", got)
	}
}

// TestTheKeyWindowEndsInOutcomeUnknown: a send whose answer never comes is sent again under the same key only while now + L < its first send + the
// window the receiving app remembers the key (flowKeyWindow, shortened here; L twice the deadline of a send), by the database's clock; past it the step
// is failed `outcome_unknown` and the run is an incident: a person decides. Every send is stamped on the row.
func TestTheKeyWindowEndsInOutcomeUnknown(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		var mu sync.Mutex
		var keys []string
		tuneOf(t).FlowPoll.Set(40 * time.Millisecond)
		tuneOf(t).FlowKeyWindow.Set(2500 * time.Millisecond)
		tuneOf(t).FlowSendDeadline.Set(100 * time.Millisecond) // L = 200 ms
		t.Cleanup(func() { tuneOf(t).FlowPoll.Set(0); tuneOf(t).FlowKeyWindow.Set(0); tuneOf(t).FlowSendDeadline.Set(0) })
		tap(t, func(next http.Handler, w http.ResponseWriter, r *http.Request) {
			if r.Method != "POST" || r.URL.Path != "/refunds" {
				next.ServeHTTP(w, r)
				return
			}
			mu.Lock()
			keys = append(keys, r.Header.Get("Idempotency-Key"))
			mu.Unlock()
			w.WriteHeader(http.StatusServiceUnavailable) // never lands, never answers
		})
		w := newFlowWorld(t, mk)
		fid, vid := w.flow("refund", defOf(mkStep))
		w.rows(fid)
		t0 := time.Now()
		run := w.start(fid, vid, "bob", "", "k1")
		if got := w.ends(run); got != fl.RunIncident {
			t.Fatalf("%s: %v", got, w.steps(run))
		}
		if time.Since(t0) < 2300*time.Millisecond { // W - L
			t.Errorf("the run ended inside the key window: %v", time.Since(t0))
		}
		st := w.steps(run)["mk"]
		b, _ := json.Marshal(st["outcome"])
		if st["status"] != fl.StepFailed || !strings.Contains(string(b), `"code":"outcome_unknown"`) {
			t.Fatalf("the step: %v", st)
		}
		first, err1 := time.Parse(time.RFC3339Nano, driver.Str(st, fl.FieldSentAt))
		last, err2 := time.Parse(time.RFC3339Nano, driver.Str(st, fl.FieldLastSentAt))
		mu.Lock()
		defer mu.Unlock()
		if len(keys) < 2 || st[fl.FieldSends] != float64(len(keys)) || err1 != nil || err2 != nil || !last.After(first) || last.Add(200*time.Millisecond).After(first.Add(2500*time.Millisecond)) {
			t.Errorf("the send was not repeated inside the window: %v; the row %v", keys, st)
		}
		for _, k := range keys {
			if k != run+":mk:1" {
				t.Errorf("key %q", k)
			}
		}
		if n := len(w.refunds()); n != 0 {
			t.Errorf("%d refunds", n)
		}
	})
}

// TestRetiredVersionFinishes: a run keeps the version it started with, though a newer one is active (and it retired its own) meanwhile.
func TestRetiredVersionFinishes(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		fid, v1 := w.flow("refund", defOf(delayed, mkStep))
		w.rows(fid)
		v2 := w.make("/flow_versions", `{"flow_id":"`+fid+`","definition":`+defOf(`{"stepId":"other","delay":"1h"}`)+`}`)
		move := w.activateVersion
		move(v1)
		run := w.start(fid, v1, "bob", "", "k1")
		move(v2) // v1 is retired while its run waits
		if got := w.ends(run); got != fl.RunCompleted || len(w.refunds()) != 1 {
			t.Fatalf("%s %v", got, w.steps(run))
		}
	})
}

// rwf-4: SetStatus writes the incident_code as driver.IncidentCodeText cuts it: a run moved to incident with a code that a 40-byte cut would split in
// a rune keeps it whole or drops it, never as invalid text (a cut at the write, not in IncidentCodeText, would make U+FFFD of it).
func TestSetStatusWritesTheIncidentCodeCutAtARune(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		tuneOf(t).FlowStopped.Store(true)
		t.Cleanup(func() { tuneOf(t).FlowStopped.Store(false) })
		w := newFlowWorld(t, mk)
		fid, vid := w.flow("incident_code", defOf(`{"stepId":"hold","delay":"1h"}`))
		w.rows(fid)
		run := w.start(fid, vid, "bob", "", "k1")
		r := &driver.Runner{Engine: w.app.flow, Ctx: w.app.carry(t.Context()), API: w.app.engineAPI, ID: run}
		_, tag, ok := r.Get("/flow_runs/" + run)
		if !ok {
			t.Fatal("the run is not there")
		}
		if err := r.SetStatus(tag, fl.RunIncident, "", strings.Repeat("a", 39)+"đ"); err != nil {
			t.Fatalf("SetStatus: %v", err)
		}
		if got := w.run(run)["incident_code"]; got != strings.Repeat("a", 39) {
			t.Errorf("the incident_code is %q, want the 39 letters", got)
		}
	})
}

// W5-F F12 (558 L2): the incident_code of a run is cut at 40 bytes, at a rune: a two-byte rune that the cut would split is dropped whole.
func TestIncidentCodeIsCutAtARune(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ in, want string }{
		{"short", "short"},
		{strings.Repeat("a", 40), strings.Repeat("a", 40)},
		{strings.Repeat("a", 39) + "đ", strings.Repeat("a", 39)},
		{strings.Repeat("a", 38) + "đb", strings.Repeat("a", 38) + "đ"},
	} {
		if got := driver.IncidentCodeText(c.in); got != c.want || !utf8.ValidString(got) {
			t.Errorf("IncidentCodeText(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}
