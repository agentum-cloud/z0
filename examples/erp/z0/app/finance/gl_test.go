// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package finance_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

// TestCase06CloseAndLock: the close of a period (the flow gl-close, on the period's close_from; started here by the owner, as a person may start
// a date flow by hand, the date path being case 5's) starts it, makes the fixed tasks and one revaluation for each currency the period has a
// rate of (an each). The period cannot be locked while a task is open (a row counts them); when the last task is done, the flow gl-lock locks it
// (an each over the open tasks is its count), and the module's SQL refuses every posting into it: 422 database_refused. A raw write neither
// moves an entry out of the locked period, deletes it, changes or deletes its lines (Z0F02), nor deletes the period (Z0F03).
func TestCase06CloseAndLock(t *testing.T) {
	t.Parallel()
	b := newBooks(t)
	p := b.Make(b.sam, "/fiscal_periods", `{"code":"`+year+`-11","starts_on":"`+year+`-11-01","ends_on":"`+year+`-11-30","close_from":"`+time.Now().Add(time.Hour).UTC().Format(time.RFC3339)+`"}`)
	for _, c := range []string{"EUR", "USD"} {
		b.Make(b.sam, "/fx_rates", `{"fiscal_period_id":"`+p+`","currency":"`+c+`","rate":"1.10000000"}`)
	}
	held := b.Make(b.sam, "/journal_entries", `{"posting_date":"`+year+`-11-10","memo":"in the period"}`)
	accounts := map[string]string{}
	for _, a := range b.Items(b.sam, "/accounts") {
		accounts[a["code"].(string)] = a["id"].(string)
	}
	pair := `{"operations":[{"resource":"journal_lines","op":"create","body":{"journal_entry_id":"` + held + `","account_id":"` + accounts["1100"] + `","debit":"100.00"}},` +
		`{"resource":"journal_lines","op":"create","body":{"journal_entry_id":"` + held + `","account_id":"` + accounts["4000"] + `","credit":"100.00"}}]}`
	if c, out, _ := b.Do(b.sam, "POST", "/batch", pair); c != 200 {
		t.Fatalf("the entry's balanced pair: %d %v", c, out)
	}
	b.ownerStarts("fiscal_period")
	run := b.Start(b.FlowID("gl-close"), p)
	if got := b.Ends(run); got != "done" {
		t.Fatalf("the close is %s: %v", got, b.Steps(run))
	}
	tasks := b.Items(b.sam, "/close_tasks?fiscal_period_id="+p)
	var names []string
	for _, x := range tasks {
		names = append(names, x["name"].(string))
	}
	slices.Sort(names)
	if want := []string{"accruals", "bank reconciliation", "fx revaluation EUR", "fx revaluation USD"}; !slices.Equal(names, want) || b.Get(b.sam, "/fiscal_periods/"+p)["status"] != "closing" {
		t.Fatalf("the tasks %v (want %v), the period %v", names, want, b.Get(b.sam, "/fiscal_periods/"+p)["status"])
	}
	_, _, h := b.Do(b.sam, "GET", "/fiscal_periods/"+p, "")
	if c, out, _ := b.Do(b.sam, "POST", "/fiscal_periods/"+p+"/lock", `{}`, "If-Match", h.Get("ETag")); c != 403 || out["row"] != "tasks-open" {
		t.Errorf("a lock with tasks open: %d %v", c, out)
	}
	lock := b.FlowID("gl-lock")
	for i, x := range tasks { // one after another, as people close them: two last tasks done at one instant race (README, "Findings")
		id := x["id"].(string)
		if c := b.Move(b.sam, "/close_tasks/"+id, "complete", ""); c != 200 {
			t.Fatalf("complete %v: %d", x["name"], c)
		}
		if run := b.RunOn(lock, id); b.Ends(run) != "done" {
			t.Fatalf("the run of gl-lock: %s", b.why(run))
		}
		if st := b.Get(b.sam, "/fiscal_periods/"+p)["status"]; (i == len(tasks)-1) != (st == "locked") {
			t.Fatalf("after %d of %d tasks the period is %v", i+1, len(tasks), st)
		}
	}
	if c, out := patch(b.World, b.sam, "/fiscal_periods/"+p, `{"starts_on":"1999-01-01","ends_on":"1999-01-31"}`); c != 422 || out["code"] != "database_refused" || out["detail"] != "a closing or locked period keeps its dates and its lock" {
		t.Errorf("a locked period's dates moved: %d %v", c, out)
	}
	if c, out, _ := b.Do(b.sam, "POST", "/journal_entries", `{"posting_date":"`+year+`-11-15","memo":"late"}`); c != 422 || out["code"] != "database_refused" || out["detail"] != "the period is locked" {
		t.Errorf("a posting into the locked period: %d %v", c, out)
	}
	if c, out, _ := b.Do(b.sam, "POST", "/close_tasks", `{"fiscal_period_id":"`+p+`","name":"late task"}`); c != 403 || out["row"] != "period-locked" {
		t.Errorf("a task on the locked period: %d %v", c, out)
	}
	b.Make(b.sam, "/journal_entries", `{"posting_date":"`+year+`-12-01","memo":"next period"}`)
	// every writer obeys, a raw one too: an entry is neither moved out of the locked period nor deleted, its lines are neither changed nor
	// deleted (Z0F02), and the period is not deleted (Z0F03)
	for q, code := range map[string]string{
		`UPDATE journal_entries SET posting_date = '` + year + `-12-02' WHERE id = '` + held + `'`:                    "Z0F02",
		`UPDATE journal_lines SET debit = debit * 100, credit = credit * 100 WHERE journal_entry_id = '` + held + `'`: "Z0F02",
		`DELETE FROM journal_lines WHERE journal_entry_id = '` + held + `'`:                                           "Z0F02",
		`DELETE FROM journal_entries WHERE id = '` + held + `'`:                                                       "Z0F02",
		`DELETE FROM fiscal_periods WHERE id = '` + p + `'`:                                                           "Z0F03",
	} {
		var pe *pgconn.PgError
		if _, err := b.Pool.Exec(context.Background(), q); !errors.As(err, &pe) || pe.Code != code {
			t.Errorf("%s: %v, want %s", q, err, code)
		}
	}
}

// TestJournalEntryBalances: the module's SQL holds the ledger for every writer. A line is one positive debit or credit; an entry's debits
// equal its credits at the commit (a /batch writes a balanced pair, one line alone is refused); no line is added to the entry an invoice's
// issue posted, balanced or not; an entry names no draft invoice (Z0F07), so staff cannot hold the invoice's one entry before its issue; and a
// document has one entry, so staff cannot post a second one for it.
func TestJournalEntryBalances(t *testing.T) {
	t.Parallel()
	b := newBooks(t)
	accounts := map[string]string{}
	for _, a := range b.Items(b.sam, "/accounts") {
		accounts[a["code"].(string)] = a["id"].(string)
	}
	line := func(entry, code, side string) string {
		return `{"journal_entry_id":"` + entry + `","account_id":"` + accounts[code] + `",` + side + `}`
	}
	pair := func(entry string) string {
		return `{"operations":[{"resource":"journal_lines","op":"create","body":` + line(entry, "1100", `"debit":"100.00"`) +
			`},{"resource":"journal_lines","op":"create","body":` + line(entry, "4000", `"credit":"100.00"`) + `}]}`
	}
	refused := func(what string, c int, out map[string]any, detail string) {
		t.Helper()
		if c != 422 || out["code"] != "database_refused" || out["detail"] != detail {
			t.Errorf("%s: %d %v", what, c, out)
		}
	}
	manual := b.Make(b.sam, "/journal_entries", `{"posting_date":"`+year+`-06-15","memo":"accrual"}`)
	if c, out, _ := b.Do(b.sam, "POST", "/batch", pair(manual)); c != 200 {
		t.Fatalf("a balanced pair: %d %v", c, out)
	}
	c, out, _ := b.Do(b.sam, "POST", "/journal_lines", line(manual, "1100", `"debit":"1000000.00"`))
	refused("one line alone", c, out, "the debits and credits of an entry differ")
	for _, side := range []string{`"debit":"5.00","credit":"5.00"`, `"debit":"-5.00"`, `"debit":"0.00"`} {
		c, out, _ = b.Do(b.sam, "POST", "/journal_lines", line(manual, "1100", side))
		refused("a line "+side, c, out, "a journal line is one positive debit or credit")
	}
	inv := b.invoice("", "1", "100.00")
	c, out, _ = b.Do(b.sam, "POST", "/journal_entries", `{"posting_date":"`+year+`-06-15","invoice_id":"`+inv+`"}`)
	refused("an entry naming a draft invoice (Z0F07)", c, out, "an entry posts an issued invoice, not a draft")
	if c, out := b.issue(inv, year+"-06-15"); c != 200 {
		t.Fatalf("the issue: %d %v", c, out)
	}
	posted := b.Items(b.sam, "/journal_entries?invoice_id="+inv)[0]["id"].(string)
	c, out, _ = b.Do(b.sam, "POST", "/batch", pair(posted))
	refused("a balanced pair on the invoice's entry", c, out, "an entry a document posted takes no new line")
	if c, out, _ := b.Do(b.sam, "POST", "/journal_entries", `{"posting_date":"`+year+`-06-16","invoice_id":"`+inv+`"}`); c != 409 {
		t.Errorf("a second entry of the invoice: %d %v", c, out)
	}
	if n := b.Count(`SELECT count(*) FROM journal_lines WHERE journal_entry_id = $1`, posted); n != 2 {
		t.Errorf("the invoice's entry has %d lines, want 2", n)
	}
}
