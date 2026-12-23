// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package finance_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/agentum-cloud/z0/examples/erp/erptest"
)

// TestCase06CloseAndLock: the close of a period (the flow gl-close, on the period's close_from; started here by the owner, as a person may start
// a date flow by hand, the date path being case 5's) starts it, makes the fixed tasks and one revaluation for each currency the period has a
// rate of (an each). The period cannot be locked while a task is open (a row counts them); when the last task is done, the flow gl-lock locks it
// (a list step of the open tasks: it locks when the first is NULL; two last tasks done at one instant, both runs end completed, the late lock refused by the row the step
// expects), and the module's SQL refuses every posting into it: 422 database_refused. A raw write neither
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
	if got := b.Ends(run); got != "completed" {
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
	if c, out, _ := b.Do(b.sam, "POST", "/fiscal_periods/"+p+"/lock", `{}`, "If-Match", h.Get("ETag")); !erptest.Refused(c, out, "tasks-open") {
		t.Errorf("a lock with tasks open: %d %v", c, out)
	}
	lock := b.FlowID("gl-lock")
	last := len(tasks) - 2
	for _, x := range tasks[:last] { // one after another, as people close them
		id := x["id"].(string)
		if c := b.Move(b.sam, "/close_tasks/"+id, "complete", ""); c != 200 {
			t.Fatalf("complete %v: %d", x["name"], c)
		}
		if run := b.RunOn(lock, id); b.Ends(run) != "completed" {
			t.Fatalf("the run of gl-lock: %s", b.why(run))
		}
		if st := b.Get(b.sam, "/fiscal_periods/"+p)["status"]; st != "closing" {
			t.Fatalf("with tasks open the period is %v", st)
		}
	}
	// the last two at one instant: both runs may count no open task, and the lock of the second is refused by the row not-closing, which the
	// step expects, so it ends completed too (FlowExpect.gl_lock_race_goes_on)
	var wg sync.WaitGroup
	codes := make([]int, 2)
	for i, x := range tasks[last:] {
		wg.Go(func() { codes[i] = b.Move(b.sam, "/close_tasks/"+x["id"].(string), "complete", "") })
	}
	wg.Wait()
	for i, x := range tasks[last:] {
		if codes[i] != 200 {
			t.Fatalf("complete %v: %d", x["name"], codes[i])
		}
		if run := b.RunOn(lock, x["id"].(string)); b.Ends(run) != "completed" {
			t.Fatalf("the run of gl-lock: %s", b.why(run))
		}
	}
	if st := b.Get(b.sam, "/fiscal_periods/"+p)["status"]; st != "locked" {
		t.Fatalf("after the last tasks the period is %v", st)
	}
	// a run on the locked period, as the late one of the race: refused before the send by not-closing, kept, done, and nothing changes
	b.ownerStarts("close_task")
	late := b.Start(lock, tasks[0]["id"].(string))
	if got := b.Ends(late); got != "completed" {
		t.Fatalf("a lock of the locked period: %s", b.why(late))
	}
	if st := b.Steps(late)["lock"]; st["status"] != "failed" || erptest.Code(st) != "not_allowed" || erptest.Row(st) != "not-closing" {
		t.Errorf("the late lock step: %v", st)
	}
	if c, out := patch(b.World, b.sam, "/fiscal_periods/"+p, `{"starts_on":"1999-01-01","ends_on":"1999-01-31"}`); c != 422 || out["code"] != "database_refused" || out["detail"] != "a closing or locked period keeps its dates and its lock" {
		t.Errorf("a locked period's dates moved: %d %v", c, out)
	}
	if c, out, _ := b.Do(b.sam, "POST", "/journal_entries", `{"posting_date":"`+year+`-11-15","memo":"late"}`); c != 422 || out["code"] != "database_refused" || out["detail"] != "the period is locked" {
		t.Errorf("a posting into the locked period: %d %v", c, out)
	}
	if c, out, _ := b.Do(b.sam, "POST", "/close_tasks", `{"fiscal_period_id":"`+p+`","name":"late task"}`); !erptest.Refused(c, out, "period-locked") {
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
// issue posted, balanced or not (the line's Hook); and no staff entry names an invoice (HookSet), so staff can neither hold a draft's one entry
// before its issue nor post a second one for an issued invoice.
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
	generated(t, "an entry naming a draft invoice", c, out)
	if c, out := b.issue(inv, year+"-06-15"); c != 200 {
		t.Fatalf("the issue: %d %v", c, out)
	}
	posted := b.Items(b.sam, "/journal_entries?invoice_id="+inv)[0]["id"].(string)
	c, out, _ = b.Do(b.sam, "POST", "/batch", pair(posted))
	hookRefused(t, "a balanced pair on the invoice's entry", c, out)
	c, out, _ = b.Do(b.sam, "POST", "/journal_entries", `{"posting_date":"`+year+`-06-16","invoice_id":"`+inv+`"}`)
	generated(t, "a second entry of the invoice", c, out)
	if n := b.Count(`SELECT count(*) FROM journal_lines WHERE journal_entry_id = $1`, posted); n != 2 {
		t.Errorf("the invoice's entry has %d lines, want 2", n)
	}
}

// generated fails the test unless the answer is the 400 of a body that names a HookSet field.
func generated(t *testing.T, what string, c int, out map[string]any) {
	t.Helper()
	if c != 400 || !strings.Contains(fmt.Sprint(out["errors"]), "generated") {
		t.Errorf("%s: %d %v, want 400 generated", what, c, out)
	}
}

// hookRefused fails the test unless the answer is the journal_line Hook's refusal of a client's line on a posted entry.
func hookRefused(t *testing.T, what string, c int, out map[string]any) {
	t.Helper()
	if c != 422 || out["code"] != "hook_refused" || out["detail"] != "an entry a document posted takes no line but its own" {
		t.Errorf("%s: %d %v, want 422 hook_refused", what, c, out)
	}
}

// mcpRun calls the tool run of /mcp as tok (a login's token is for the API and /mcp) and answers the status of the tool's answer and its text.
func (b *books) mcpRun(tok string, args map[string]any) (int, string) {
	b.T.Helper()
	body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": "run", "arguments": args}})
	req := httptest.NewRequest("POST", "/mcp", bytes.NewReader(body))
	req.Host = "localhost:8080"
	for k, v := range map[string]string{"Content-Type": "application/json", "Accept": "application/json, text/event-stream", "Mcp-Protocol-Version": "2025-03-26", "Authorization": "Bearer " + tok} {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	b.App.ServeHTTP(rec, req)
	out := rec.Body.String()
	if i := strings.Index(out, "data: "); i >= 0 {
		out = strings.SplitN(out[i+6:], "\n", 2)[0]
	}
	var r struct {
		Result struct{ Content []struct{ Text string } }
	}
	if json.Unmarshal([]byte(out), &r) != nil || len(r.Result.Content) == 0 {
		b.T.Fatalf("the MCP call: %d %s", rec.Code, out)
	}
	var env struct{ Status int }
	_ = json.Unmarshal([]byte(r.Result.Content[0].Text), &env)
	return env.Status, r.Result.Content[0].Text
}

// TestJournalDocumentIsTheModules (19.7): the document an entry posts (invoice_id, credit_note_id) is HookSet. A client's write that names it
// is 400 generated on a create, a PATCH (one that clears it too), a PUT, a /batch item and an MCP call, under rows that allow every write; the
// entry's Hook names the invoice of the issue, and the credit note of the create, its Writer posts for. So a /batch that issues two invoices
// gives each its own entry (the G1 L8 case: the SQL rule Z0F06 told the writes of one request apart by created_at, which every item of a
// /batch shares). A client's own write of a line of a posted entry (a create, a patch, a replace moving it out, a patch moving a line in, a
// delete, a restore) is refused whatever the rows say; a line of a manual entry is not.
func TestJournalDocumentIsTheModules(t *testing.T) {
	t.Parallel()
	b := newBooks(t)
	anyWrite := `{"key":"world-anyone-writes","when":{"field":"$request.action","in":["create","update","patch","delete","restore","get","list"]},"then":{"effect":"allow"}}`
	b.AddRows("journal_entry", anyWrite)
	b.AddRows("journal_line", anyWrite)
	first, second, draft := b.invoice("", "1", "10.00"), b.invoice("", "2", "15.00"), b.invoice("", "1", "5.00")
	issue := func(id string) string {
		return `{"resource":"invoices","op":"issue","id":"` + id + `","if_match":` + fmt.Sprint(b.Get(b.sam, "/invoices/"+id)["version"]) + `,"body":{"issued_on":"` + year + `-06-15"}}`
	}
	if c, out, _ := b.Do(b.sam, "POST", "/batch", `{"operations":[`+issue(first)+`,`+issue(second)+`]}`); c != 200 {
		t.Fatalf("one /batch issues two invoices: %d %v", c, out)
	}
	entry := map[string]string{}
	for inv, total := range map[string]string{first: "10.00", second: "30.00"} {
		es := b.Items(b.sam, "/journal_entries?invoice_id="+inv)
		if len(es) != 1 {
			t.Fatalf("the entries of invoice %s: %v", inv, es)
		}
		entry[inv] = es[0]["id"].(string)
		for _, l := range b.Items(b.sam, "/journal_lines?journal_entry_id="+entry[inv]) {
			if l["debit"] != nil && fmt.Sprint(l["debit"]) != total {
				t.Errorf("the entry of invoice %s debits %v, want %s", inv, l["debit"], total)
			}
		}
	}
	cn := b.Make(b.sam, "/credit_notes", `{"invoice_id":"`+first+`","issued_on":"`+year+`-06-20"}`)
	if es := b.Items(b.sam, "/journal_entries?credit_note_id="+cn); len(es) != 1 || es[0]["invoice_id"] != nil {
		t.Errorf("the entry of the credit note: %v", es)
	}

	// no client body names the document, whatever the rows say
	manual := b.Make(b.sam, "/journal_entries", `{"posting_date":"`+year+`-06-16","memo":"accrual"}`)
	c, out, _ := b.Do(b.sam, "POST", "/journal_entries", `{"posting_date":"`+year+`-06-16","invoice_id":"`+draft+`"}`)
	generated(t, "a create naming an invoice", c, out)
	c, out, _ = b.Do(b.sam, "POST", "/journal_entries", `{"posting_date":"`+year+`-06-16","credit_note_id":"`+cn+`"}`)
	generated(t, "a create naming a credit note", c, out)
	c, out = patch(b.World, b.sam, "/journal_entries/"+manual, `{"invoice_id":"`+draft+`"}`)
	generated(t, "a PATCH naming an invoice", c, out)
	c, out = patch(b.World, b.sam, "/journal_entries/"+entry[second], `{"invoice_id":null}`)
	generated(t, "a PATCH clearing the invoice of a posted entry", c, out)
	_, _, h := b.Do(b.sam, "GET", "/journal_entries/"+manual, "")
	c, out, _ = b.Do(b.sam, "PUT", "/journal_entries/"+manual, `{"posting_date":"`+year+`-06-16","credit_note_id":"`+cn+`"}`, "If-Match", h.Get("ETag"))
	generated(t, "a PUT naming a credit note", c, out)
	c, out, _ = b.Do(b.sam, "POST", "/batch", `{"operations":[{"resource":"journal_entries","op":"create","body":{"posting_date":"`+year+`-06-16","invoice_id":"`+draft+`"}}]}`)
	generated(t, "a /batch create naming an invoice", c, out)
	in := map[string]any{"posting_date": year + "-06-16", "invoice_id": draft}
	if c, text := b.mcpRun(b.sam, map[string]any{"href": "/journal_entries", "control": "create", "input": in}); c != 400 || !strings.Contains(text, "generated") {
		t.Errorf("an MCP create naming an invoice: %d %s, want 400 generated", c, text)
	}
	delete(in, "invoice_id")
	if c, text := b.mcpRun(b.sam, map[string]any{"href": "/journal_entries", "control": "create", "input": in}); c != 201 {
		t.Errorf("an MCP create of a manual entry: %d %s, want 201", c, text)
	}
	if got := b.Get(b.sam, "/journal_entries/"+entry[second])["invoice_id"]; got != second {
		t.Errorf("the posted entry names %v, want %s", got, second)
	}

	// a client's own line on a posted entry is refused whatever the rows say; one on a manual entry is not
	accounts := map[string]string{}
	for _, a := range b.Items(b.sam, "/accounts") {
		accounts[a["code"].(string)] = a["id"].(string)
	}
	pair := func(entry string) string {
		return `{"operations":[{"resource":"journal_lines","op":"create","body":{"journal_entry_id":"` + entry + `","account_id":"` + accounts["1100"] + `","debit":"1.00"}},` +
			`{"resource":"journal_lines","op":"create","body":{"journal_entry_id":"` + entry + `","account_id":"` + accounts["4000"] + `","credit":"1.00"}}]}`
	}
	c, out, _ = b.Do(b.sam, "POST", "/batch", pair(entry[first]))
	hookRefused(t, "a balanced pair on a posted entry", c, out)
	if c, out, _ := b.Do(b.sam, "POST", "/batch", pair(manual)); c != 200 {
		t.Fatalf("a balanced pair on a manual entry: %d %v", c, out)
	}
	line := "/journal_lines/" + b.Items(b.sam, "/journal_lines?journal_entry_id="+entry[first])[0]["id"].(string)
	c, out = patch(b.World, b.sam, line, `{"debit":"11.00"}`)
	hookRefused(t, "a PATCH of a posted line", c, out)
	_, _, h = b.Do(b.sam, "GET", line, "")
	c, out, _ = b.Do(b.sam, "PUT", line, `{"journal_entry_id":"`+manual+`","account_id":"`+accounts["1100"]+`","debit":"10.00"}`, "If-Match", h.Get("ETag"))
	hookRefused(t, "a PUT moving a posted line out", c, out)
	c, out, _ = b.Do(b.sam, "DELETE", line, "", "If-Match", h.Get("ETag"))
	hookRefused(t, "a delete of a posted line", c, out)
	own := "/journal_lines/" + b.Items(b.sam, "/journal_lines?journal_entry_id="+manual)[0]["id"].(string)
	c, out = patch(b.World, b.sam, own, `{"journal_entry_id":"`+entry[first]+`"}`)
	hookRefused(t, "a PATCH moving a manual line into a posted entry", c, out)
	if n := b.Count(`SELECT count(*) FROM journal_lines WHERE journal_entry_id = $1`, entry[first]); n != 2 {
		t.Errorf("the posted entry has %d lines, want 2", n)
	}

	// a restore too: both lines of a posted entry deleted by a raw write (the entry balances with none), the client's restore of both in one
	// /batch (which would balance) is refused by the Hook, not by the database
	gone := b.Items(b.sam, "/journal_lines?journal_entry_id="+entry[second])
	if _, err := b.Pool.Exec(context.Background(), `UPDATE journal_lines SET deleted_at = now() WHERE journal_entry_id = $1`, entry[second]); err != nil || len(gone) != 2 {
		t.Fatalf("the raw delete of the posted lines %v: %v", gone, err)
	}
	var ops []string
	for _, l := range gone {
		ops = append(ops, `{"resource":"journal_lines","op":"restore","id":"`+l["id"].(string)+`","if_match":`+fmt.Sprint(l["version"])+`}`)
	}
	c, out, _ = b.Do(b.sam, "POST", "/batch", `{"operations":[`+strings.Join(ops, ",")+`]}`)
	hookRefused(t, "a restore of the lines of a posted entry", c, out)
}

// TestPeriodLockWaitsForTheLock (Z0F02's FOR SHARE, of the entry's trigger and of the line's): a raw move of an entry into a period, and a
// raw change of a line of an entry in it, at READ COMMITTED, while the period's lock is written and not committed, wait for the lock and are
// refused once it commits. Without the FOR SHARE a write reads the period open and commits at once, so a locked period's books would change
// after its lock. No timing: the test sees each write either wait on a lock (pg_stat_activity) or end.
func TestPeriodLockWaitsForTheLock(t *testing.T) {
	t.Parallel()
	b := newBooks(t)
	ctx := context.Background()
	p := b.Make(b.sam, "/fiscal_periods", `{"code":"`+year+`-10","starts_on":"`+year+`-10-01","ends_on":"`+year+`-10-31","close_from":"`+time.Now().Add(time.Hour).UTC().Format(time.RFC3339)+`"}`)
	entry := b.Make(b.sam, "/journal_entries", `{"posting_date":"`+year+`-09-10","memo":"moved"}`)
	held := b.Make(b.sam, "/journal_entries", `{"posting_date":"`+year+`-10-10","memo":"held"}`)
	accounts := map[string]string{}
	for _, a := range b.Items(b.sam, "/accounts") {
		accounts[a["code"].(string)] = a["id"].(string)
	}
	pair := `{"operations":[{"resource":"journal_lines","op":"create","body":{"journal_entry_id":"` + held + `","account_id":"` + accounts["1100"] + `","debit":"100.00"}},` +
		`{"resource":"journal_lines","op":"create","body":{"journal_entry_id":"` + held + `","account_id":"` + accounts["4000"] + `","credit":"100.00"}}]}`
	if c, out, _ := b.Do(b.sam, "POST", "/batch", pair); c != 200 {
		t.Fatalf("the held entry's pair: %d %v", c, out)
	}
	lock, err := b.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lock.Rollback(ctx) }()
	if _, err := lock.Exec(ctx, `UPDATE fiscal_periods SET status = 'locked' WHERE id = $1`, p); err != nil {
		t.Fatalf("the lock: %v", err)
	}
	type write struct {
		pid  int
		done chan error
	}
	start := func(q, id string) write {
		conn, err := b.Pool.Acquire(ctx)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(conn.Release)
		w := write{done: make(chan error, 1)}
		if err := conn.QueryRow(ctx, `SELECT pg_backend_pid()`).Scan(&w.pid); err != nil {
			t.Fatal(err)
		}
		go func() {
			w.done <- pgx.BeginTxFunc(ctx, conn, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
				_, err := tx.Exec(ctx, q, id)
				return err
			})
		}()
		return w
	}
	writes := map[string]write{
		"the move of an entry into the period":       start(`UPDATE journal_entries SET posting_date = '`+year+`-10-15' WHERE id = $1`, entry),
		"the change of a line of the period's entry": start(`UPDATE journal_lines SET debit = debit * 100, credit = credit * 100 WHERE journal_entry_id = $1`, held),
	}
	for what, w := range writes {
		var err error
		ended := false
		b.Eventually(what+" waits for the lock, or ends", func() bool {
			select {
			case err = <-w.done:
				ended = true
				return true
			default:
			}
			return b.Count(`SELECT count(*) FROM pg_stat_activity WHERE pid = $1 AND wait_event_type = 'Lock'`, w.pid) == 1
		})
		if ended {
			t.Fatalf("%s did not wait for the period's lock: %v", what, err)
		}
	}
	if err := lock.Commit(ctx); err != nil {
		t.Fatalf("the lock's commit: %v", err)
	}
	for what, w := range writes {
		var pe *pgconn.PgError
		if err := <-w.done; !errors.As(err, &pe) || pe.Code != "Z0F02" {
			t.Errorf("%s after the lock committed: %v, want Z0F02", what, err)
		}
	}
}
