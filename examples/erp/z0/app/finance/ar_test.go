// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package finance_test

import (
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/examples/erp/internal/erptest"
)

// number is the number an invoice holds now ("" for none).
func (b *books) number(id string) string {
	b.T.Helper()
	n, _ := b.Get(b.sam, "/invoices/"+id)["number"].(string)
	return n
}

// next is the next number of the series of the year.
func (b *books) next(series string) any {
	b.T.Helper()
	s := b.Items(b.sam, "/number_series?code="+series)
	if len(s) != 1 {
		b.T.Fatalf("the series %s: %v", series, s)
	}
	return s[0]["next"]
}

// TestNumberingGapFree: 32 issues at once take the numbers 1 to 32 of the year's series, none twice and none skipped; the series is at 33.
// Each issue takes its number in its own transaction (the module's SQL updates the series' row), so PostgreSQL makes the issues wait on that row
// and runs again those it aborts; an issue whose retry budget ran out answers 503, and the test sends it again. Both are recorded.
func TestNumberingGapFree(t *testing.T) {
	t.Parallel()
	b := newBooks(t)
	const n = 32
	ids := make([]string, n)
	for i := range ids {
		ids[i] = b.invoice("", "1", "10.00")
	}
	codes := make([]int, n)
	var resent atomic.Int64
	var wg sync.WaitGroup
	began := time.Now()
	for i, id := range ids {
		wg.Go(func() {
			for range 20 {
				if codes[i], _ = b.issue(id, year+"-06-15"); codes[i] != 503 && codes[i] != 409 {
					return
				}
				resent.Add(1)
			}
		})
	}
	wg.Wait()
	took := time.Since(began)
	var got, want []string
	for i, id := range ids {
		if codes[i] != 200 {
			t.Fatalf("the issue of invoice %d: %d", i, codes[i])
		}
		got, want = append(got, b.number(id)), append(want, fmt.Sprintf("INV-%s-%06d", year, i+1))
	}
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Errorf("the numbers %v, want %v", got, want)
	}
	if nx := b.next("INV"); fmt.Sprint(nx) != "33" {
		t.Errorf("the series is at %v, want 33", nx)
	}
	t.Logf("%d issues at once: %s, %d sent again after a 503 or a 409", n, took, resent.Load())
}

// TestNumberingRollback: an issue refused late in its own transaction (its journal entry falls in a locked period, after the number was
// taken) gives the number back: the invoice stays a draft with none, and the next issue takes it. A cancellation is a credit note, numbered in
// its own series, and the issued invoice it cancels keeps its number and is never deleted.
func TestNumberingRollback(t *testing.T) {
	t.Parallel()
	b := newBooks(t)
	b.lock(year+"-01", year+"-01-01", year+"-01-31")
	first, refused, third := b.invoice("", "1", "10.00"), b.invoice("", "1", "20.00"), b.invoice("", "1", "30.00")
	if c, out := b.issue(first, year+"-06-15"); c != 200 || b.number(first) != "INV-"+year+"-000001" {
		t.Fatalf("the first issue: %d %v", c, out)
	}
	if c, out := b.issue(refused, year+"-01-15"); c != 422 || out["code"] != "database_refused" || out["detail"] != "the period is locked" {
		t.Fatalf("an issue into the locked period: %d %v", c, out)
	}
	if inv := b.Get(b.sam, "/invoices/"+refused); inv["status"] != "draft" || inv["number"] != nil || inv["issued_on"] != nil {
		t.Errorf("the refused invoice: %v", inv)
	}
	if fmt.Sprint(b.next("INV")) != "2" {
		t.Errorf("the refused issue kept a number: the series is at %v", b.next("INV"))
	}
	if c, out := b.issue(third, year+"-06-16"); c != 200 || b.number(third) != "INV-"+year+"-000002" {
		t.Fatalf("the issue after the refused one: %d %v, number %s", c, out, b.number(third))
	}
	cn := b.Make(b.sam, "/credit_notes", `{"invoice_id":"`+first+`","issued_on":"`+year+`-06-20"}`)
	if got := b.Get(b.sam, "/credit_notes/"+cn); got["number"] != "CRN-"+year+"-000001" || got["amount"] != "10.00" {
		t.Errorf("the credit note: %v", got)
	}
	if inv := b.Get(b.sam, "/invoices/"+first); inv["status"] != "cancelled" || inv["number"] != "INV-"+year+"-000001" {
		t.Errorf("the credited invoice: %v", inv)
	}
	_, _, h := b.Do(b.sam, "GET", "/invoices/"+first, "")
	if c, out, _ := b.Do(b.sam, "DELETE", "/invoices/"+first, "", "If-Match", h.Get("ETag")); !erptest.Refused(c, out, "issued-invoice-kept") {
		t.Errorf("the delete of an issued invoice: %d %v", c, out)
	}
	if c, out := cited(b.World, b.sam, "/invoices/"+third, "cancel", "", ""); !erptest.Refused(c, out, "default") {
		t.Errorf("a cancel with no credit note: %d %v", c, out)
	}
}

// TestInvoicePostsJournalOrNothing: the issue posts the invoice's entry in its own transaction (the Hook's Writer): receivables
// debited and revenue credited by the total of the lines. An issue whose entry the database refuses (a locked period) leaves no entry and no
// line, and the invoice as it was.
func TestInvoicePostsJournalOrNothing(t *testing.T) {
	t.Parallel()
	b := newBooks(t)
	b.lock(year+"-01", year+"-01-01", year+"-01-31")
	inv := b.invoice("", "2", "10.00", "1", "5.50")
	if c, out := b.issue(inv, year+"-06-15"); c != 200 || out["total"] != "25.50" {
		t.Fatalf("the issue: %d %v", c, out)
	}
	es := b.Items(b.sam, "/journal_entries?invoice_id="+inv)
	if len(es) != 1 || es[0]["posting_date"] != year+"-06-15" {
		t.Fatalf("the entries of the invoice: %v", es)
	}
	accounts := map[string]string{}
	for _, a := range b.Items(b.sam, "/accounts") {
		accounts[a["id"].(string)] = a["code"].(string)
	}
	lines := map[string]string{}
	for _, l := range b.Items(b.sam, "/journal_lines?journal_entry_id="+es[0]["id"].(string)) {
		lines[accounts[fmt.Sprint(l["account_id"])]] = fmt.Sprint(l["debit"], "/", l["credit"])
	}
	if want := map[string]string{"1100": "25.50/<nil>", "4000": "<nil>/25.50"}; fmt.Sprint(lines) != fmt.Sprint(want) {
		t.Errorf("the lines %v, want %v", lines, want)
	}
	late := b.invoice("", "1", "7.00")
	if c, out := b.issue(late, year+"-01-20"); c != 422 || out["code"] != "database_refused" {
		t.Fatalf("an issue into the locked period: %d %v", c, out)
	}
	if n := b.Count(`SELECT count(*) FROM journal_entries WHERE invoice_id = $1`, late) + b.Count(`SELECT count(*) FROM journal_lines`); n != 2 {
		t.Errorf("the refused issue left an entry or a line: %d rows beside the first entry's two lines", n-2)
	}
	if inv := b.Get(b.sam, "/invoices/"+late); inv["status"] != "draft" || inv["total"] != nil {
		t.Errorf("the refused invoice: %v", inv)
	}
	if c, out, _ := b.Do(b.sam, "POST", "/invoice_lines", `{"invoice_id":"`+late+`","description":"refund","qty":1,"unit_price":"-5.00"}`); c != 400 || !strings.Contains(fmt.Sprint(out["errors"]), "too_small") {
		t.Errorf("a negative line: %d %v", c, out)
	}
}

// dunningAt is a due date whose reminder (the flow ar-dunning, a week after it) falls in after seconds.
func dunningAt(after time.Duration) string {
	return time.Now().Add(after - 168*time.Hour).UTC().Format(time.RFC3339)
}

// level is the dunning level of an invoice.
func (b *books) level(id string) string {
	return fmt.Sprint(b.Get(b.sam, "/invoices/"+id)["dunning_level"])
}

// TestCase05DunningByDueDate: an issued invoice is reminded a week after its due date, by the date flow ar-dunning: no person and no daily
// scan of the app. The scan of z0 comes at the next due date (never later than z0.flow.wait_poll, 5 minutes by default); a draft
// due at the same instant is not reminded (the criteria).
func TestCase05DunningByDueDate(t *testing.T) {
	t.Parallel()
	b := newBooks(t)
	due := dunningAt(20 * time.Second)
	issued, draft := b.invoice(`,"due_at":"`+due+`"`, "1", "100.00"), b.invoice(`,"due_at":"`+due+`"`, "1", "100.00")
	if c, out := b.issue(issued, year+"-06-15"); c != 200 {
		t.Fatalf("the issue: %d %v", c, out)
	}
	began := time.Now()
	if !waitFor(7*time.Minute, func() bool { return b.level(issued) == "1" }) {
		t.Fatalf("no reminder of %s in 7 minutes; the runs:%s", issued, b.runs("ar-dunning"))
	}
	t.Logf("the reminder came %s after the invoice", time.Since(began))
	fid := b.FlowID("ar-dunning")
	if got := b.Ends(b.RunOn(fid, issued)); got != "completed" {
		t.Errorf("the run of the reminder is %s", got)
	}
	if b.level(draft) != "0" || b.Count(`SELECT count(*) FROM flow_runs WHERE flow_id = $1 AND record_id = $2`, fid, draft) != 0 {
		t.Errorf("the draft was reminded")
	}
}

// TestCase05RedatedInvoice: a due date moved later before its reminder ran moves the reminder: the scan that reminds an invoice due at the old
// instant reminds nothing of the moved one, and starts no run for it. An issued invoice is never patched (its customer, its due date): the
// due date moves by the action redate, which has its own staff row.
func TestCase05RedatedInvoice(t *testing.T) {
	t.Parallel()
	b := newBooks(t)
	due := dunningAt(20 * time.Second)
	kept, moved := b.invoice(`,"due_at":"`+due+`"`, "1", "100.00"), b.invoice(`,"due_at":"`+due+`"`, "1", "100.00")
	for _, id := range []string{kept, moved} {
		if c, out := b.issue(id, year+"-06-15"); c != 200 {
			t.Fatalf("the issue: %d %v", c, out)
		}
	}
	other := b.Make(b.sam, "/customers", `{"code":"C2","name":"Two","email":"two@example.com"}`)
	for _, body := range []string{`{"customer_id":"` + other + `"}`, `{"due_at":"` + dunningAt(time.Hour) + `"}`} {
		if c, out := patch(b.World, b.sam, "/invoices/"+moved, body); !erptest.Refused(c, out, "issued-invoice-frozen") {
			t.Errorf("a patch %s of an issued invoice: %d %v", body, c, out)
		}
	}
	if c, out := cited(b.World, b.sam, "/invoices/"+moved, "redate", `{"due_at":"`+dunningAt(time.Hour)+`"}`, ""); c != 200 {
		t.Fatalf("the new due date: %d %v", c, out)
	}
	if !waitFor(7*time.Minute, func() bool { return b.level(kept) == "1" }) {
		t.Fatalf("no reminder of %s in 7 minutes; the runs:%s", kept, b.runs("ar-dunning"))
	}
	fid := b.FlowID("ar-dunning")
	if b.level(moved) != "0" || b.Count(`SELECT count(*) FROM flow_runs WHERE flow_id = $1 AND record_id = $2`, fid, moved) != 0 {
		t.Errorf("the re-dated invoice was reminded at its old date")
	}
}

// TestDatesBeforeTheActivation is what docs/flow.md, "Dates", tells its reader to do: a date that came due before the version was in force makes no run,
// the filter on the field at activated_at less the offset lists what was left out, a start by hand makes the run, and a new version draws the line again.
func TestDatesBeforeTheActivation(t *testing.T) {
	t.Parallel()
	b := newBooks(t)
	fid := b.FlowID("ar-dunning")
	left := func() (ids []string) { // GET /invoices?status=issued&due_at_lte=<activated_at less 168h>
		at, err := time.Parse(time.RFC3339, fmt.Sprint(b.Get(b.Owner(), "/flows/"+fid)["activated_at"]))
		if err != nil {
			t.Fatal(err)
		}
		for _, inv := range b.Items(b.sam, "/invoices?status=issued&due_at_lte="+at.Add(-168*time.Hour).UTC().Format(time.RFC3339Nano)) {
			ids = append(ids, inv["id"].(string))
		}
		return ids
	}
	old, soon := b.invoice(`,"due_at":"`+dunningAt(-72*time.Hour)+`"`, "1", "100.00"), b.invoice(`,"due_at":"`+dunningAt(20*time.Second)+`"`, "1", "100.00")
	for _, id := range []string{old, soon} {
		if c, out := b.issue(id, year+"-06-15"); c != 200 {
			t.Fatalf("the issue: %d %v", c, out)
		}
	}
	if got := left(); !slices.Equal(got, []string{old}) {
		t.Errorf("the filter lists %v, want %s alone", got, old)
	}
	if !waitFor(7*time.Minute, func() bool { return b.level(soon) == "1" }) {
		t.Fatalf("no reminder of %s in 7 minutes; the runs:%s", soon, b.runs("ar-dunning"))
	}
	b.Ends(b.RunOn(fid, soon))
	if b.level(old) != "0" || len(b.Runs(fid)) != 1 {
		t.Errorf("the invoice whose date was before the activation: level %s, the runs:%s", b.level(old), b.runs("ar-dunning"))
	}
	b.ownerStarts("invoice")
	if run := b.Start(fid, old); b.Ends(run) != "completed" || b.level(old) != "1" {
		t.Errorf("the start by hand: %s", b.why(run))
	}
	b.newVersion(fid)
	if got := left(); len(got) != 2 || len(b.Runs(fid)) != 2 {
		t.Errorf("a new version leaves out %v and the flow has %d runs, want both invoices and 2", got, len(b.Runs(fid)))
	}
}
