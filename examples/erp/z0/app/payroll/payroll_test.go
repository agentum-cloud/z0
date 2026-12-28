// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package payroll_test

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/examples/erp/internal/erptest"
	"github.com/agentum-cloud/z0/examples/erp/z0/app/finance/banktest"
)

// Case 9 of the ERP acceptance build: the monthly pay as an each over the payees, at the ceiling of an
// each and past it, and the variance row that asks a second person's vote.

func TestMain(m *testing.M) { erptest.Main(m) }

// pay is a world with the bank connected (by the owner: an owner-only record) and staff sam and kim.
type pay struct {
	*erptest.World
	sam, kim string
	bank     *banktest.Bank
}

func newPay(t *testing.T) *pay {
	t.Helper()
	w := erptest.New(t)
	p := &pay{World: w, sam: w.Person("sam"), kim: w.Person("kim"), bank: banktest.New(t)}
	w.AddRows("bank_connection", `{"key":"world-owner-connects","when":{"all":[{"field":"$actor.id","eq":"`+w.OwnerID()+`"},{"field":"$request.action","in":["create","get"]}]},"then":{"effect":"allow"}}`)
	w.Make(w.Owner(), "/bank_connections", `{"name":"test bank","url":"`+p.bank.URL+`"}`)
	return p
}

// payees makes n active payees of gross 3000.00 taxed at a fifth, as sam.
func (p *pay) payees(n int, gross string) {
	p.T.Helper()
	for i := range n {
		p.Make(p.sam, "/payroll_profiles", fmt.Sprintf(`{"name":"payee %d","gross":%q,"tax_rate":"0.2000"}`, i, gross))
	}
}

// run opens the run of the period (previous "" for none) and answers it and the flow's run it started.
func (p *pay) run(period, previous string) (id, flowRun string) {
	p.T.Helper()
	body := `{"period":"` + period + `"`
	if previous != "" {
		body += `,"previous_id":"` + previous + `"`
	}
	id = p.Make(p.sam, "/payroll_runs", body+`}`)
	return id, p.RunOn(p.FlowID("payroll-run"), id)
}

// computed waits for the run to be computed: the each made its payslips.
func (p *pay) computed(id string) {
	p.T.Helper()
	p.Eventually("the run is computed", func() bool { return p.Get(p.sam, "/payroll_runs/"+id)["status"] == "computed" })
}

// approve approves the computed run as kim, citing the approval request r ("" for none); it answers the status and the answer.
func (p *pay) approve(id, r string) (int, map[string]any) { return p.approveAs(p.kim, id, r) }

// approveAs approves the computed run as tok, citing the approval request r ("" for none).
func (p *pay) approveAs(tok, id, r string) (int, map[string]any) {
	p.T.Helper()
	_, _, h := p.Do(tok, "GET", "/payroll_runs/"+id, "")
	hdr := []string{"If-Match", h.Get("ETag")}
	if r != "" {
		hdr = append(hdr, "Approval-Request", r)
	}
	c, out, _ := p.Do(tok, "POST", "/payroll_runs/"+id+"/approve", `{}`, hdr...)
	return c, out
}

// votes are the owner's rows on core's approval resources for kim, sam and lee: they ask an approval and vote (a test actor's admin rows).
func (p *pay) votes() {
	p.T.Helper()
	for _, name := range []string{"kim", "sam", "lee"} {
		id := p.UserID(name)
		p.AddRows("approval_request", `{"key":"world-`+name+`-asks","when":{"all":[{"field":"$actor.id","eq":"`+id+`"},{"field":"$request.action","in":["create","get"]}]},"then":{"effect":"allow"}}`)
		p.AddRows("approval", `{"key":"world-`+name+`-votes","when":{"all":[{"field":"$actor.id","eq":"`+id+`"},{"field":"$request.action","in":["create","get"]}]},"then":{"effect":"allow"}}`)
	}
}

// vote has kim ask for the approve of the run and lee, who opened no run, vote for it; it answers the request.
func (p *pay) vote(run string) string {
	p.T.Helper()
	r := p.ask(run)
	p.Make(p.Person("lee"), "/approvals", `{"approval_request_id":"`+r+`","verdict":"approve"}`)
	return r
}

// ask has kim ask for the approve of the run, with no vote yet; it answers the request.
func (p *pay) ask(run string) string {
	p.T.Helper()
	return p.Make(p.kim, "/approval_requests", fmt.Sprintf(`{"operation":"approve_payroll_run","record_id":%q,"input":{},"expires_at":%q}`, run, time.Now().Add(time.Hour).UTC().Format(time.RFC3339)))
}

// TestCase09PayrollEach: the run's flow makes one payslip for each payee, with the tax an expression of the step (gross times the rate, rounded to
// cents) and the net the database's; a staff member approves it in person, the flow releases it, and the bank gets one transfer of the total net. The
// 201 payees are one more than a page of the list an each reads, so nobody of the second page is left out.
func TestCase09PayrollEach(t *testing.T) {
	t.Parallel()
	payEach(t, 201)
}

// TestCase09PayrollEachLarge: the same with 1,000 payees, the ceiling of an each by its default (z0.flow.each_max). It proves nothing more and shows
// how long that takes, so it runs only when Z0_TEST_LARGE is set.
func TestCase09PayrollEachLarge(t *testing.T) {
	t.Parallel()
	if os.Getenv("Z0_TEST_LARGE") == "" {
		t.Skip("Z0_TEST_LARGE=1 runs a payroll of 1,000 payees")
	}
	payEach(t, 1000)
}

// payEach runs the payroll of n payees to the bank, and logs the time from the run's open to its computed.
func payEach(t *testing.T, payees int) {
	t.Helper()
	p := newPay(t)
	began := time.Now()
	p.payees(payees, "3000.00")
	made := time.Since(began)
	began = time.Now()
	id, fr := p.run("2026-11", "")
	// the steps take a while under -race, so the wait is for each further payslip, not for all of them
	for n := 0; n < payees; {
		p.Eventually("a further payslip is made", func() bool {
			was := n
			n = p.Count(`SELECT count(*) FROM payslips WHERE payroll_run_id = $1`, id)
			return n > was
		})
	}
	p.computed(id)
	took := time.Since(began)
	if n := p.Count(`SELECT count(DISTINCT payroll_profile_id) FROM payslips WHERE payroll_run_id = $1 AND tax = 600.00 AND net = 2400.00`, id); n != payees {
		t.Fatalf("%d payees have a payslip of tax 600.00 and net 2400.00, want %d", n, payees)
	}
	if c, out := p.approve(id, ""); c != 200 {
		t.Fatalf("approve the run: %d %v", c, out)
	}
	if got := p.Ends(fr); got != "completed" {
		t.Fatalf("the run's flow is %s: %v", got, p.Steps(fr))
	}
	p.Eventually("the run is sent", func() bool { return p.Get(p.sam, "/payroll_runs/"+id)["status"] == "sent" })
	if held := p.bank.Held()[id]; held.Lines != payees || held.Amount != fmt.Sprintf("%d.00", payees*2400) {
		t.Errorf("the bank holds %+v", held)
	}
	t.Logf("%d payees made in %s; the run computed in %s after its open", payees, made, took)
}

// TestCase09EachCeiling: a payroll of more payees than the ceiling of an each, which this deployment sets to 3, is an incident each_too_many at the
// each and no payslip is made (never a prefix); the run stays a draft. It is not parallel, because the app reads the ceiling from the environment as it starts.
//
//testhygiene:serial t.Setenv: the ceiling is read from the environment
func TestCase09EachCeiling(t *testing.T) {
	t.Setenv("Z0_SETTINGS", `{"z0.flow.each_max":3}`) //testhygiene:ok as a deployment sets it: a change through the API reaches the flows a moment later
	p := newPay(t)
	p.payees(4, "3000.00")
	id, fr := p.run("2026-11", "")
	if got, run := p.Ends(fr), p.Get(p.Owner(), "/flow_runs/"+fr); got != "incident" || run["node"] != "slips" || run["incident_code"] != "each_too_many" {
		t.Fatalf("the run's flow is %s at %v: %v", got, run["node"], run["incident_code"])
	}
	if n := p.Count(`SELECT count(*) FROM payslips WHERE payroll_run_id = $1`, id); n != 0 || p.Get(p.sam, "/payroll_runs/"+id)["status"] != "draft" {
		t.Errorf("%d payslips made past the ceiling; the run is %v", n, p.Get(p.sam, "/payroll_runs/"+id)["status"])
	}
}

// TestCase09Variance: a run whose total moves more than a tenth from the month before needs a second person's vote on a cited approval request,
// and the vote of the person who opened the run does not count; one within the tenth is approved alone.
func TestCase09Variance(t *testing.T) {
	t.Parallel()
	p := newPay(t)
	p.payees(3, "3000.00")
	nov, _ := p.run("2026-11", "")
	p.computed(nov)
	if c, out := p.approve(nov, ""); c != 200 {
		t.Fatalf("approve the first run: %d %v", c, out)
	}
	p.payees(1, "3000.00") // a fourth payee: the total grows by a third
	dec, _ := p.run("2026-12", nov)
	p.computed(dec)
	if c, out := p.approve(dec, ""); !erptest.Waits(c, out, "variance-needs-second-approval") {
		t.Fatalf("a run a third over approved alone: %d %v", c, out)
	}
	p.votes()
	r := p.ask(dec)
	p.Make(p.sam, "/approvals", `{"approval_request_id":"`+r+`","verdict":"approve"}`)
	if c, out := p.approve(dec, r); !erptest.Refused(c, out, "variance-needs-second-approval") {
		t.Fatalf("a run a third over approved with the vote of its opener: %d %v", c, out)
	}
	if c, out := p.approve(dec, p.vote(dec)); c != 200 {
		t.Fatalf("the run approved with a second person's vote: %d %v", c, out)
	}
	jan, _ := p.run("2027-01", dec)
	p.computed(jan)
	if c, out := p.approve(jan, ""); c != 200 {
		t.Errorf("a run equal to the month before approved alone: %d %v", c, out)
	}
}

// TestCase09RunChain: the month before is the server's, never the client's choice. The approved runs are one chain, whatever the votes: after
// an approved run, a run that names no previous is not approved, alone or with a second person's vote (such a run, once
// approved, would leave the last run but one free to be named); a run is the previous of one run at most (409); a run whose previous is not approved
// is not approved. So the run named is the last approved one, and the chain goes on from it. The person who opened a run does not approve it
// (four-eyes). No gross is negative and the tax rate is from 0 to 1.
func TestCase09RunChain(t *testing.T) {
	t.Parallel()
	p := newPay(t)
	for body, code := range map[string]string{ // the fields' Min and Max
		`{"name":"x","gross":"-3000.00","tax_rate":"0.2000"}`: "too_small",
		`{"name":"x","gross":"3000.00","tax_rate":"5.0000"}`:  "too_large",
		`{"name":"x","gross":"3000.00","tax_rate":"-0.1000"}`: "too_small",
	} {
		if c, out, _ := p.Do(p.sam, "POST", "/payroll_profiles", body); c != 400 || !strings.Contains(fmt.Sprint(out["errors"]), code) {
			t.Errorf("a profile %s: %d %v, want 400 %s", body, c, out, code)
		}
	}
	p.payees(3, "3000.00")
	nov, _ := p.run("2026-11", "")
	p.computed(nov)
	if c, out := p.approveAs(p.sam, nov, ""); !erptest.Refused(c, out, "four-eyes") {
		t.Errorf("the opener approves their run: %d %v", c, out)
	}
	if c, out := p.approve(nov, ""); c != 200 {
		t.Fatalf("approve the first run: %d %v", c, out)
	}
	p.payees(1, "3000.00") // a third more, which no previous run is there to compare with
	loose, _ := p.run("2026-12", "")
	p.computed(loose)
	if c, out := p.approve(loose, ""); !erptest.Refused(c, out, "no-previous-after-approved") {
		t.Errorf("a run naming no previous after an approved one, approved alone: %d %v", c, out)
	}
	dec, _ := p.run("2027-01", nov)
	if c, out, _ := p.Do(p.sam, "POST", "/payroll_runs", `{"period":"2027-02","previous_id":"`+nov+`"}`); c != 409 {
		t.Errorf("a second run naming the same previous: %d %v", c, out)
	}
	p.computed(dec)
	jan, _ := p.run("2027-03", dec)
	p.computed(jan)
	if c, out := p.approve(jan, ""); !erptest.Refused(c, out, "previous-not-approved") {
		t.Errorf("a run whose previous is not approved, approved: %d %v", c, out)
	}
	p.votes()
	if c, out := p.approve(loose, p.vote(loose)); !erptest.Refused(c, out, "no-previous-after-approved") {
		t.Errorf("a run naming no previous after an approved one, approved with a second person's vote: %d %v", c, out)
	}
	if c, out := p.approve(dec, p.vote(dec)); c != 200 { // a third over the last approved run, nov
		t.Fatalf("the run naming the last approved run, with a second person's vote: %d %v", c, out)
	}
	if c, out := p.approve(jan, ""); c != 200 {
		t.Errorf("the run naming the run just approved, equal to it, approved alone: %d %v", c, out)
	}
}

// cancel deletes the run as tok and answers the status and the answer.
func (p *pay) cancel(tok, id string) (int, map[string]any) {
	p.T.Helper()
	_, _, h := p.Do(tok, "GET", "/payroll_runs/"+id, "")
	c, out, _ := p.Do(tok, "DELETE", "/payroll_runs/"+id, "", "If-Match", h.Get("ETag"))
	return c, out
}

// TestCase09CancelUnapproved: a run that names the last approved run and is never approved holds the chain's one free slot; a staff
// member cancels it (staff-cancels, a draft or computed run), its payslips going with it (Cascade, each allowed only once its run is gone,
// ends-with-run), and the next run naming the last approved one is then accepted. An approved run is never cancelled, a run a later run names
// is not either (409 referenced), and nobody deletes a payslip of a live run.
func TestCase09CancelUnapproved(t *testing.T) {
	t.Parallel()
	p := newPay(t)
	p.payees(3, "3000.00")
	nov, _ := p.run("2026-11", "")
	p.computed(nov)
	if c, out := p.approve(nov, ""); c != 200 {
		t.Fatalf("approve the first run: %d %v", c, out)
	}
	junk, _ := p.run("2026-12", nov)
	p.computed(junk)
	if c, out, _ := p.Do(p.sam, "POST", "/payroll_runs", `{"period":"2027-01","previous_id":"`+nov+`"}`); c != 409 {
		t.Fatalf("a run naming the slot the junk run holds: %d %v", c, out)
	}
	slip := p.Items(p.sam, "/payslips?payroll_run_id="+junk)[0]["id"].(string)
	_, _, h := p.Do(p.sam, "GET", "/payslips/"+slip, "")
	if c, out, _ := p.Do(p.sam, "DELETE", "/payslips/"+slip, "", "If-Match", h.Get("ETag")); !erptest.Refused(c, out, "default") {
		t.Errorf("a payslip of a live run deleted: %d %v", c, out)
	}
	if c, out := p.cancel(p.sam, nov); !erptest.Refused(c, out, "default") {
		t.Errorf("the approved run cancelled: %d %v", c, out)
	}
	if c, out := p.cancel(p.sam, junk); c != 204 && c != 200 {
		t.Fatalf("staff cancel the computed run: %d %v", c, out)
	}
	if n := p.Count(`SELECT count(*) FROM payslips WHERE payroll_run_id = $1 AND deleted_at IS NULL`, junk); n != 0 {
		t.Errorf("the cancelled run keeps %d payslips", n)
	}
	dec, _ := p.run("2026-12", nov) // the period and the previous are free again: both Unique among the live runs
	p.computed(dec)
	jan, _ := p.run("2027-01", dec)
	p.computed(jan)
	if c, out := p.cancel(p.sam, dec); c != 409 || out["code"] != "referenced" {
		t.Errorf("a run the next run names cancelled: %d %v", c, out)
	}
	if c, out := p.approve(dec, ""); c != 200 {
		t.Errorf("the run after the cancel, equal to the last approved, approved alone: %d %v", c, out)
	}
}
