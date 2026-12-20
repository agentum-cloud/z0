// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package ops_test

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/examples/erp/erptest"
	"github.com/agentum-cloud/z0/examples/erp/z0/app/ops/opstest"
)

// The operations cases of the ERP acceptance build (the hub's docs/epics/18.23-plan.md, G2): 1 (a quote's discount approval, quote_test.go),
// 2 (the match by line, purchase_test.go), 3 (the reorder point, stock_test.go), 12 (a contract signed and renewed, contract_test.go) and 17
// (a shop order paid, shipped and invoiced, order_test.go). Every rule is the app's seed; a test adds only the rows of its test actors on core's
// resources and on the owner-only party_connection, which no seed can give (README, "Measures").

// TestMain pins P (z0.flow.wait_poll) to its floor, 10 s, as a deploy pins a setting (Z0_SETTINGS): a date's scan and a wait's look come
// within seconds. A wait's deadline is still seen only at the run's next look (core gap C1), so an unpaid order ends up to P after its link.
func TestMain(m *testing.M) {
	_ = os.Setenv("Z0_SETTINGS", `{"z0.flow.wait_poll":10000}`)
	erptest.Main(m)
}

// world is a world whose staff (sam, kim, lee, max) keep a customer and the catalogue; with parties, the owner points the app at the test's
// outside parties, each a machine client of the app (erptest's Standing).
type world struct {
	*erptest.World
	sam, kim, lee, max, customer string
	parties                      *opstest.Parties
	caller                       map[string]string // the token of each party's machine client
}

func newWorld(t *testing.T, parties bool) *world {
	t.Helper()
	w := erptest.New(t)
	o := &world{World: w, sam: w.Person("sam"), kim: w.Person("kim"), lee: w.Person("lee"), max: w.Person("max"), caller: map[string]string{}}
	o.customer = w.Make(o.sam, "/customers", `{"code":"C1","name":"One"}`)
	if parties {
		o.connect()
	}
	return o
}

// scopes are what each party's machine client may do: read and move its own records.
var scopes = map[string]string{
	"gateway": "payment_intents:read payment_intents:capture sales_orders:read",
	"carrier": "shipments:read shipments:deliver sales_orders:read",
	"esign":   "signature_requests:read signature_requests:sign contracts:read",
}

// connect points the app at the test's parties, as the owner: an address the server posts to and the caller a party is are owner-only (an
// SSRF surface, and who may capture, deliver or sign), so the owner puts in force the row that names them, the seed naming nobody.
func (o *world) connect() {
	o.T.Helper()
	o.parties = opstest.New(o.T)
	o.AddRows("party_connection", `{"key":"world-owner-connects","when":{"all":[{"field":"$actor.id","eq":"`+o.OwnerID()+`"},{"field":"$request.action","in":["create","get","list","patch"]}]},"then":{"effect":"allow"}}`)
	for _, party := range []string{"gateway", "carrier", "esign"} {
		o.caller[party] = o.Standing(party, scopes[party]) // a client of the app, never a person: its user is Standing's, no staff_member
		o.Make(o.Owner(), "/party_connections", `{"party":"`+party+`","url":"`+o.parties.URL+`/`+party+`","caller":"`+o.UserID(party)+`"}`)
	}
}

// resetLogin is the person login that a reset to the address of name gives (the mailed code, a new password): what a standing agent's user
// gets when anyone asks a reset of its address (identity has no user that never logs in, D3).
func (o *world) resetLogin(name string) string {
	o.T.Helper()
	email := erptest.Mail(name)
	seen := o.Mail.Seen(email, "reset")
	c, out, _ := o.Do("", "POST", "/auth/otp", fmt.Sprintf(`{"email":%q,"purpose":"reset"}`, email))
	if c != 202 {
		o.T.Fatalf("a reset of %s: %d %v", email, c, out)
	}
	body := fmt.Sprintf(`{"challenge":%q,"email":%q,"purpose":"reset","code":%q,"password":%q}`, out["challenge"], email, o.Mail.Code(o.T, email, "reset", seen), erptest.Password)
	c, out, _ = o.Do("", "POST", "/auth/otp/verify", body)
	tok, _ := out["access_token"].(string)
	if c != 200 || tok == "" {
		o.T.Fatalf("the reset code of %s: %d %v", email, c, out)
	}
	return tok
}

// TestPartyConnectionOwnerOnly: staff neither write nor read a party's address or caller, in person or not; the owner does.
func TestPartyConnectionOwnerOnly(t *testing.T) {
	t.Parallel()
	o := newWorld(t, true)
	id := o.Items(o.Owner(), "/party_connections?party=gateway")[0]["id"].(string)
	if c, out, _ := o.Do(o.sam, "POST", "/party_connections", `{"party":"carrier","url":"http://127.0.0.1:1/steal","caller":"`+o.UserID("sam")+`"}`); c != 403 || out["row"] != "default" {
		t.Errorf("staff write a party address: %d %v", c, out)
	}
	if c, out, _ := o.Do(o.sam, "GET", "/party_connections/"+id, ""); c != 403 && c != 404 {
		t.Errorf("staff read a party address: %d %v", c, out)
	}
	_, _, h := o.Do(o.Owner(), "GET", "/party_connections/"+id, "")
	if c, out, _ := o.Do(o.sam, "PATCH", "/party_connections/"+id, `{"caller":"`+o.UserID("sam")+`"}`, "If-Match", h.Get("ETag")); c != 403 && c != 404 {
		t.Errorf("staff make themselves the gateway: %d %v", c, out)
	}
	if c := o.Patch(o.Owner(), "/party_connections/"+id, `{"url":"`+o.parties.URL+`/gateway"}`); c != 200 {
		t.Errorf("the owner changes the address: %d", c)
	}
}

// product is a product of the catalogue at price, as sam writes it.
func (o *world) product(sku, price string) string {
	o.T.Helper()
	return o.Make(o.sam, "/products", `{"sku":"`+sku+`","name":"Product `+sku+`","price":"`+price+`"}`)
}

// staffVote are the owner's rows on core's approval resources for the test actors: they ask an approval and vote. A seed cannot give them:
// a seed table of a resource of core replaces the owners' table, and a seed cannot name the owners (N5; README, "Measures").
func (o *world) staffVote(names ...string) {
	o.T.Helper()
	ids := make([]string, len(names))
	for i, n := range names {
		ids[i] = o.UserID(n)
	}
	in := `"` + strings.Join(ids, `","`) + `"`
	o.AddRows("approval_request", `{"key":"world-staff-ask","when":{"all":[{"field":"$actor.id","in":[`+in+`]},{"field":"$request.action","in":["create","get","list","cancel"]}]},"then":{"effect":"allow"}}`)
	o.AddRows("approval", `{"key":"world-staff-vote","when":{"all":[{"field":"$actor.id","in":[`+in+`]},{"field":"$request.action","in":["create","get","list"]}]},"then":{"effect":"allow"}}`)
}

// ask has tok ask for an approval of the operation on the record, and answers its id.
func (o *world) ask(tok, op, record string) string {
	o.T.Helper()
	return o.Make(tok, "/approval_requests", fmt.Sprintf(`{"operation":%q,"record_id":%q,"input":{},"expires_at":%q}`, op, record, time.Now().Add(time.Hour).UTC().Format(time.RFC3339)))
}

// vote is tok's approve on the request r.
func (o *world) vote(tok, r string) {
	o.T.Helper()
	o.Make(tok, "/approvals", `{"approval_request_id":"`+r+`","verdict":"approve"}`)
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

// attempt makes the action of the record at path as tok, with the version reader reads (tok may not read the record); it answers the status
// and the answer.
func attempt(w *erptest.World, reader, tok, path, action string) (int, map[string]any) {
	w.T.Helper()
	_, _, h := w.Do(reader, "GET", path, "")
	c, out, _ := w.Do(tok, "POST", path+"/"+action, "{}", "If-Match", h.Get("ETag"))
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
func (o *world) why(run string) string {
	o.T.Helper()
	r := o.Get(o.Owner(), "/flow_runs/"+run)
	s := fmt.Sprintf("%v at %v (%v):", r["status"], r["node"], r["why"])
	for n, st := range o.Steps(run) {
		s += fmt.Sprintf(" %s=%v %v;", n, st["status"], st["outcome"])
	}
	return s
}

// one is the one record of the list at path as tok, waited for until it satisfies ok.
func (o *world) one(tok, path, what string, ok func(map[string]any) bool) map[string]any {
	o.T.Helper()
	var rec map[string]any
	o.Eventually(what, func() bool {
		items := o.Items(tok, path)
		if len(items) == 1 && ok(items[0]) {
			rec = items[0]
		}
		return rec != nil
	})
	return rec
}

// drained waits until the outbox delivered every event of the record (a flow's trigger included).
func (o *world) drained(record string) {
	o.T.Helper()
	o.Eventually("the outbox delivered the events of "+record, func() bool {
		return o.Count(`SELECT count(*) FROM z0_outbox WHERE status IN ('pending', 'claimed') AND record_id::text = $1`, record) == 0
	})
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
