// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	fl "github.com/agentum-cloud/z0/internal/flow"
	"github.com/agentum-cloud/z0/internal/flow/driver"
	"github.com/agentum-cloud/z0/internal/outbox"
)

// The steps: `when`, `end`, the values, the evaluate step and `expect`, as docs/flow.md, "The definition", says them (laws: FlowSteps v3).

const trigUpdate = `"trigger":{"type":"refund.update"},`

// decidedNow is the member a test's own step or wait row gives as the instant it was decided at (required, 18.54 L2).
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
		w, fid, vid := evalWorld(t, mk)
		run := w.startIn(map[string]any{"amount": 40}, fid, vid, "bob", "", "k40")
		if s := w.ends(run); s != fl.RunCompleted {
			t.Fatalf("%s: %v", s, w.steps(run))
		}
		out, _ := w.steps(run)["check"]["outcome"].(map[string]any)
		ok, _ := out["ok"].(map[string]any)
		if ok["effect"] != "deny" || ok["row"] != "short" || ok["version_id"] == nil || ok["version_id"] == "" {
			t.Errorf("the outcome keeps %v", out)
		}
	})
}

// TestEvaluateKeepsIdsOnly: the row of an evaluate step keeps the key of the row that answered and the id of the version, as strings, and nothing the
// answer says of the table: a reader of flow_steps may not read the decisions.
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
		if s := w.ends(run); s != fl.RunCompleted {
			t.Fatalf("%s: %v", s, w.steps(run))
		}
		out, _ := w.steps(run)["check"]["outcome"].(map[string]any)
		ok, _ := out["ok"].(map[string]any)
		b, _ := json.Marshal(out)
		if strings.Contains(string(b), "table-content") {
			t.Errorf("the step keeps what the table says: %s", b)
		}
		if _, isMap := ok["row"].(map[string]any); isMap || ok["effect"] != "deny" || ok["version_id"] == nil {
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
		// 18.54 L2: a row is decided at an instant it keeps, required: one without it is refused at the write, never met later as an incident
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
