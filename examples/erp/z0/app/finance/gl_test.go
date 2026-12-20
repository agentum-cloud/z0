// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package finance_test

import (
	"slices"
	"testing"
	"time"
)

// TestCase06CloseAndLock: the close of a period (the flow gl-close, on the period's close_from; started here by the owner, as a person may start
// a date flow by hand, the date path being case 5's) starts it, makes the fixed tasks and one revaluation for each currency the period has a
// rate of (an each). The period cannot be locked while a task is open (a row counts them); when the last task is done, the flow gl-lock locks it
// (an each over the open tasks is its count), and the module's SQL refuses every posting into it: 422 database_refused.
func TestCase06CloseAndLock(t *testing.T) {
	t.Parallel()
	b := newBooks(t)
	p := b.Make(b.sam, "/fiscal_periods", `{"code":"`+year+`-11","starts_on":"`+year+`-11-01","ends_on":"`+year+`-11-30","close_from":"`+time.Now().Add(time.Hour).UTC().Format(time.RFC3339)+`"}`)
	for _, c := range []string{"EUR", "USD"} {
		b.Make(b.sam, "/fx_rates", `{"fiscal_period_id":"`+p+`","currency":"`+c+`","rate":"1.10000000"}`)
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
	if c, out, _ := b.Do(b.sam, "POST", "/journal_entries", `{"posting_date":"`+year+`-11-15","memo":"late"}`); c != 422 || out["code"] != "database_refused" || out["detail"] != "the period is locked" {
		t.Errorf("a posting into the locked period: %d %v", c, out)
	}
	b.Make(b.sam, "/journal_entries", `{"posting_date":"`+year+`-12-01","memo":"next period"}`)
}
