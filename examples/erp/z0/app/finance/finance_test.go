// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package finance_test

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/examples/erp/erptest"
	"github.com/agentum-cloud/z0/examples/erp/z0/app/finance/banktest"
)

// The finance cases of the ERP acceptance build (the hub's docs/epics/18.23-plan.md, G1): 4 (bills and the weekly run, ap_test.go), 5
// (dunning), 6 (the close and the lock, gl_test.go), the numbering without a gap (G5) and the invoice posted in its own transaction
// (decision 10, ar_test.go), and the four eyes on a flow's activation (D107, here). Every rule is the app's seed; a test adds only the rows of
// its test actors on core's resources, which no seed can give (README, "Measures").

// TestMain pins P (z0.flow.wait_poll) to its floor, 10 s, as a deploy pins a setting (Z0_SETTINGS): the scan of a date (case 5's dunning)
// then comes within seconds, not the 5 minutes of the default.
func TestMain(m *testing.M) {
	_ = os.Setenv("Z0_SETTINGS", `{"z0.flow.wait_poll":10000}`)
	erptest.Main(m)
}

// year is the fiscal year of the tests: the number series are opened for it, and the documents are dated in it.
const year = "2026"

// books is a world whose finance staff (sam and kim) set up the books: the two accounts receivables post to, the number series of the year,
// a customer and the bank.
type books struct {
	*erptest.World
	sam, kim, customer string
	bank               *banktest.Bank
}

func newBooks(t *testing.T) *books {
	t.Helper()
	w := erptest.New(t)
	b := &books{World: w, sam: w.Person("sam"), kim: w.Person("kim"), bank: banktest.New(t)}
	w.Make(b.sam, "/accounts", `{"code":"1100","name":"Receivables","kind":"asset"}`)
	w.Make(b.sam, "/accounts", `{"code":"4000","name":"Revenue","kind":"income"}`)
	for _, s := range []string{"INV", "CRN"} {
		w.Make(b.sam, "/number_series", `{"code":"`+s+`","fiscal_year":`+year+`}`)
	}
	b.connect()
	b.customer = w.Make(b.sam, "/customers", `{"code":"C1","name":"One","email":"one@example.com"}`)
	return b
}

// connect points the app at the test's bank, as the owner: the address is an owner-only record (a URL the server calls), so the owner puts in
// force the row that names them, the app's seed naming nobody (a seed cannot name the owners).
func (b *books) connect() {
	b.T.Helper()
	b.AddRows("bank_connection", `{"key":"world-owner-connects","when":{"all":[{"field":"$actor.id","eq":"`+b.OwnerID()+`"},{"field":"$request.action","in":["create","get","list","patch"]}]},"then":{"effect":"allow"}}`)
	b.Make(b.Owner(), "/bank_connections", `{"name":"test bank","url":"`+b.bank.URL+`"}`)
}

// TestBankConnectionOwnerOnly: staff neither write nor read the bank's address, in person or not; the owner does.
func TestBankConnectionOwnerOnly(t *testing.T) {
	t.Parallel()
	b := newBooks(t)
	id := b.Items(b.Owner(), "/bank_connections")[0]["id"].(string)
	if c, out, _ := b.Do(b.sam, "POST", "/bank_connections", `{"name":"mine","url":"http://127.0.0.1:1/steal"}`); c != 403 {
		t.Errorf("staff write a bank address: %d %v", c, out)
	}
	if c, out, _ := b.Do(b.sam, "GET", "/bank_connections/"+id, ""); c != 403 && c != 404 {
		t.Errorf("staff read the bank address: %d %v", c, out)
	}
	if c := b.Patch(b.Owner(), "/bank_connections/"+id, `{"url":"`+b.bank.URL+`/v2"}`); c != 200 {
		t.Errorf("the owner changes the address: %d", c)
	}
}

// invoice is a draft invoice of the customer with one line for each pair of qty and unit price, as sam writes it; body adds members.
func (b *books) invoice(body string, lines ...string) string {
	b.T.Helper()
	id := b.Make(b.sam, "/invoices", `{"customer_id":"`+b.customer+`"`+body+`}`)
	for i := 0; i+1 < len(lines); i += 2 {
		b.Make(b.sam, "/invoice_lines", `{"invoice_id":"`+id+`","description":"work","qty":`+lines[i]+`,"unit_price":"`+lines[i+1]+`"}`)
	}
	return id
}

// issue issues the invoice as sam on day and answers the status and the answer.
func (b *books) issue(id, day string) (int, map[string]any) {
	b.T.Helper()
	_, _, h := b.Do(b.sam, "GET", "/invoices/"+id, "")
	c, out, _ := b.Do(b.sam, "POST", "/invoices/"+id+"/issue", `{"issued_on":"`+day+`"}`, "If-Match", h.Get("ETag"))
	return c, out
}

// lock makes the fiscal period of the dates locked, as sam: made, its close started and locked, with no task.
func (b *books) lock(code, from, to string) string {
	b.T.Helper()
	p := b.Make(b.sam, "/fiscal_periods", `{"code":"`+code+`","starts_on":"`+from+`","ends_on":"`+to+`","close_from":"`+to+`T23:00:00Z"}`)
	for _, a := range []string{"start_close", "lock"} {
		if c := b.Move(b.sam, "/fiscal_periods/"+p, a, ""); c != 200 {
			b.T.Fatalf("%s the period %s: %d", a, code, c)
		}
	}
	return p
}

// ownerStarts is the owner's row to read the records of a resource, which a start by hand asks of its starter (a test actor's row).
func (b *books) ownerStarts(resource string) {
	b.T.Helper()
	b.AddRows(resource, `{"key":"world-owner-starts","when":{"all":[{"field":"$actor.id","eq":"`+b.OwnerID()+`"},{"field":"$request.action","eq":"get"}]},"then":{"effect":"allow"}}`)
}

// staffVote are the owner's rows on core's approval resources for the test actors: they ask an approval and vote. A seed cannot give them:
// a seed table of a resource of core replaces the owners' table, and a seed cannot name the owners (README, "Measures").
func (b *books) staffVote(ids ...string) {
	b.T.Helper()
	in := `"` + strings.Join(ids, `","`) + `"`
	b.AddRows("approval_request", `{"key":"world-staff-ask","when":{"all":[{"field":"$actor.id","in":[`+in+`]},{"field":"$request.action","in":["create","get","list","cancel"]}]},"then":{"effect":"allow"}}`)
	b.AddRows("approval", `{"key":"world-staff-vote","when":{"all":[{"field":"$actor.id","in":[`+in+`]},{"field":"$request.action","in":["create","get","list"]}]},"then":{"effect":"allow"}}`)
}

// ask has tok ask for an approval of the operation on the record with the input, and answers its id.
func ask(w *erptest.World, tok, op, record, input string) string {
	w.T.Helper()
	return w.Make(tok, "/approval_requests", fmt.Sprintf(`{"operation":%q,"record_id":%q,"input":%s,"expires_at":%q}`, op, record, input, time.Now().Add(time.Hour).UTC().Format(time.RFC3339)))
}

// cited makes the action of the record at path as tok, citing the approval request r ("" cites none); it answers the status and the answer.
func cited(w *erptest.World, tok, path, action, body, r string) (int, map[string]any) {
	w.T.Helper()
	_, _, h := w.Do(tok, "GET", path, "")
	if body == "" {
		body = "{}"
	}
	hdr := []string{"If-Match", h.Get("ETag")}
	if r != "" {
		hdr = append(hdr, "Approval-Request", r)
	}
	c, out, _ := w.Do(tok, "POST", path+"/"+action, body, hdr...)
	return c, out
}

// patch patches the record at path as tok with body; it answers the status and the answer.
func patch(w *erptest.World, tok, path, body string) (int, map[string]any) {
	w.T.Helper()
	_, _, h := w.Do(tok, "GET", path, "")
	c, out, _ := w.Do(tok, "PATCH", path, body, "If-Match", h.Get("ETag"))
	return c, out
}

// why tells how a flow run stands: its status, the node and code of an incident, and the steps with their outcomes.
func (b *books) why(run string) string {
	b.T.Helper()
	r := b.Get(b.Owner(), "/flow_runs/"+run)
	s := fmt.Sprintf("%v at %v (%v):", r["status"], r["node"], r["why"])
	for n, st := range b.Steps(run) {
		s += fmt.Sprintf(" %s=%v %v;", n, st["status"], st["outcome"])
	}
	return s
}

// waitFor waits for f up to d (a date flow is seen by the scan at most z0.flow.wait_poll, pinned to 10 s, late) and answers whether it came.
func waitFor(d time.Duration, f func() bool) bool {
	for end := time.Now().Add(d); !f(); time.Sleep(250 * time.Millisecond) {
		if time.Now().After(end) {
			return false
		}
	}
	return true
}

// runs tells how each run of the flow stands.
func (b *books) runs(flow string) string {
	b.T.Helper()
	s := ""
	for _, r := range b.Runs(b.FlowID(flow)) {
		s += fmt.Sprintf("\n  %v: %s", r["record_id"], b.why(r["id"].(string)))
	}
	return s
}

// TestFlowActivationFourEyes (D107 a): the activation of a new version of the payment run's flow needs a cited approval request with a vote
// that is not by its author. Not cited, or with the owner's own vote only, it is the 403 needs-approval; with a second person's vote it is
// done; the used request is refused a second time, and an unused one asked for another version is refused too. The row is the owner's, on core's table of flow (a seed cannot name the owners).
func TestFlowActivationFourEyes(t *testing.T) {
	t.Parallel()
	w := erptest.New(t)
	sam, o, oid := w.UserID("sam"), w.Owner(), w.OwnerID()
	samTok := w.Person("sam")
	w.Put("flow", `{"hit":"PRIORITY","inputs":[{"name":"votes","value":{"count":{"resource":"approval","where":{"all":[{"field":"approval_request_id","eq":{"ref":"$request.approval_request"}},{"field":"verdict","eq":"approve"},{"field":"by_author","eq":false}]}}}}],
		"outputs":[{"name":"effect","values":["deny","allow"]}],"default":{"effect":"deny"},"rows":[
		{"key":"owners","when":{"all":[{"field":"$request.action","in":["get","list","create","update","patch","delete","restore","activate"]},{"field":"$actor.id","in":["`+oid+`"]}]},"then":{"effect":"allow"}},
		{"key":"engine-reads","when":{"all":[{"field":"$request.action","in":["get","list"]},{"field":"$request.handler","eq":"z0_flow"}]},"then":{"effect":"allow"}},
		{"key":"needs-approval","when":{"all":[{"field":"$request.action","eq":"activate"},{"any":[{"field":"$request.approval_request","eq":null},{"field":"$input.votes","lt":1}]}]},"then":{"effect":"deny"}}]}`)
	b := &books{World: w}
	b.staffVote(sam)
	fid := w.FlowID("ap-weekly-run")
	def, _ := json.Marshal(w.Get(o, "/flow_versions/"+fmt.Sprint(w.Get(o, "/flows/"+fid)["active_version_id"]))["definition"])
	version := func() string {
		return w.Make(o, "/flow_versions", `{"flow_id":"`+fid+`","definition":`+string(def)+`}`)
	}
	activate := func(v, r string) (int, map[string]any) {
		return cited(w, o, "/flows/"+fid, "activate", `{"active_version_id":"`+v+`"}`, r)
	}
	v2 := version()
	if c, out := activate(v2, ""); c != 403 || out["row"] != "needs-approval" {
		t.Fatalf("an activation that cites nothing: %d %v", c, out)
	}
	r := ask(w, o, "activate_flow", fid, `{"active_version_id":"`+v2+`"}`)
	w.Make(o, "/approvals", `{"approval_request_id":"`+r+`","verdict":"approve"}`)
	if c, out := activate(v2, r); c != 403 || out["row"] != "needs-approval" {
		t.Fatalf("an activation with the author's own vote: %d %v", c, out)
	}
	w.Make(samTok, "/approvals", `{"approval_request_id":"`+r+`","verdict":"approve"}`)
	if c, out := activate(v2, r); c != 200 {
		t.Fatalf("an activation with a second person's vote: %d %v", c, out)
	}
	if got := w.Get(o, "/flows/"+fid)["active_version_id"]; got != v2 {
		t.Errorf("the version in force is %v, want %s", got, v2)
	}
	v3 := version()
	if c, out := activate(v3, r); c != 409 {
		t.Errorf("the used request cited again: %d %v", c, out)
	}
	other := ask(w, o, "activate_flow", fid, `{"active_version_id":"`+v2+`"}`)
	w.Make(samTok, "/approvals", `{"approval_request_id":"`+other+`","verdict":"approve"}`)
	if c, out := activate(v3, other); c != 409 || out["code"] != "approval_refused" {
		t.Errorf("an unused request asked for v2 cited to activate v3: %d %v", c, out)
	}
	if got := w.Get(o, "/flows/"+fid)["active_version_id"]; got != v2 {
		t.Errorf("the version in force is %v, want %s", got, v2)
	}
}
