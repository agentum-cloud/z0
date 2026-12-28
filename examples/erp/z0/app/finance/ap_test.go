// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package finance_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/mail"
	"github.com/agentum-cloud/z0/examples/erp/erptest"
	"github.com/agentum-cloud/z0/examples/erp/z0/app"
)

// vendor is a vendor sam writes and kim approves.
func (b *books) vendor(code string) string {
	b.T.Helper()
	v := b.Make(b.sam, "/vendors", `{"code":"`+code+`","name":"Vendor `+code+`"}`)
	if c := b.Move(b.kim, "/vendors/"+v, "approve", ""); c != 200 {
		b.T.Fatalf("approve the vendor: %d", c)
	}
	return v
}

// newBill is a new bill of the vendor v that sam writes, of amount, due in three days, with one line of the line amount.
func (b *books) newBill(v, amount, line string) string {
	b.T.Helper()
	return b.billDue(v, amount, line, 72*time.Hour)
}

// billDue is newBill, due in the time given.
func (b *books) billDue(v, amount, line string, due time.Duration) string {
	b.T.Helper()
	id := b.Make(b.sam, "/vendor_bills", `{"vendor_id":"`+v+`","reference":"B-`+amount+`","amount":"`+amount+`","due_at":"`+time.Now().Add(due).UTC().Format(time.RFC3339)+`"}`)
	b.Make(b.sam, "/vendor_bill_lines", `{"vendor_bill_id":"`+id+`","description":"goods","qty":1,"unit_price":"`+line+`"}`)
	return id
}

// bill is an approved vendor bill of amount, due in three days: sam writes the vendor and the bill (with its line), kim approves both in person (over
// the approval level, citing a request lee, who wrote none of the bill, voted on: staffVote first).
func (b *books) bill(code, amount string, vote bool) string {
	b.T.Helper()
	id := b.newBill(b.vendor(code), amount, amount)
	r := ""
	if vote {
		r = ask(b.World, b.kim, "approve_vendor_bill", id, `{}`)
		b.Make(b.Person("lee"), "/approvals", `{"approval_request_id":"`+r+`","verdict":"approve"}`)
	}
	if c, out := cited(b.World, b.kim, "/vendor_bills/"+id, "approve", "", r); c != 200 {
		b.T.Fatalf("approve the bill: %d %v", c, out)
	}
	return id
}

// startWeek starts the weekly run by hand, as the owner: its schedule fires on a Thursday.
func (b *books) startWeek() string {
	b.T.Helper()
	return b.Make(b.Owner(), "/flow_runs", `{"flow_id":"`+b.FlowID("ap-weekly-run")+`"}`)
}

// week starts the weekly run by hand (the owner; the flow is a schedule) and answers the flow's run and the payment run it submitted.
func (b *books) week() (run, payRun string) {
	b.T.Helper()
	run = b.startWeek()
	b.Eventually("the payment run waits for its approval", func() bool { return b.WaitStatus(run) == "waiting" })
	for _, r := range b.Items(b.sam, "/payment_runs?status=submitted") {
		payRun, _ = r["id"].(string)
	}
	return run, payRun
}

// paid waits for the payment of the bill to be sent and answers it.
func (b *books) paid(bill string) map[string]any {
	b.T.Helper()
	var p map[string]any
	b.Eventually("the payment of the bill is sent", func() bool {
		ps := b.Items(b.sam, "/payments?vendor_bill_id="+bill)
		if len(ps) == 1 && ps[0]["status"] == "sent" {
			p = ps[0]
		}
		return p != nil
	})
	return p
}

// TestCase04BillApprovalAndWeeklyRun: a bill is approved in person by a staff member who wrote none of it and whose vendor is approved; the
// weekly run (a cron, checked at the save) pays the approved bills whose date is less than a week away: one payment each, a run that a staff member approves in
// person, then each payment released to the bank and marked sent, and the bill paid. Over the weekly limit the approve needs a cited approval
// request with a second person's vote (the person makes the cited write, the run waits on the state).
func TestCase04BillApprovalAndWeeklyRun(t *testing.T) {
	t.Parallel()
	billApprovalAndWeeklyRun(t, newBooks(t))
}

func billApprovalAndWeeklyRun(t *testing.T, b *books) {
	t.Helper()
	o, fid := b.Owner(), b.FlowID("ap-weekly-run")
	if f := b.Get(o, "/flows/"+fid); f["active_version_id"] == nil || f["schedule_started_at"] == nil {
		t.Fatalf("the weekly run is not in force with its schedule: %v", f)
	}
	for _, bad := range []string{`{"cron":"0 9 * * 4"}`, `{"cron":"0 9 * * 8","tz":"Europe/Paris"}`, `{"cron":"0 9 30 2 *","tz":"Europe/Paris"}`} {
		if c, out, _ := b.Do(o, "POST", "/flow_versions", `{"flow_id":"`+fid+`","definition":{"trigger":{"schedule":`+bad+`},"steps":[{"stepId":"d","delay":"1h"}]}}`); c != 422 {
			t.Errorf("the schedule %s is saved: %d %v", bad, c, out)
		}
	}
	v := b.Make(b.sam, "/vendors", `{"code":"V0","name":"New vendor"}`)
	own := b.Make(b.kim, "/vendor_bills", `{"vendor_id":"`+v+`","reference":"B-0","amount":"10.00","due_at":"`+time.Now().Add(time.Hour).UTC().Format(time.RFC3339)+`"}`)
	b.Make(b.kim, "/vendor_bill_lines", `{"vendor_bill_id":"`+own+`","description":"goods","qty":1,"unit_price":"10.00"}`)
	if c, out := cited(b.World, b.sam, "/vendor_bills/"+own, "approve", "", ""); !erptest.Refused(c, out, "default") || out["code"] != "forbidden" {
		t.Errorf("a bill of a vendor not approved is approved: %d %v", c, out)
	}
	if c := b.Move(b.kim, "/vendors/"+v, "approve", ""); c != 200 {
		t.Fatalf("approve the vendor: %d", c)
	}
	if c, out := cited(b.World, b.kim, "/vendor_bills/"+own, "approve", "", ""); !erptest.Refused(c, out, "four-eyes") {
		t.Errorf("its writer approves the bill: %d %v", c, out)
	}
	bill := b.bill("V1", "1200.00", false)
	_, payRun := b.week()
	if c := b.Move(b.kim, "/payment_runs/"+payRun, "approve", ""); c != 200 {
		t.Fatalf("approve the run: %d", c)
	}
	p := b.paid(bill)
	if held := b.bank.Held()[p["id"].(string)]; held.Amount != "1200.00" || p["bank_ref"] == nil || b.Get(b.sam, "/vendor_bills/"+bill)["status"] != "paid" {
		t.Errorf("the bank holds %v, the payment is %v, the bill %v", held, p, b.Get(b.sam, "/vendor_bills/"+bill)["status"])
	}
	if b.Get(b.sam, "/vendor_bills/"+own)["status"] != "new" {
		t.Errorf("a bill not approved was paid")
	}

	b.staffVote(b.UserID("kim"), b.UserID("sam"), b.UserID("lee"))
	big := b.bill("V2", "150000.00", true)
	_, payRun = b.week()
	if c, out := cited(b.World, b.kim, "/payment_runs/"+payRun, "approve", "", ""); !erptest.Waits(c, out, "over-weekly-limit") {
		t.Fatalf("a run over the limit approved alone: %d %v", c, out)
	}
	r := ask(b.World, b.kim, "approve_payment_run", payRun, `{}`)
	b.Make(b.sam, "/approvals", `{"approval_request_id":"`+r+`","verdict":"approve"}`)
	if c, out := cited(b.World, b.kim, "/payment_runs/"+payRun, "approve", "", r); c != 200 {
		t.Fatalf("the run approved with a second person's vote: %d %v", c, out)
	}
	if p := b.paid(big); b.bank.Held()[p["id"].(string)].Amount != "150000.00" {
		t.Errorf("the bank holds %v", b.bank.Held())
	}
}

// TestCase04BankSendOnce: the bank loses its first answer (it holds the transfer, the handler gets no reference); the delivery is made again
// under the same key, the bank answers the transfer it holds, and the payment is sent once: one transfer in the bank, two posts, one reference.
func TestCase04BankSendOnce(t *testing.T) {
	t.Parallel()
	b := newBooks(t)
	b.bank.DropFirstAnswers()
	bill := b.bill("V1", "300.00", false)
	_, payRun := b.week()
	if c := b.Move(b.kim, "/payment_runs/"+payRun, "approve", ""); c != 200 {
		t.Fatalf("approve the run: %d", c)
	}
	p := b.paid(bill)
	id := p["id"].(string)
	if held := b.bank.Held(); len(held) != 1 || held[id].Amount != "300.00" || b.bank.Calls(id) != 2 || p["bank_ref"] != "BANK-1" {
		t.Errorf("the bank holds %v after %d posts; the payment is %v", held, b.bank.Calls(id), p)
	}
}

// TestCase04BillRules: what the approver saw is what is paid. An approved bill's amount, vendor and due date cannot be patched; a bill whose
// amount is not the sum of its lines is not approved; over the approval level the approve needs a second person's vote, and the vote of the
// bill's writer does not count; no amount or unit price
// is negative (a negative bill would bring a run under the weekly limit). Each refusal names its row.
func TestCase04BillRules(t *testing.T) {
	t.Parallel()
	billRules(t, newBooks(t))
}

// byDepartment is newBooks where the rows of what the company pays ask for the department accounting and no more for any of the staff: sam, kim and lee are in it.
func byDepartment(t *testing.T) *books {
	t.Helper()
	b := newBooks(t)
	b.Department("accounting", []string{"vendor_bill", "vendor_bill_line", "payment_run", "payment"}, b.UserID("sam"), b.UserID("kim"), b.UserID("lee"))
	return b
}

// TestCase04BillRulesByDepartment: the rules of the bills are the same where a department has them, and who is in it is told of a bill that waits for others,
// though they read their own membership alone; whoever is in no department is told nothing.
func TestCase04BillRulesByDepartment(t *testing.T) {
	t.Parallel()
	b := byDepartment(t)
	billRules(t, b)
	if own := b.Items(b.kim, "/group_members"); len(own) != 1 || own[0]["user_id"] != b.UserID("kim") {
		t.Errorf("kim lists the memberships %v, want their own alone", own)
	}
	large := b.newBill(b.vendor("V3"), "70000.00", "70000.00")
	_, _, h := b.Do(b.kim, "GET", "/vendor_bills/"+large, "")
	if c, out, _ := b.Do(b.Person("max"), "POST", "/vendor_bills/"+large+"/approve", "{}", "If-Match", h.Get("ETag")); c != 404 || out["approvable"] != nil {
		t.Errorf("max, who is in no department: %d %v, want a 404", c, out)
	}
}

// TestCase04WeeklyRunByDepartment is the weekly run where the department has it.
func TestCase04WeeklyRunByDepartment(t *testing.T) {
	t.Parallel()
	billApprovalAndWeeklyRun(t, byDepartment(t))
}

func billRules(t *testing.T, b *books) {
	t.Helper()
	v, other := b.vendor("V1"), b.vendor("V2")
	ok := b.newBill(v, "10.00", "10.00")
	if c, out := patch(b.World, b.kim, "/vendor_bills/"+ok, `{"vendor_id":"`+other+`","status":"approved"}`); !erptest.Refused(c, out, "approved-by-the-step-alone") {
		t.Errorf("kim names another vendor and approves in one request: %d %v", c, out)
	}
	if c, out := cited(b.World, b.kim, "/vendor_bills/"+ok, "approve", "", ""); c != 200 {
		t.Fatalf("approve the bill: %d %v", c, out)
	}
	for _, body := range []string{`{"amount":"99999.00"}`, `{"vendor_id":"` + other + `"}`, `{"due_at":"` + time.Now().Add(time.Hour).UTC().Format(time.RFC3339) + `"}`} {
		if c, out := patch(b.World, b.sam, "/vendor_bills/"+ok, body); !erptest.Refused(c, out, "approved-bill-kept") {
			t.Errorf("a patch %s of an approved bill: %d %v", body, c, out)
		}
	}
	if got := b.Get(b.sam, "/vendor_bills/"+ok); got["amount"] != "10.00" || got["vendor_id"] != v {
		t.Errorf("the approved bill changed: %v", got)
	}
	padded := b.newBill(v, "50.00", "10.00")
	if c, out := cited(b.World, b.kim, "/vendor_bills/"+padded, "approve", "", ""); !erptest.Refused(c, out, "amount-is-lines") {
		t.Errorf("a bill of 50.00 with lines of 10.00 approved: %d %v", c, out)
	}
	large := b.newBill(v, "60000.00", "60000.00")
	if c, out := cited(b.World, b.kim, "/vendor_bills/"+large, "approve", "", ""); !erptest.Waits(c, out, "over-approval-level") {
		t.Errorf("a bill over the approval level approved alone: %d %v", c, out)
	}
	b.staffVote(b.UserID("kim"), b.UserID("sam"), b.UserID("lee"))
	r := ask(b.World, b.kim, "approve_vendor_bill", large, `{}`)
	b.Make(b.sam, "/approvals", `{"approval_request_id":"`+r+`","verdict":"approve"}`)
	if c, out := cited(b.World, b.kim, "/vendor_bills/"+large, "approve", "", r); !erptest.Refused(c, out, "over-approval-level") {
		t.Errorf("a bill over the level approved with the vote of its writer: %d %v", c, out)
	}
	b.Make(b.Person("lee"), "/approvals", `{"approval_request_id":"`+r+`","verdict":"approve"}`)
	if c, out := cited(b.World, b.kim, "/vendor_bills/"+large, "approve", "", r); c != 200 {
		t.Errorf("a bill over the level approved with a second person's vote: %d %v", c, out)
	}
	if c, out, _ := b.Do(b.sam, "POST", "/vendor_bills", `{"vendor_id":"`+v+`","reference":"B-N","amount":"-60000.00","due_at":"`+time.Now().Add(time.Hour).UTC().Format(time.RFC3339)+`"}`); c != 400 || !strings.Contains(fmt.Sprint(out["errors"]), "too_small") {
		t.Errorf("a negative bill: %d %v", c, out)
	}
	draft := b.newBill(v, "5.00", "5.00")
	if c, out, _ := b.Do(b.sam, "POST", "/vendor_bill_lines", `{"vendor_bill_id":"`+draft+`","description":"refund","qty":1,"unit_price":"-5.00"}`); c != 400 || !strings.Contains(fmt.Sprint(out["errors"]), "too_small") {
		t.Errorf("a negative line: %d %v", c, out)
	}
}

// restart closes the app and starts it again on its database, as a deploy does. The people keep their tokens.
func (b *books) restart() {
	b.T.Helper()
	b.App.Close()
	id, err := app.Identity(context.Background(), erptest.Resource)
	if err != nil {
		b.T.Fatal(err)
	}
	b.T.Cleanup(id.Close)
	send := func(context.Context, mail.Message) error { return nil }
	b.App, err = z0.New(app.All, slices.Concat(app.Seed, app.Plugins(id, send), []z0.Option{z0.WithPool(b.Pool),
		z0.WithAuth(erptest.Resource, id.Verify, id.Issuer()), z0.WithKeyEncryptionKey(bytes.Repeat([]byte{0x5a}, 32))})...) // erptest's key: the database is sealed under it
	if err != nil {
		b.T.Fatal(err)
	}
	b.T.Cleanup(b.App.Close)
}

// newVersion puts the definition of the flow in force again, as a version of its own.
func (b *books) newVersion(fid string) {
	b.T.Helper()
	def, err := json.Marshal(b.Get(b.Owner(), "/flow_versions/"+fmt.Sprint(b.Get(b.Owner(), "/flows/"+fid)["active_version_id"]))["definition"])
	if err != nil {
		b.T.Fatal(err)
	}
	b.Activate(b.Make(b.Owner(), "/flow_versions", `{"flow_id":"`+fid+`","definition":`+string(def)+`}`))
}

// TestCase04FirstWeek: the weekly run pays every approved bill whose date is less than a week away or past, whenever the bill was written and whenever
// the flow was put in force, and each bill once: over a restart, a second version, a run with nothing to pay and two runs at the same time. A bill
// due later waits for the run of its week. One that nobody approved, one of a vendor not approved and one whose approval a rule refused are never paid.
func TestCase04FirstWeek(t *testing.T) {
	t.Parallel()
	b := newBooks(t)
	const day = 24 * time.Hour
	v := b.vendor("V1")
	approved := func(amount string, due time.Duration) string {
		id := b.billDue(v, amount, amount, due)
		if c, out := cited(b.World, b.kim, "/vendor_bills/"+id, "approve", "", ""); c != 200 {
			t.Fatalf("approve the bill of %s: %d %v", amount, c, out)
		}
		return id
	}
	five, past, ten := approved("5.00", 5*day), approved("3.00", -3*day), approved("10.00", 10*day)
	stranger := b.Make(b.sam, "/vendors", `{"code":"V2","name":"Vendor V2"}`)
	never := map[string]string{"nobody approved": b.billDue(v, "7.00", "7.00", 5*day), "of a vendor not approved": b.billDue(stranger, "8.00", "8.00", 5*day), "refused": b.billDue(v, "9.00", "1.00", 5*day)}
	for what, row := range map[string]string{"of a vendor not approved": "default", "refused": "amount-is-lines"} {
		if c, out := cited(b.World, b.kim, "/vendor_bills/"+never[what], "approve", "", ""); !erptest.Refused(c, out, row) {
			t.Fatalf("the approval of the bill %s: %d %v", what, c, out)
		}
	}
	b.newVersion(b.FlowID("ap-weekly-run")) // the bills are older than the version in force

	run, payRun := b.week()
	b.restart()
	if c := b.Move(b.kim, "/payment_runs/"+payRun, "approve", ""); c != 200 {
		t.Fatalf("approve the run: %d", c)
	}
	b.paid(five)
	b.paid(past)
	if got := b.Ends(run); got != "completed" {
		t.Errorf("the weekly run is %s", b.why(run))
	}
	if ps := b.Items(b.sam, "/payments?vendor_bill_id="+ten); len(ps) != 0 {
		t.Errorf("the bill due in ten days is paid now: %v", ps)
	}
	if run = b.startWeek(); b.Ends(run) != "completed" || b.Count(`SELECT count(*) FROM payments`) != 2 {
		t.Errorf("a run with nothing to pay: %s, and %d payments", b.why(run), b.Count(`SELECT count(*) FROM payments`))
	}

	if _, err := b.Pool.Exec(t.Context(), `UPDATE vendor_bills SET due_at = due_at - interval '4 days' WHERE id = $1`, ten); err != nil { // four days go by
		t.Fatal(err)
	}
	pair := []string{b.startWeek(), b.startWeek()} // the one that comes second finds the bill taken, and has nothing to pay
	b.Eventually("one of the two runs waits for its approval and the other has ended", func() bool {
		waits, ended := 0, 0
		for _, r := range pair {
			if b.WaitStatus(r) == "waiting" {
				waits++
			} else if b.Get(b.Owner(), "/flow_runs/"+r)["status"] == "completed" {
				ended++
			}
		}
		return waits == 1 && ended == 1
	})
	for _, r := range b.Items(b.sam, "/payment_runs?status=submitted") {
		if c := b.Move(b.kim, "/payment_runs/"+r["id"].(string), "approve", ""); c != 200 {
			t.Fatalf("approve the run: %d", c)
		}
	}
	b.paid(ten)

	held := b.bank.Held()
	for bill, amount := range map[string]string{five: "5.00", past: "3.00", ten: "10.00"} {
		p := b.paid(bill) // the one payment there is of it
		if id := p["id"].(string); held[id].Amount != amount || b.bank.Calls(id) != 1 || b.Get(b.sam, "/vendor_bills/"+bill)["status"] != "paid" {
			t.Errorf("the bill of %s: the bank holds %v after %d orders, and the bill is %v", amount, held[id], b.bank.Calls(id), b.Get(b.sam, "/vendor_bills/"+bill)["status"])
		}
	}
	for what, bill := range never {
		if ps := b.Items(b.sam, "/payments?vendor_bill_id="+bill); len(ps) != 0 || b.Get(b.sam, "/vendor_bills/"+bill)["status"] != "new" {
			t.Errorf("the bill %s: %v, payments %v", what, b.Get(b.sam, "/vendor_bills/"+bill)["status"], ps)
		}
	}
	if len(held) != 3 {
		t.Errorf("the bank holds %d transfers, want 3: %v", len(held), held)
	}
}

// TestCase04RunBesideAnother: a weekly run that meets a bill another run has taken since it listed the bills passes over it and goes on: the bills before
// and after it are paid by this run, and that one by the other. A run whose every bill was taken asks for no approval. The moment between the list and
// the payment is made by hand: the bill is approved again while the other run's payment of it is there.
func TestCase04RunBesideAnother(t *testing.T) {
	t.Parallel()
	b := newBooks(t)
	v := b.vendor("V1")
	first, taken, last := b.newBill(v, "1.00", "1.00"), b.newBill(v, "2.00", "2.00"), b.newBill(v, "3.00", "3.00") // the order of the list
	approve := func(paths ...string) {
		t.Helper()
		for _, p := range paths {
			if c, out := cited(b.World, b.kim, p, "approve", "", ""); c != 200 {
				t.Fatalf("approve %s: %d %v", p, c, out)
			}
		}
	}
	status := func(s string) {
		t.Helper()
		if _, err := b.Pool.Exec(t.Context(), `UPDATE vendor_bills SET status = $2 WHERE id = $1`, taken, s); err != nil {
			t.Fatal(err)
		}
	}
	approve("/vendor_bills/" + taken)
	other, _ := b.week()
	approve("/vendor_bills/"+first, "/vendor_bills/"+last)
	status("approved")
	run := b.startWeek()
	b.Eventually("the run beside it waits for its approval", func() bool { return b.WaitStatus(run) == "waiting" })
	none := b.startWeek()
	if got := b.Ends(none); got != "completed" || len(b.Items(b.sam, "/payment_runs?status=submitted")) != 2 {
		t.Errorf("a run whose one bill was taken: %s; submitted: %v", b.why(none), b.Items(b.sam, "/payment_runs?status=submitted"))
	}
	status("scheduled")
	for _, r := range b.Items(b.sam, "/payment_runs?status=submitted") {
		approve("/payment_runs/" + r["id"].(string))
	}
	for _, bill := range []string{first, taken, last} {
		if p := b.paid(bill); b.bank.Calls(p["id"].(string)) != 1 || b.Get(b.sam, "/vendor_bills/"+bill)["status"] != "paid" {
			t.Errorf("the bill %s: %d orders, %v", bill, b.bank.Calls(p["id"].(string)), b.Get(b.sam, "/vendor_bills/"+bill)["status"])
		}
	}
	for _, r := range []string{other, run} {
		if b.Ends(r) != "completed" {
			t.Errorf("the run: %s", b.why(r))
		}
	}
}
