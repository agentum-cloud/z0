// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	fl "github.com/agentum-cloud/z0/internal/flow"
	"github.com/agentum-cloud/z0/internal/model"
)

// A run that has waited acts as it did before it waited, on its pinned version: the flow's account on behalf of its starter, judged by the
// rows of today. Whoever's write woke it lends it nothing, and what an agent may do stays bounded through the wait (scenario 18).

// A Chargeback is approved by a move whose Hook writes who approved: approved_kind is the kind of the approver as the request carried it, never a
// value of the body (z0's Generated() is a value the database gives; a field only a Hook keeps is what a Hook is for).
type Chargeback struct{ Schema }

// chargebackNoPay is true for the app that starts again without the operation pay (TestRemovedOperationIncident).
var chargebackNoPay bool

func (Chargeback) Fields() []Field {
	return []Field{
		Int("amount").Min(0),
		Enum("status").Values("new", "approved", "paid").Default("new").Strict().Filter(),
		String("approved_kind").MaxLen(20).Optional(),
	}
}

func (Chargeback) Actions() []Action {
	ms := []Action{Act("approve").Sets("status", "approved").From("new")}
	if !chargebackNoPay {
		ms = append(ms, Act("pay").Sets("status", "paid").From("approved"))
	}
	return ms
}

func (Chargeback) Hook() Hook {
	return func(_ context.Context, req Request, rec map[string]any) error {
		switch {
		case req.Op == OpDelete || req.Op == OpRestore:
		case req.Action == "approve":
			rec["approved_kind"] = string(req.Kind)
		case req.Old == nil && rec["approved_kind"] != nil, req.Old != nil && rec["approved_kind"] != req.Old["approved_kind"]:
			return errors.New("approved_kind is written by the approval alone")
		}
		return nil
	}
}

// A Remittance is the payment of a chargeback.
type Remittance struct{ Schema }

func (Remittance) Fields() []Field { return []Field{Int("amount").Min(0)} }
func (Remittance) Edges() []Edge   { return []Edge{To("chargeback", Chargeback{})} }

func init() {
	rowsOf[reflect.TypeOf(Chargeback{})] = "[" + allowRow + "]"
	rowsOf[reflect.TypeOf(Remittance{})] = "[" + allowRow + "]"
}

// asTestActor makes the request of the actor of the header X-Test-Actor, id:kind or id:kind:via (an agent that acts for the person id); none is
// ann, a person, unless the request already has an actor.
var asTestActor = WithMiddleware(func(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if h := r.Header.Get("X-Test-Actor"); h != "" {
			id, rest, _ := strings.Cut(h, ":")
			kind, via, _ := strings.Cut(rest, ":")
			r = r.WithContext(model.WithActor(r.Context(), model.Actor{ID: id, Kind: Kind(kind), Via: via}))
		} else if model.ActorFrom(r.Context()).ID == "" {
			r = r.WithContext(model.WithActor(r.Context(), model.Actor{ID: "ann", Kind: KindPerson}))
		}
		next.ServeHTTP(w, r)
	})
})

// chargebackRows: people do everything; an agent makes, reads, patches and approves, but never what it made itself; the flow reads, and pays
// only a chargeback a person approved; extra rows are added (a deny among them wins).
func chargebackRows(fid string, extra ...string) string {
	rows := append(chargebackBase(fid), `{"key":"flow-pays","when":{"all":[{"field":"$actor.id","eq":"`+fid+`"},{"field":"$request.action","eq":"pay"},{"field":"approved_kind","eq":"person"}]},"then":{"effect":"allow"}}`)
	return "[" + strings.Join(append(rows, extra...), ",") + "]"
}

// chargebackBase are the rows that name no move of the pay: a table that names an operation the app no longer has is refused at its start.
func chargebackBase(fid string) []string {
	return []string{
		`{"key":"people","when":{"field":"$request.kind","eq":"person"},"then":{"effect":"allow"}}`,
		`{"key":"agents","when":{"all":[{"field":"$request.kind","eq":"agent"},{"field":"$request.action","in":["create","get","list","patch","approve"]}]},"then":{"effect":"allow"}}`,
		`{"key":"no-self-approve","when":{"all":[{"field":"$request.action","eq":"approve"},{"field":"created_by","eq":{"ref":"$actor.id"}}]},"then":{"effect":"deny"}}`,
		`{"key":"flow-reads","when":{"all":[{"field":"$actor.id","eq":"` + fid + `"},{"field":"$request.action","in":["get","list"]}]},"then":{"effect":"allow"}}`,
	}
}

// remittanceTable: people do everything; the flow makes a remittance of a chargeback a person approved (an input counts those).
func remittanceTable(fid string) map[string]any {
	t := tableOf(`[{"key":"people","when":{"field":"$request.kind","eq":"person"},"then":{"effect":"allow"}},` +
		`{"key":"flow-pays","when":{"all":[{"field":"$actor.id","eq":"` + fid + `"},{"field":"$request.action","eq":"create"},{"field":"$input.approved","gte":1}]},"then":{"effect":"allow"}}]`)
	t["inputs"] = json.RawMessage(`[{"name":"approved","value":{"count":{"resource":"chargeback","where":{"all":[` +
		`{"field":"id","eq":{"ref":"$record.chargeback_id"}},{"field":"approved_kind","eq":"person"}]}}}}]`)
	return t
}

const (
	cbWait   = `{"stepId":"approval","wait":{"record":{"resource":"chargeback","id":"$input.id"},"until":{"field":"status","eq":"approved"},"timeout":"1h"}}`
	cbPay    = `{"stepId":"pay","operationId":"pay_chargeback","parameters":{"id":"$input.id"}}`
	cbLook   = `{"stepId":"look","operationId":"get_chargeback","parameters":{"id":"$input.id"},"outputs":{"amt":"$response.body#/amount"}}`
	cbRemit  = `{"stepId":"remit","operationId":"create_remittance","requestBody":{"chargeback_id":"$input.id","amount":"$steps.look.amt"}}`
	cbRemit1 = `{"stepId":"remit","operationId":"create_remittance","requestBody":{"chargeback_id":"$input.id","amount":1}}`
)

func cbDef(steps ...string) string {
	return `{"trigger":{"type":"chargeback.create"},"steps":[` + strings.Join(steps, ",") + `]}`
}

// seenReq is one request the rules were asked, with who the context said was acting.
type seenReq struct {
	req Request
	p   Principal
}

func newAuthWorld(t *testing.T, mk appMaker, extra ...Option) *flowWorld {
	t.Helper()
	return worldOf(t, mk, []Interface{Chargeback{}, Remittance{}}, append([]Option{owned, withOpenFlowRules(), asTestActor}, extra...)...)
}

// setUp makes the flow of the definition with the rows that let it work, and puts its version in force: a write of a chargeback now starts a run.
func (w *flowWorld) setUp(def string, extraRows ...string) (fid, vid string) {
	w.t.Helper()
	fid, vid = w.flow("refunds", def)
	activate(w.t, w.app, "", Chargeback{}, chargebackRows(fid, extraRows...))
	activateTable(w.t, w.app, "", Remittance{}, remittanceTable(fid))
	w.activateVersion(vid)
	return fid, vid
}

// as is a request of who (id:kind); a body is JSON.
func (w *flowWorld) as(who, method, path, body string, h ...string) (int, http.Header, string) {
	w.t.Helper()
	return hdo(w.t, method, w.base+path, body, append([]string{"X-Test-Actor", who}, h...)...)
}

func (w *flowWorld) chargeback(who string, amount int) string {
	w.t.Helper()
	code, _, b := w.as(who, "POST", "/chargebacks", `{"amount":`+itoa(amount)+`}`)
	var r struct{ ID string }
	if err := json.Unmarshal([]byte(b), &r); code != 201 || err != nil {
		w.t.Fatalf("%s makes a chargeback: %d %s", who, code, b)
	}
	return r.ID
}

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }

// approve is the move approve by who, with the version of the record now; it answers the status, the headers and the body.
func (w *flowWorld) approve(who, id, body string) (int, http.Header, string) {
	w.t.Helper()
	return w.as(who, "POST", "/chargebacks/"+id+"/approve", body, "If-Match", w.etag("/chargebacks/"+id))
}

func (w *flowWorld) record(path string) map[string]any {
	w.t.Helper()
	_, m := w.call("GET", path, "")
	return m
}

func (w *flowWorld) remittances() []map[string]any {
	_, page := w.call("GET", "/remittances", "")
	var out []map[string]any
	items, _ := page["items"].([]any)
	for _, x := range items {
		out = append(out, x.(map[string]any))
	}
	return out
}

// theRun is the only run of the flow, once the trigger has made it.
func (w *flowWorld) theRun(fid string) string {
	w.t.Helper()
	return w.waitRuns(fid, 1)[0]["id"].(string)
}

// parked waits for the run to be waiting for its chargeback.
func (w *flowWorld) parked(run string) {
	w.t.Helper()
	eventually(w.t, "the wait is made", func() bool { return w.waitStatus(run) == fl.WaitWaiting })
}

// payCalls counts the sends of the move pay and keeps the headers of the last.
type payCalls struct {
	mu   sync.Mutex
	n    int
	hdr  http.Header
	path string
}

func tapPays(t *testing.T) *payCalls {
	t.Helper()
	c := &payCalls{}
	tap(t, func(next http.Handler, wr http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/pay") {
			c.mu.Lock()
			c.n, c.hdr, c.path = c.n+1, r.Header.Clone(), r.URL.Path
			c.mu.Unlock()
		}
		next.ServeHTTP(wr, r)
	})
	return c
}

func (c *payCalls) count() int { c.mu.Lock(); defer c.mu.Unlock(); return c.n }

// TestWakerNotPrincipal: the run acts as its flow on behalf of its starter before and after the wait, and the person whose approval woke it is in
// no request the run makes: pay's $actor is the flow, $actor.via the starter, and the approver is nowhere in its chain. The laws: FlowAuthority
// waker_not_in_run_request and person_approves_run_pays.
func TestWakerNotPrincipal(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		quickPoll(t)
		var mu sync.Mutex
		var seen []seenReq
		spy := func(ctx context.Context, req Request) {
			p, _ := PrincipalFrom(ctx)
			mu.Lock()
			seen = append(seen, seenReq{req, p})
			mu.Unlock()
		}
		w := newAuthWorld(t, mk, withSpy("chargeback", spy), withSpy("remittance", spy))
		fid, _ := w.setUp(cbDef(cbWait, cbRemit1))
		rec := w.chargeback("bob:person", 150)
		run := w.theRun(fid)
		w.parked(run)
		if code, _, b := w.approve("carol:person", rec, ""); code != 200 {
			t.Fatalf("approve: %d %s", code, b)
		}
		if got := w.ends(run); got != fl.RunCompleted || len(w.remittances()) != 1 {
			t.Fatalf("%s: %v %v", got, w.steps(run), w.remittances())
		}
		mu.Lock()
		got := append([]seenReq(nil), seen...) // the spy takes mu again for every request below
		mu.Unlock()
		var asFlow, paid int
		var byCarol []Request
		for _, s := range got {
			switch s.req.Actor {
			case fid:
				asFlow++
				if s.p.Actor != fid || s.p.Via != "bob" || s.p.Kind != KindService || s.req.Via != "bob" {
					t.Errorf("a request of the run: actor %q via %q kind %q (the request says via %q)", s.p.Actor, s.p.Via, s.p.Kind, s.req.Via)
				}
				if s.req.Resource == "remittance" && s.req.Op == OpCreate {
					paid++
				}
			case "carol":
				byCarol = append(byCarol, s.req)
			}
			if s.p.Via == "carol" || s.req.Via == "carol" {
				t.Errorf("the approver is in the chain of a request: %+v", s.req)
			}
		}
		for _, r := range byCarol { // what carol did is her approval and nothing the run made
			if r.Resource != "chargeback" || r.Old["status"] != "new" || r.New["status"] != "approved" { // the write of the approval
				t.Errorf("a request of the approver that is not her approval: %+v", r)
			}
		}
		if len(byCarol) == 0 || paid == 0 || asFlow < 3 { // her approve; the pay (asked before the send and at it); the wait's reads
			t.Errorf("requests of carol %d, pays %d, requests of the flow %d", len(byCarol), paid, asFlow)
		}
		if r := w.remittances()[0]; r["created_by"] != fid || r["created_kind"] != string(KindService) || r["created_via"] != "bob" {
			t.Errorf("the payment was made by %v (%v, via %v)", r["created_by"], r["created_kind"], r["created_via"])
		}
	})
}

// TestAgentCreatedPersonApprovedPaysOnce (scenario 18 as one run): an agent makes the chargeback, the run waits, a person approves, the pay row
// reads approved_kind eq person, and pay is sent once, with the If-Match of the version read when the step's row was made.
func TestAgentCreatedPersonApprovedPaysOnce(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		quickPoll(t)
		pays := tapPays(t)
		w := newAuthWorld(t, mk)
		fid, _ := w.setUp(cbDef(cbWait, cbPay))
		rec := w.chargeback("bot:agent", 150)
		run := w.theRun(fid)
		w.parked(run)
		if r := w.record("/chargebacks/" + rec); r["created_kind"] != string(KindAgent) || r["status"] != "new" {
			t.Fatalf("the agent's chargeback: %v", r)
		}
		code, h, b := w.approve("carol:person", rec, "")
		if code != 200 {
			t.Fatalf("approve: %d %s", code, b)
		}
		if got := w.ends(run); got != fl.RunCompleted {
			t.Fatalf("%s: %v", got, w.steps(run))
		}
		if r := w.record("/chargebacks/" + rec); r["status"] != "paid" || r["approved_kind"] != string(KindPerson) {
			t.Errorf("the chargeback: %v", r)
		}
		pays.mu.Lock()
		defer pays.mu.Unlock()
		row := w.steps(run)["pay"]
		if pays.n != 1 || pays.hdr.Get("Idempotency-Key") != run+":pay:1" || pays.hdr.Get("If-Match") != h.Get("ETag") || row["if_match"] != h.Get("ETag") {
			t.Errorf("%d sends, key %q, If-Match %q, the version after the approval %q, the row's %v", pays.n, pays.hdr.Get("Idempotency-Key"), pays.hdr.Get("If-Match"), h.Get("ETag"), row["if_match"])
		}
	})
}

// TestAgentSelfApprove403: the agent that made the chargeback may not approve it (a row), nor write the mark itself (the Hook): the answers are
// refusals, the record is as it was, and the run still waits; a person's approval then pays.
func TestAgentSelfApprove403(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		quickPoll(t)
		pays := tapPays(t)
		w := newAuthWorld(t, mk)
		fid, _ := w.setUp(cbDef(cbWait, cbPay))
		rec := w.chargeback("bot:agent", 150)
		run := w.theRun(fid)
		w.parked(run)
		if code, _, b := w.approve("bot:agent", rec, `{"approved_kind":"person"}`); code != 400 {
			t.Errorf("the agent approves its own and names the mark: %d %s", code, b)
		}
		if code, _, b := w.approve("bot:agent", rec, ""); code != 403 {
			t.Errorf("the agent approves its own: %d %s", code, b)
		}
		if code, _, b := w.as("bot:agent", "PATCH", "/chargebacks/"+rec, `{"approved_kind":"person"}`, "If-Match", w.etag("/chargebacks/"+rec), "Content-Type", "application/merge-patch+json"); code == 200 {
			t.Errorf("the agent writes the mark: %d %s", code, b)
		}
		time.Sleep(500 * time.Millisecond)
		if r := w.record("/chargebacks/" + rec); r["status"] != "new" || r["approved_kind"] != nil {
			t.Fatalf("the chargeback changed: %v", r)
		}
		if s, _ := w.run(run)["status"].(string); s != fl.RunRunning || w.waitStatus(run) != fl.WaitWaiting || pays.count() != 0 {
			t.Fatalf("the run %v, the wait %v, %d sends", w.run(run)["status"], w.waits(run), pays.count())
		}
		if code, _, b := w.approve("carol:person", rec, ""); code != 200 {
			t.Fatalf("approve: %d %s", code, b)
		}
		if got := w.ends(run); got != fl.RunCompleted || pays.count() != 1 {
			t.Fatalf("%s: %v, %d sends", got, w.steps(run), pays.count())
		}
	})
}

// TestApprovedKindGenerated: the mark is the approver's kind as the request carried it. Another agent may approve (a row lets it), and whatever its
// body says the mark is agent: a create or a patch that names the mark is refused, and the pay stays refused by the row: the run is an incident
// and nothing was sent.
func TestApprovedKindGenerated(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		quickPoll(t)
		pays := tapPays(t)
		w := newAuthWorld(t, mk)
		fid, _ := w.setUp(cbDef(cbWait, cbPay))
		if code, _, b := w.as("bot:agent", "POST", "/chargebacks", `{"amount":150,"approved_kind":"person"}`); code == 201 {
			t.Fatalf("a create that names the mark: %d %s", code, b)
		}
		rec := w.chargeback("bot:agent", 150)
		run := w.theRun(fid)
		w.parked(run)
		if code, _, b := w.approve("bot2:agent", rec, `{"approved_kind":"person"}`); code != 400 {
			t.Fatalf("the second agent approves and names the mark: %d %s", code, b)
		}
		if code, _, b := w.approve("bot2:agent", rec, ""); code != 200 {
			t.Fatalf("the second agent approves: %d %s", code, b)
		}
		if r := w.record("/chargebacks/" + rec); r["approved_kind"] != string(KindAgent) || r["status"] != "approved" {
			t.Fatalf("the chargeback: %v", r)
		}
		if got := w.ends(run); got != fl.RunIncident {
			t.Fatalf("%s: %v", got, w.steps(run))
		}
		if st := w.steps(run); st["approval"]["status"] != fl.StepCompleted || st["pay"]["status"] != fl.StepFailed || codeOf(st["pay"]) != fl.IncidentNotAllowed || pays.count() != 0 { // 18.38: the refused pay has a failed row
			t.Errorf("steps %v, %d sends", st, pays.count())
		}
		if r := w.run(run); r["node"] != "pay" || r["incident_code"] != fl.IncidentNotAllowed {
			t.Errorf("the run says %v at %v", r["incident_code"], r["node"])
		}
		if r := w.record("/chargebacks/" + rec); r["status"] != "approved" {
			t.Errorf("the agent's approval was paid: %v", r)
		}
	})
}

// TestHiddenRecordIncident: a row that changes while the run waits hides the chargeback from the run's account: the next settle finds it as a
// record that is not there (FlowWait: a record that cannot be read is not found), the wait ends gone, the run is an incident and nothing is sent.
// The code is wait_read_refused: the record is there, the account may not read it (a deleted one is wait_record_gone, the next test).
func TestHiddenRecordIncident(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		quickPoll(t)
		pays := tapPays(t)
		w := newAuthWorld(t, mk)
		fid, _ := w.setUp(cbDef(cbWait, cbPay))
		rec := w.chargeback("bob:person", 150)
		run := w.theRun(fid)
		w.parked(run)
		activate(t, w.app, "", Chargeback{}, chargebackRows(fid, `{"key":"hide","when":{"all":[{"field":"$actor.id","eq":"`+fid+`"},{"field":"$request.action","in":["get","list"]}]},"then":{"effect":"deny"}}`))
		if code, _, b := w.approve("carol:person", rec, ""); code != 200 {
			t.Fatalf("approve: %d %s", code, b)
		}
		if got := w.ends(run); got != fl.RunIncident {
			t.Fatalf("%s: %v", got, w.steps(run))
		}
		if st := w.steps(run); w.waitStatus(run) != fl.WaitGone || codeOf(st["approval"]) != fl.IncidentWaitReadRefused || st["pay"] != nil || pays.count() != 0 {
			t.Errorf("the wait %v, the steps %v, %d sends", w.waits(run), st, pays.count())
		}
		if r := w.run(run); r["node"] != "approval" || r["incident_code"] != fl.IncidentWaitReadRefused { // 18.38
			t.Errorf("the run says %v at %v", r["incident_code"], r["node"])
		}
	})
}

// TestDeletedRecordIncident: the chargeback is deleted while the run waits for it: the wait ends gone, the run is an incident, nothing is sent.
func TestDeletedRecordIncident(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		quickPoll(t)
		pays := tapPays(t)
		w := newAuthWorld(t, mk)
		fid, _ := w.setUp(cbDef(cbWait, cbPay))
		rec := w.chargeback("bob:person", 150)
		run := w.theRun(fid)
		w.parked(run)
		if code, _, b := w.as("ann:person", "DELETE", "/chargebacks/"+rec, "", "If-Match", w.etag("/chargebacks/"+rec)); code != 200 && code != 204 {
			t.Fatalf("delete: %d %s", code, b)
		}
		if got := w.ends(run); got != fl.RunIncident {
			t.Fatalf("%s: %v", got, w.steps(run))
		}
		if st := w.steps(run); w.waitStatus(run) != fl.WaitGone || codeOf(st["approval"]) != fl.IncidentWaitRecordGone || st["pay"] != nil || pays.count() != 0 {
			t.Errorf("the wait %v, the steps %v, %d sends", w.waits(run), st, pays.count())
		}
		if r := w.run(run); r["node"] != "approval" || r["incident_code"] != fl.IncidentWaitRecordGone { // 18.38
			t.Errorf("the run says %v at %v", r["incident_code"], r["node"])
		}
	})
}

// noBotPays is a row that refuses the pay to whoever acts through the agent bot.
const noBotPays = `{"key":"no-bot-pays","when":{"all":[{"field":"$request.action","eq":"pay"},{"field":"$actor.via","has":"bot"}]},"then":{"effect":"deny"}}`

// TestAgentForPersonStaysInTheRunChain: an agent that acts for a person (actor ann, via bot) makes the chargeback, and the run that starts acts
// through BOTH, the agent and the person: a row that stops whoever acts through bot stops the flow's pay too. The same chargeback made by the person
// is paid (the control, so the row is the only difference).
func TestAgentForPersonStaysInTheRunChain(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		quickPoll(t)
		for _, c := range []struct{ maker, ends string }{{"ann:agent:bot", fl.RunIncident}, {"ann:person", fl.RunCompleted}} {
			w := newAuthWorld(t, mk)
			pays := tapPays(t)
			fid, _ := w.setUp(cbDef(cbWait, cbPay), noBotPays)
			rec := w.chargeback(c.maker, 150)
			run := w.theRun(fid)
			w.parked(run)
			if code, _, b := w.approve("carol:person", rec, ""); code != 200 {
				t.Fatalf("approve: %d %s", code, b)
			}
			r := w.run(run)
			if got := w.ends(run); got != c.ends || (c.ends == fl.RunIncident) != (pays.count() == 0) {
				t.Errorf("%s: the run is %s (want %s), %d pays: %v", c.maker, got, c.ends, pays.count(), w.steps(run))
			}
			if c.maker == "ann:agent:bot" && (r["started_by"] != "ann" || toJSON(r["started_via"]) != `["bot"]`) {
				t.Errorf("the run keeps who started it and through whom: %v", r)
			}
		}
	})
}

// TestFlowStartedByFlowCarriesTheChain: flow A's write starts flow B. B's calls carry the whole chain: the agent that started A, the person it acted
// for, and A: a row that stops the agent stops B's call (the row names B only so that the refusal is B's), and B's run keeps A as its starter.
func TestFlowStartedByFlowCarriesTheChain(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		quickPoll(t)
		for _, c := range []struct{ maker, ends string }{{"ann:agent:bot", fl.RunIncident}, {"ann:person", fl.RunCompleted}} {
			w := newAuthWorld(t, mk)
			a, av := w.flow("a", `{"trigger":{"type":"chargeback.create"},"steps":[`+cbRemit1+`]}`)
			b, bv := w.flow("b", `{"trigger":{"type":"remittance.create"},"steps":[{"stepId":"look","operationId":"get_chargeback","parameters":{"id":"$input.chargeback_id"}}]}`)
			who := func(id string) string { return `{"field":"$actor.id","eq":"` + id + `"}` }
			bGets := `{"key":"b-gets","when":{"all":[` + who(b) + `,{"field":"$request.action","in":["get","list"]}]},"then":{"effect":"allow"}}`
			noBotGets := `{"key":"no-bot-gets","when":{"all":[` + who(b) + `,{"field":"$actor.via","has":"bot"},{"field":"$request.action","eq":"get"}]},"then":{"effect":"deny"}}`
			activate(t, w.app, "", Chargeback{}, chargebackRows(a, bGets, noBotGets))
			activate(t, w.app, "", Remittance{}, `[{"key":"people","when":{"field":"$request.kind","eq":"person"},"then":{"effect":"allow"}},`+
				`{"key":"a-creates","when":{"all":[`+who(a)+`,{"field":"$request.action","eq":"create"}]},"then":{"effect":"allow"}},`+
				`{"key":"b-reads","when":{"all":[`+who(b)+`,{"field":"$request.action","in":["get","list"]}]},"then":{"effect":"allow"}}]`)
			w.activateVersion(av)
			w.activateVersion(bv)
			w.chargeback(c.maker, 150)
			run := w.waitRuns(b, 1)[0]["id"].(string)
			if got := w.ends(run); got != c.ends {
				t.Errorf("%s: the run of B is %s (want %s): %v", c.maker, got, c.ends, w.steps(run))
			}
			if r := w.run(run); r["started_by"] != a || (c.maker == "ann:agent:bot") != (toJSON(r["started_via"]) == `["bot","ann"]`) {
				t.Errorf("%s: the run of B: started by %v via %v", c.maker, r["started_by"], r["started_via"])
			}
		}
	})
}

// TestFlowsThatStartEachOtherStopAtTheChainBound: flow A's write starts B and B's write starts A, with no end the definitions can see. Each run
// adds its starter to the chain, and the run that would hold more than MaxChain ids is an incident when it is driven: nothing after it is made.
func TestFlowsThatStartEachOtherStopAtTheChainBound(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		quickPoll(t)
		w := newAuthWorld(t, mk)
		a, av := w.flow("a", `{"trigger":{"type":"chargeback.create"},"steps":[`+cbRemit1+`]}`)
		b, bv := w.flow("b", `{"trigger":{"type":"remittance.create"},"steps":[{"stepId":"mk","operationId":"create_chargeback","requestBody":{"amount":1}}]}`)
		who := func(id string) string { return `{"field":"$actor.id","eq":"` + id + `"}` }
		bMakes := `{"key":"b-makes","when":{"all":[` + who(b) + `,{"field":"$request.action","in":["create","get"]}]},"then":{"effect":"allow"}}`
		activate(t, w.app, "", Chargeback{}, chargebackRows(a, bMakes))
		activate(t, w.app, "", Remittance{}, `[{"key":"people","when":{"field":"$request.kind","eq":"person"},"then":{"effect":"allow"}},`+
			`{"key":"a-creates","when":{"all":[`+who(a)+`,{"field":"$request.action","eq":"create"}]},"then":{"effect":"allow"}},`+
			`{"key":"b-reads","when":{"all":[`+who(b)+`,{"field":"$request.action","in":["get","list"]}]},"then":{"effect":"allow"}}]`)
		w.activateVersion(av)
		w.activateVersion(bv)
		w.chargeback("ann:person", 150)
		var all []map[string]any
		eventually(t, "a run is an incident", func() bool {
			all = append(w.runsOf(a, 0), w.runsOf(b, 0)...)
			for _, r := range all {
				if r["status"] == fl.RunIncident {
					return true
				}
			}
			return false
		})
		w.quiet()
		all = append(w.runsOf(a, 0), w.runsOf(b, 0)...)
		var incidents, done int
		for _, r := range all {
			switch r["status"] {
			case fl.RunIncident:
				incidents++
				if r["incident_code"] != fl.IncidentChain || r["node"] != nil { // 18.38: the bound, no step
					t.Errorf("the run at the bound says %v at %v", r["incident_code"], r["node"])
				}
			case fl.RunCompleted:
				done++
			}
		}
		if len(all) != fl.MaxChain+1 || incidents != 1 || done != fl.MaxChain {
			t.Errorf("%d runs, %d done, %d incidents: want %d runs, one an incident", len(all), done, incidents, fl.MaxChain+1)
		}
	})
}

// TestManualStartKeepsTheStartersChain: an agent that starts a run by hand for a person (actor ann, via bot) leaves both in the run's chain.
func TestManualStartKeepsTheStartersChain(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newAuthWorld(t, mk)
		fid, vid := w.flow("hand", `{"trigger":{"type":"chargeback.create"},"steps":[{"stepId":"hold","delay":"1h"}]}`)
		activate(t, w.app, "", Chargeback{}, chargebackRows(fid))
		activate(t, w.app, "", flowRun{}, `[{"key":"all","when":{"field":"$request.action","ne":null},"then":{"effect":"allow"}}]`)
		rec := w.chargeback("ann:person", 5)
		w.activateVersion(vid)
		code, _, b := w.as("ann:agent:bot", "POST", "/flow_runs", `{"flow_version_id":"`+vid+`","record_id":"`+rec+`"}`)
		var m map[string]any
		_ = json.Unmarshal([]byte(b), &m)
		if code != 201 || m["started_by"] != "ann" || toJSON(m["started_via"]) != `["bot"]` {
			t.Errorf("a start by an agent for a person: %d %s", code, b)
		}
	})
}

// TestARunWithNoStarterIsNeverDirect: a run with no starter (a schedule's, or a trigger of a write with no actor) has an empty chain. A row that
// demands a direct login (the documented direct row: the admin rows) must not admit it, whatever the empty chain looks like; the control row without the
// condition admits it, so the condition is the only difference.
func TestARunWithNoStarterIsNeverDirect(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		quickPoll(t)
		for _, c := range []struct{ name, cond, ends string }{{"direct", `,{"not":{"field":"$actor.via","intersects":{"ref":"$actor.via"}}},{"field":"$request.token","in":["session","access","key","oauth"]}`, fl.RunIncident}, {"any", ``, fl.RunCompleted}} {
			w := newAuthWorld(t, mk)
			fid, vid := w.flow("a", cbDef(cbRemit1)) // the version is never put in force: the run is started by hand below
			activate(w.t, w.app, "", Chargeback{}, chargebackRows(fid))
			activate(w.t, w.app, "", Remittance{}, `[{"key":"people","when":{"field":"$request.kind","eq":"person"},"then":{"effect":"allow"}},{"key":"a-creates","when":{"all":[{"field":"$actor.id","eq":"`+fid+`"},{"field":"$request.action","eq":"create"}`+c.cond+`]},"then":{"effect":"allow"}}]`)
			rec := w.chargeback("ann:person", 5)
			run := w.startIn(map[string]any{"id": rec}, fid, vid, "", rec, "k-"+c.name)
			if got := w.ends(run); got != c.ends || (c.ends == fl.RunIncident) != (len(w.remittances()) == 0) {
				t.Errorf("%s: the run is %s (want %s), %d remittances: %v", c.name, got, c.ends, len(w.remittances()), w.steps(run))
			}
		}
	})
}

// pgBoot makes one database for the app and answers a function that starts the app on it, each call a new process of the same app: what the
// first one left (the runs, the waits, the outbox rows, the tables) is what the next one finds. PostgreSQL only.
func pgBoot(t *testing.T, schemas []Interface, opts ...Option) func() (*flowWorld, *httptest.Server) {
	t.Helper()
	pollOf(t)
	var out, errs syncBuffer
	if code := run(context.Background(), []string{"ddl"}, envOf(), nil, &out, &errs, schemas, append(allowAllSeed(schemas), opts...)...); code != 0 {
		t.Fatalf("ddl: %d %s", code, errs.String())
	}
	u := fromDDL(t, out.String())
	return func() (*flowWorld, *httptest.Server) {
		t.Helper()
		pool, err := pgxpool.New(context.Background(), u)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(pool.Close)
		a, err := newEnv(processEnv(opts), schemas, append([]Option{withTuning(tuneOf(t))}, append(allowAllSeed(schemas), append([]Option{WithPool(pool)}, opts...)...)...)...)
		if err != nil {
			t.Fatal(err)
		}
		ts := httptest.NewServer(a)
		t.Cleanup(func() { ts.Close(); a.Close() })
		return &flowWorld{t: t, app: a, base: ts.URL, pool: pool}, ts
	}
}

// restarted stops the app of w and starts it again on its database.
func restarted(t *testing.T, w *flowWorld, ts *httptest.Server, boot func() (*flowWorld, *httptest.Server)) *flowWorld {
	t.Helper()
	ts.Close()
	w.app.Close()
	w2, _ := boot()
	return w2
}

// TestRemovedOperationIncident: the catalogue is built when the app starts: the app is started again without the operation pay while a run waits
// for its approval, and when the wait has ended the run is an incident at the send. The record is as the approval left it.
//
//testhygiene:serial writes chargebackNoPay, package state other tests share
func TestRemovedOperationIncident(t *testing.T) {
	quickPoll(t)
	chargebackNoPay = false
	t.Cleanup(func() { chargebackNoPay = false })
	boot := pgBoot(t, []Interface{Chargeback{}, Remittance{}}, owned, withOpenFlowRules(), asTestActor)
	w, ts := boot()
	fid, _ := w.setUp(cbDef(cbWait, cbPay))
	// the flow may do anything to a chargeback a person approved: no row names pay, which the second start no longer has
	activate(t, w.app, "", Chargeback{}, "["+strings.Join(append(chargebackBase(fid), `{"key":"flow-all","when":{"all":[{"field":"$actor.id","eq":"`+fid+`"},{"field":"approved_kind","eq":"person"}]},"then":{"effect":"allow"}}`), ",")+"]")
	rec := w.chargeback("bob:person", 150)
	run := w.theRun(fid)
	w.parked(run)
	chargebackNoPay = true
	w2 := restarted(t, w, ts, boot)
	if c, _, b := hdo(t, "GET", w2.base+"/chargebacks/"+rec, ""); c != 200 {
		t.Fatalf("get after restart: %d %s", c, b)
	}
	if code, _, b := w2.approve("carol:person", rec, ""); code != 200 {
		t.Fatalf("approve: %d %s", code, b)
	}
	if got := w2.ends(run); got != fl.RunIncident {
		t.Fatalf("%s: %v", got, w2.steps(run))
	}
	if r := w2.record("/chargebacks/" + rec); r["status"] != "approved" || codeOf(w2.steps(run)["pay"]) != fl.IncidentOperationGone || w2.waitStatus(run) != fl.WaitMatched { // 18.38: a failed row, not none
		t.Errorf("the chargeback %v, the steps %v, the wait %v", r, w2.steps(run), w2.waits(run))
	}
	if r := w2.run(run); r["node"] != "pay" || r["incident_code"] != fl.IncidentOperationGone {
		t.Errorf("the run says %v at %v", r["incident_code"], r["node"])
	}
}

// TestRestartAndNewVersion: the run enters the wait, the app restarts, a new version of the flow is put in force, the chargeback is approved: it is
// the same run, on its first version, with the outputs it made before the wait (the amount it read), and the next step is sent once, with them.
func TestRestartAndNewVersion(t *testing.T) {
	t.Parallel()
	quickPoll(t)
	boot := pgBoot(t, []Interface{Chargeback{}, Remittance{}}, owned, withOpenFlowRules(), asTestActor)
	w, ts := boot()
	fid, v1 := w.setUp(cbDef(cbLook, cbWait, cbRemit))
	rec := w.chargeback("bob:person", 150)
	run := w.theRun(fid)
	w.parked(run)
	before := w.steps(run)["look"]
	if before["status"] != fl.StepCompleted {
		t.Fatalf("the step before the wait: %v", before)
	}
	w2 := restarted(t, w, ts, boot)
	v2 := w2.make("/flow_versions", `{"flow_id":"`+fid+`","definition":`+cbDef(cbLook, cbWait, cbRemit1)+`}`)
	w2.activateVersion(v2)
	if code, _, b := w2.approve("carol:person", rec, ""); code != 200 {
		t.Fatalf("approve: %d %s", code, b)
	}
	if got := w2.ends(run); got != fl.RunCompleted {
		t.Fatalf("%s: %v", got, w2.steps(run))
	}
	r := w2.run(run)
	rs := w2.remittances()
	after := w2.steps(run)["look"]
	if r["id"] != run || r["flow_version_id"] != v1 || len(w2.runsOfVersion(v1)) != 1 || len(w2.runsOfVersion(v2)) != 0 {
		t.Errorf("the run %v is not the run %s of version %s", r, run, v1)
	}
	if b, a2 := mustJSON(before["outcome"]), mustJSON(after["outcome"]); b != a2 || before["id"] != after["id"] || !strings.Contains(a2, "150") {
		t.Errorf("the outputs changed: %s then %s", b, a2)
	}
	if len(rs) != 1 || rs[0]["amount"] != float64(150) || rs[0]["chargeback_id"] != rec { // the first version's step with the output: not the second's 1
		t.Errorf("the payments: %v", rs)
	}
}

func mustJSON(v any) string { b, _ := json.Marshal(v); return string(b) }

// A policy names a flow by its name when it is saved and holds its id from then on (18.43): the judge never sees a name.

// namedChargebackRows is chargebackRows with the flow "refunds" named in place of the pasted id.
var namedChargebackRows = strings.ReplaceAll(chargebackRows("@F"), `"@F"`, `{"flow":"refunds"}`)

const tableOwnerActor = tableOwner + ":person"

// saveChargebackRows saves rows as a draft version of the table of chargeback, as the tables' owner does, and answers the status and body.
func (w *flowWorld) saveChargebackRows(rows string) (int, string) {
	w.t.Helper()
	return w.saveRows("chargeback", rows)
}

// saveRows is saveChargebackRows of the table of any resource that has one.
func (w *flowWorld) saveRows(resource, rows string) (int, string) {
	w.t.Helper()
	return w.saveTable(resource, tableOf(rows))
}

// saveTable saves table as a new version of the decision of resource, as the owner of the tables.
func (w *flowWorld) saveTable(resource string, doc map[string]any) (int, string) {
	w.t.Helper()
	_, _, b := w.as(tableOwnerActor, "GET", "/decisions?resource="+resource, "")
	var ds struct{ Items []struct{ ID string } }
	if err := json.Unmarshal([]byte(b), &ds); err != nil || len(ds.Items) != 1 {
		w.t.Fatalf("the decision of %s: %s", resource, b)
	}
	table, _ := json.Marshal(doc)
	code, _, b := w.as(tableOwnerActor, "POST", "/decision_versions", `{"decision_id":"`+ds.Items[0].ID+`","table":`+string(table)+`}`)
	return code, b
}

// activateDraft activates the draft version of a table (the first activation, so "1") as the tables' owner.
func (w *flowWorld) activateDraft(version string) (int, string) {
	w.t.Helper()
	_, _, b := w.as(tableOwnerActor, "GET", "/decisions?resource=chargeback", "")
	var ds struct{ Items []struct{ ID string } }
	if err := json.Unmarshal([]byte(b), &ds); err != nil || len(ds.Items) != 1 {
		w.t.Fatalf("the decision of chargeback: %s", b)
	}
	_, h, _ := w.as(tableOwnerActor, "GET", "/decisions/"+ds.Items[0].ID, "")
	code, _, b := w.as(tableOwnerActor, "POST", "/decisions/"+ds.Items[0].ID+"/activate", `{"active_version_id":"`+version+`"}`, "If-Match", h.Get("ETag"))
	return code, b
}

func idOfBody(t *testing.T, body string) string {
	t.Helper()
	var v struct{ ID string }
	if err := json.Unmarshal([]byte(body), &v); err != nil || v.ID == "" {
		t.Fatalf("no id in %s", body)
	}
	return v.ID
}

// setUpNamed is setUp with the table of chargeback written with the name of the flow; it answers the flow, its version, and the version of the table.
func (w *flowWorld) setUpNamed(def string) (fid, vid, table string) {
	w.t.Helper()
	fid, vid = w.flow("refunds", def)
	code, body := w.saveChargebackRows(namedChargebackRows)
	if code != 201 {
		w.t.Fatalf("a table that names the flow: %d %s", code, body)
	}
	table = idOfBody(w.t, body)
	if code, body := w.activateDraft(table); code != 200 {
		w.t.Fatalf("activate the table: %d %s", code, body)
	}
	activateTable(w.t, w.app, "", Remittance{}, remittanceTable(fid))
	w.activateVersion(vid)
	return fid, vid, table
}

// paidBy makes a chargeback, has carol approve it and says whether the flow's pay was made (the run is done, the chargeback paid) or refused
// (the run is an incident, the chargeback as the approval left it).
func (w *flowWorld) paidBy(fid string, pays *payCalls) bool {
	w.t.Helper()
	rec := w.chargeback("bob:person", 150)
	run := w.waitRuns(fid, 1)[0]["id"].(string)
	w.parked(run)
	if code, _, b := w.approve("carol:person", rec, ""); code != 200 {
		w.t.Fatalf("approve: %d %s", code, b)
	}
	got := w.ends(run)
	paid := w.record("/chargebacks/" + rec)["status"] == "paid"
	if (got == fl.RunCompleted) != paid || paid != (pays.count() == 1) {
		w.t.Fatalf("the run is %s, paid %v, %d sends: %v", got, paid, pays.count(), w.steps(run))
	}
	return paid
}

// TestTableNamesFlowStoredAsID: a table saved with {"flow": "refunds"} reads, once saved, the id of the flow and no name; the flow it names pays.
func TestTableNamesFlowStoredAsID(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		quickPoll(t)
		pays := tapPays(t)
		w := newAuthWorld(t, mk)
		fid, _, table := w.setUpNamed(cbDef(cbWait, cbPay))
		_, _, b := w.as(tableOwnerActor, "GET", "/decision_versions/"+table, "")
		if !strings.Contains(b, `"`+fid+`"`) || strings.Contains(b, `"flow":`) || strings.Contains(b, `"refunds"`) {
			t.Errorf("the saved version does not hold the id alone: %s", b)
		}
		if !w.paidBy(fid, pays) {
			t.Errorf("the flow named by the table was not paid")
		}
	})
}

// TestRenamedFlowIsStillJudgedByID: the flow is renamed after the table was saved; the table holds its id, so the flow still pays.
func TestRenamedFlowIsStillJudgedByID(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		quickPoll(t)
		pays := tapPays(t)
		w := newAuthWorld(t, mk)
		fid, _, _ := w.setUpNamed(cbDef(cbWait, cbPay))
		if code, _, b := w.as("ann:person", "PATCH", "/flows/"+fid, `{"name":"renamed"}`, "If-Match", w.etag("/flows/"+fid), "Content-Type", "application/merge-patch+json"); code != 200 {
			t.Fatalf("rename: %d %s", code, b)
		}
		if !w.paidBy(fid, pays) {
			t.Errorf("the renamed flow was not paid")
		}
	})
}

// TestRecreatedFlowInheritsNothing: the flow is deleted and another is made with its name; the table holds the id of the first, so the new one is
// paid nothing: its account may not read the chargeback, so its trigger makes no run and nothing is sent.
func TestRecreatedFlowInheritsNothing(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		quickPoll(t)
		pays := tapPays(t)
		w := newAuthWorld(t, mk)
		fid := w.make("/flows", `{"name":"refunds"}`)
		code, body := w.saveChargebackRows(namedChargebackRows)
		if code != 201 {
			t.Fatalf("a table that names the flow: %d %s", code, body)
		}
		if code, b := w.activateDraft(idOfBody(t, body)); code != 200 {
			t.Fatalf("activate the table: %d %s", code, b)
		}
		if code, _, b := w.as("ann:person", "DELETE", "/flows/"+fid, "", "If-Match", w.etag("/flows/"+fid)); code != 200 && code != 204 {
			t.Fatalf("delete the flow: %d %s", code, b)
		}
		again, vid := w.flow("refunds", cbDef(cbPay))
		w.activateVersion(vid)
		if again == fid {
			t.Fatal("the flow was made again with the same id")
		}
		w.chargeback("bob:person", 150)
		w.quiet() // the trigger of the new flow made no run: its account may not even read the chargeback (a 403 the engine logs)
		if runs := w.runsOf(again, 0); len(runs) != 0 || pays.count() != 0 {
			t.Errorf("the new flow of the name of the old one made %d runs and %d sends", len(runs), pays.count())
		}
	})
}

// TestUnreadableFlowIsUnknownFlow: a save by someone the rules of flow refuse a get is told "unknown_flow" of a flow that is there exactly as of
// one that is not: the same code, the same pointer, the same words, and no id.
func TestUnreadableFlowIsUnknownFlow(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		noOwnerGets := func(c *config) {
			ts := []map[string]any{{"name": "allow-flow", "resource": "flow", "table": tableOf(`[` + allowRow + `,{"key":"no-owner-gets","when":{"all":[{"field":"$actor.id","eq":"` + tableOwner + `"},{"field":"$request.action","eq":"get"}]},"then":{"effect":"deny"}}]`)}}
			b, _ := json.Marshal(ts)
			WithSeed(b)(c)
		}
		w := worldOf(t, mk, []Interface{Chargeback{}, Remittance{}}, owned, withOpenFlowRules("flow_version", "flow_run", "flow_step", "flow_wait"), noOwnerGets, asTestActor)
		fid := w.make("/flows", `{"name":"refunds"}`)
		answer := func(name string) (int, string) {
			code, body := w.saveChargebackRows(strings.ReplaceAll(namedChargebackRows, `"refunds"`, `"`+name+`"`))
			return code, strings.ReplaceAll(body, name, "NAME")
		}
		codeThere, there := answer("refunds")
		codeNone, none := answer("nowhere")
		if codeThere != 422 || !strings.Contains(there, `unknown_flow at \"/rows/3/when/all/0/eq\"`) {
			t.Errorf("a flow that is there: %d %s, want the 422 unknown_flow at the first name", codeThere, there)
		}
		if codeThere != codeNone || there != none || strings.Contains(there, fid) {
			t.Errorf("a flow that is there: %d %s; one that is not: %d %s", codeThere, there, codeNone, none)
		}
	})
}

// TestSeedNamesNoFlow: a seed table may name a flow of the same seed (18.60, TestASeedTableNamesASeedFlowByName); the name of a flow the seed
// does not make stops the start (unknown_flow) and is never left unresolved.
func TestSeedNamesNoFlow(t *testing.T) {
	t.Parallel()
	b, _ := json.Marshal([]map[string]any{{"name": "chargebacks", "resource": "chargeback", "table": tableOf(`[{"key":"flow","when":{"field":"$actor.id","eq":{"flow":"refunds"}},"then":{"effect":"allow"}}]`)}})
	_, err := pgNew(t, []Interface{Chargeback{}}, WithSeed(b))
	if err == nil || !strings.Contains(err.Error(), "the seed table of chargeback") || !strings.Contains(err.Error(), "unknown_flow") {
		t.Errorf("a seed that names a flow: %v", err)
	}
}

// TestActivationOfRefDraftAfterDelete: a draft saved with the name holds the id; the flow is deleted; the activation re-resolves nothing and
// succeeds, and the id it holds is the id of a flow that is gone, so it grants nothing live.
func TestActivationOfRefDraftAfterDelete(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newAuthWorld(t, mk)
		fid := w.make("/flows", `{"name":"refunds"}`) // a flow with no version: a version in force is not deleted, and a flow it names is not either
		code, body := w.saveChargebackRows(namedChargebackRows)
		if code != 201 || !strings.Contains(body, `"`+fid+`"`) {
			t.Fatalf("the draft: %d %s", code, body)
		}
		if code, _, b := w.as("ann:person", "DELETE", "/flows/"+fid, "", "If-Match", w.etag("/flows/"+fid)); code != 200 && code != 204 {
			t.Fatalf("delete the flow: %d %s", code, b)
		}
		if code, b := w.activateDraft(idOfBody(t, body)); code != 200 {
			t.Errorf("activate the draft of a flow that is gone: %d %s", code, b)
		}
	})
}
