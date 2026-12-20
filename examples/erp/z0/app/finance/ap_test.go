// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package finance_test

import (
	"testing"
	"time"
)

// bill is an approved vendor bill of amount, marked due: sam writes the vendor and the bill (with its line), kim approves both in person, and
// the owner starts the date flow ap-due on the bill by hand (its date path waits for the scan, case 5).
func (b *books) bill(code, amount string) string {
	b.T.Helper()
	v := b.Make(b.sam, "/vendors", `{"code":"`+code+`","name":"Vendor `+code+`"}`)
	if c := b.Move(b.kim, "/vendors/"+v, "approve", ""); c != 200 {
		b.T.Fatalf("approve the vendor: %d", c)
	}
	id := b.Make(b.sam, "/vendor_bills", `{"vendor_id":"`+v+`","reference":"B-`+code+`","amount":"`+amount+`","due_at":"`+time.Now().Add(72*time.Hour).UTC().Format(time.RFC3339)+`"}`)
	b.Make(b.sam, "/vendor_bill_lines", `{"vendor_bill_id":"`+id+`","description":"goods","qty":1,"unit_price":"`+amount+`"}`)
	if c := b.Move(b.kim, "/vendor_bills/"+id, "approve", ""); c != 200 {
		b.T.Fatalf("approve the bill: %d", c)
	}
	if run := b.Start(b.FlowID("ap-due"), id); b.Ends(run) != "done" || b.Get(b.sam, "/vendor_bills/"+id)["due"] != "yes" {
		b.T.Fatalf("the bill falls due: the run %s", b.why(run))
	}
	return id
}

// week starts the weekly run by hand (the owner; the flow is a schedule) and answers the flow's run and the payment run it submitted.
func (b *books) week() (run, payRun string) {
	b.T.Helper()
	run = b.Make(b.Owner(), "/flow_runs", `{"flow_id":"`+b.FlowID("ap-weekly-run")+`"}`)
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
// weekly run (a cron, checked at the save) pays the approved bills that are due: one payment each, a run that a staff member approves in
// person, then each payment released to the bank and confirmed, and the bill paid. Over the weekly limit the approve needs a cited approval
// request with a second person's vote (the person makes the cited write, the run waits on the state: D107 b).
func TestCase04BillApprovalAndWeeklyRun(t *testing.T) {
	t.Parallel()
	b := newBooks(t)
	o, fid := b.Owner(), b.FlowID("ap-weekly-run")
	if f := b.Get(o, "/flows/"+fid); f["active_version_id"] == nil || f["schedule_started_at"] == nil {
		t.Fatalf("the weekly run is not in force with its schedule: %v", f)
	}
	for _, bad := range []string{`{"cron":"0 9 * * 4"}`, `{"cron":"0 9 * * 8","tz":"Europe/Paris"}`, `{"cron":"0 9 30 2 *","tz":"Europe/Paris"}`} {
		if c, out, _ := b.Do(o, "POST", "/flow_versions", `{"flow_id":"`+fid+`","definition":{"trigger":{"schedule":`+bad+`},"steps":[{"stepId":"d","delay":"1h"}]}}`); c != 422 {
			t.Errorf("the schedule %s is saved: %d %v", bad, c, out)
		}
	}
	b.ownerStarts("vendor_bill")
	v := b.Make(b.sam, "/vendors", `{"code":"V0","name":"New vendor"}`)
	own := b.Make(b.kim, "/vendor_bills", `{"vendor_id":"`+v+`","reference":"B-0","amount":"10.00","due_at":"`+time.Now().Add(time.Hour).UTC().Format(time.RFC3339)+`"}`)
	if c := b.Move(b.sam, "/vendor_bills/"+own, "approve", ""); c != 403 {
		t.Errorf("a bill of a vendor not approved is approved: %d", c)
	}
	if c := b.Move(b.kim, "/vendors/"+v, "approve", ""); c != 200 {
		t.Fatalf("approve the vendor: %d", c)
	}
	if c := b.Move(b.kim, "/vendor_bills/"+own, "approve", ""); c != 403 {
		t.Errorf("its writer approves the bill: %d", c)
	}
	bill := b.bill("V1", "1200.00")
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

	big := b.bill("V2", "150000.00")
	_, payRun = b.week()
	if c, out := cited(b.World, b.kim, "/payment_runs/"+payRun, "approve", "", ""); c != 403 || out["row"] != "over-weekly-limit" {
		t.Fatalf("a run over the limit approved alone: %d %v", c, out)
	}
	b.staffVote(b.UserID("kim"), b.UserID("sam"))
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
	b.ownerStarts("vendor_bill")
	bill := b.bill("V1", "300.00")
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
