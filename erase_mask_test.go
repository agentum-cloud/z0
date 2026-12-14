// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	insApproval = `INSERT INTO approval_requests (id, version, created_at, updated_at, operation, resource, record_id, input, authors, expires_at, status)
		VALUES ($1, 1, now(), now(), 'delete', $2, $3, $4::jsonb, '[]', now() + interval '1 day', 'pending')`
	insRun = `INSERT INTO flow_runs (id, version, created_at, updated_at, input, record_id, one_per_record, status, try, planned, undoing)
		VALUES ($1, 1, now(), now(), $2::jsonb, $3, false, $4, 0, false, false)`
	maskedMembers = `{"amount": {"changed": true}}`
)

func execSQL(t *testing.T, pool *pgxpool.Pool, sql string, args ...any) {
	t.Helper()
	if _, err := pool.Exec(t.Context(), sql, args...); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
}

// inputIs says whether the input of row id of table (approval_requests or flow_runs) is the jsonb want.
func inputIs(t *testing.T, pool *pgxpool.Pool, table, id, want string) bool {
	t.Helper()
	var ok bool
	if err := pool.QueryRow(t.Context(), `SELECT input = $2::jsonb FROM `+table+` WHERE id = $1`, id, want).Scan(&ok); err != nil {
		t.Fatal(err)
	}
	return ok
}

// Law: Audit.erase_scrubs. D-Q2 (a), H1 of the G4 security review: an erase masks, in its own transaction, the input of the approval requests and
// the flow runs that name the record, WITHOUT contrib/audit: an approval request of the record (its resource and id), an approval request or a run
// whose member that the schema declares a reference to the resource (from_id, to_id) holds the id, a run of the record. A record_id of another
// record, and an id that is only the text of a member that is no reference, are left as they are.
func TestEraseMasksTheInputsThatNameItWithoutAudit(t *testing.T) {
	t.Parallel()
	_, ts, pool := retWorld(t, []Interface{Dept{}, Transfer{}}, nil)
	d := erased(t, ts.URL, "depts", `{"name":"gone"}`)
	const other = "00000000-0000-4000-8000-0000000000f0"
	ids := func(n string) string { return "00000000-0000-4000-8000-0000000000" + n }
	approvals := []struct{ id, resource, record, input, want string }{
		{ids("a1"), "dept", d, `{"name":"SECRET-1"}`, `{"name": {"changed": true}}`},
		{ids("a2"), "transfer", "", `{"from_id":"` + d + `","memo":"SECRET-2"}`, `{"from_id": {"changed": true}, "memo": {"changed": true}}`},
		{ids("a3"), "dept", other, `{"name":"SECRET-3"}`, `{"name":"SECRET-3"}`},
		{ids("a4"), "transfer", "", `{"memo":"` + d + `"}`, `{"memo":"` + d + `"}`}, // the id as the text of a member that is no reference
		{ids("a5"), "transfer", "", `{"from_id":"` + other + `"}`, `{"from_id":"` + other + `"}`},
	}
	for _, a := range approvals {
		var rec any
		if a.record != "" {
			rec = a.record
		}
		execSQL(t, pool, insApproval, a.id, a.resource, rec, a.input)
	}
	runs := []struct{ id, record, input, want string }{
		{ids("b1"), d, `{"amount":"SECRET-R1"}`, maskedMembers},
		{ids("b2"), other, `{"to_id":"` + d + `","amount":"SECRET-R2"}`, `{"to_id": {"changed": true}, "amount": {"changed": true}}`},
		{ids("b3"), other, `{"amount":"SECRET-R3","memo":"` + d + `"}`, `{"amount":"SECRET-R3","memo":"` + d + `"}`},
		{ids("b4"), other, `{"amount":"SECRET-R4"}`, `{"amount":"SECRET-R4"}`},
	}
	for _, r := range runs {
		execSQL(t, pool, insRun, r.id, r.input, r.record, "done")
	}
	if c, b := erase(t, ts.URL, "depts", d, `"2"`); c != 204 {
		t.Fatalf("erase: %d %s", c, b)
	}
	for _, a := range approvals {
		if !inputIs(t, pool, "approval_requests", a.id, a.want) {
			t.Errorf("approval request %s (%s): its input is not %s", a.id, a.input, a.want)
		}
	}
	for _, r := range runs {
		if !inputIs(t, pool, "flow_runs", r.id, r.want) {
			t.Errorf("flow run %s (%s): its input is not %s", r.id, r.input, r.want)
		}
	}
}

// Law: Reference.erase_preserves. L1 (probe A3) of the G4 security review: the in_use check asks the predicate the mask uses. A run that is going
// and whose input names the record (a member that is a reference to it) refuses the erase with 409 in_use, and nothing is masked; when the run has
// ended the erase goes and masks it.
func TestEraseIsRefusedWhileARunNamesTheRecordInItsInput(t *testing.T) {
	t.Parallel()
	_, ts, pool := retWorld(t, []Interface{Dept{}, Transfer{}}, nil)
	d := erased(t, ts.URL, "depts", `{"name":"gone"}`)
	run, input := "00000000-0000-4000-8000-0000000000c1", `{"to_id":"`+d+`","amount":"125.00"}`
	execSQL(t, pool, insRun, run, input, "00000000-0000-4000-8000-0000000000f0", "running")
	c, b := erase(t, ts.URL, "depts", d, `"2"`)
	if code, _ := problemOf(b); c != 409 || code != "in_use" {
		t.Fatalf("erase while a run names it: %d %s, want 409 in_use", c, b)
	}
	if !inputIs(t, pool, "flow_runs", run, input) || rowCount(t, pool, "depts", d) != 1 {
		t.Errorf("the refused erase changed the run or the record")
	}
	execSQL(t, pool, `UPDATE flow_runs SET status = 'done' WHERE id = $1`, run)
	if c, b := erase(t, ts.URL, "depts", d, `"2"`); c != 204 {
		t.Fatalf("erase after the run ended: %d %s", c, b)
	}
	if !inputIs(t, pool, "flow_runs", run, `{"to_id": {"changed": true}, "amount": {"changed": true}}`) {
		t.Errorf("the ended run was not masked")
	}
}

// slogBuf sets the default slog logger to one that writes to the returned buffer, until the test ends. A test that calls it does not run in parallel.
func slogBuf(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	return &buf
}

// agedGroup makes a live dept with three live transfers from it, deletes the transfers and the dept, and ages them all nine days.
func agedGroup(t *testing.T, pool *pgxpool.Pool, base, transfers string) (dept string, kids []string) {
	t.Helper()
	c, _, b := hdo(t, "POST", base+"/depts", `{"name":"a"}`)
	if c != 201 {
		t.Fatalf("dept: %d %s", c, b)
	}
	dept = idOf(t, b)
	for range 3 {
		var body string
		if transfers == "transfers" {
			body = `{"from_id":"` + dept + `","to_id":"` + dept + `"}`
		} else {
			body = `{"dept_id":"` + dept + `"}`
		}
		c, _, b = hdo(t, "POST", base+"/"+transfers, body)
		if c != 201 {
			t.Fatalf("%s: %d %s", transfers, c, b)
		}
		id := idOf(t, b)
		if c, _, b := hdo(t, "DELETE", base+"/"+transfers+"/"+id, "", "If-Match", `"1"`); c != 204 {
			t.Fatalf("delete %s: %d %s", transfers, c, b)
		}
		ageDeleted(t, pool, transfers, id, 9)
		kids = append(kids, id)
	}
	if c, _, b := hdo(t, "DELETE", base+"/depts/"+dept, "", "If-Match", `"1"`); c != 204 {
		t.Fatalf("delete dept: %d %s", c, b)
	}
	ageDeleted(t, pool, "depts", dept, 9)
	return dept, kids
}

// Law: Reference.due_closure_erasable. M4 of the G4 security review: z0.data.erase_set_max caps the set one round erases. A due record whose closure
// alone passes the cap is skipped, with a line at Error that names it, and the pass goes on to the record nobody names; the records that keep it
// (here three wardens the rows refuse to erase) stay with it.
//
//testhygiene:serial slog.SetDefault: it reads the process log
func TestTheEraseSetCapSkipsAClosureThatPassesIt(t *testing.T) {
	src := map[string]string{"z0.data.erase_set_max": "2", "z0.data.erase_after@dept": day1, "z0.data.erase_after@warden": day1}
	a, ts, pool := retWorld(t, []Interface{Dept{}, Warden{}}, src)
	log := slogBuf(t)
	big, kids := agedGroup(t, pool, ts.URL, "wardens")
	small := erased(t, ts.URL, "depts", `{"name":"alone"}`)
	ageDeleted(t, pool, "depts", small, 9)
	var out bytes.Buffer
	a.retain(t.Context(), &out)
	if rowCount(t, pool, "depts", small) != 0 {
		t.Errorf("the dept nobody names stayed behind a closure over the cap: %s", out.String())
	}
	if rowCount(t, pool, "depts", big) != 1 {
		t.Errorf("the dept whose closure passes the cap was erased")
	}
	for _, k := range kids {
		if rowCount(t, pool, "wardens", k) != 1 {
			t.Errorf("a warden the rows refuse to erase is gone")
		}
	}
	if s := log.String(); !strings.Contains(s, "level=ERROR") || !strings.Contains(s, big) || !strings.Contains(s, "z0.data.erase_set_max") {
		t.Errorf("no line at Error that names the dept and the setting:\n%s", s)
	}
}

// M4: a closure that is larger than the cap only because its referrers are due too is erased in rounds, the referrers first: no due record
// starves behind the cap.
func TestTheEraseSetCapLetsARoundsWorkErasePartOfTheGroup(t *testing.T) {
	t.Parallel()
	src := map[string]string{"z0.data.erase_set_max": "2", "z0.data.erase_after@dept": day1, "z0.data.erase_after@transfer": day1}
	a, ts, pool := retWorld(t, []Interface{Dept{}, Transfer{}}, src)
	big, kids := agedGroup(t, pool, ts.URL, "transfers")
	small := erased(t, ts.URL, "depts", `{"name":"alone"}`)
	ageDeleted(t, pool, "depts", small, 9)
	var out bytes.Buffer
	a.retain(t.Context(), &out)
	if n := rowCount(t, pool, "depts", small) + rowCount(t, pool, "depts", big) + rowCount(t, pool, "transfers", kids[0]) +
		rowCount(t, pool, "transfers", kids[1]) + rowCount(t, pool, "transfers", kids[2]); n != 0 {
		t.Errorf("%d records stayed after the rounds: %s", n, out.String())
	}
}

// M4: the mask and the in_use check search the input of two tables of core by a GIN jsonb_path_ops index each, and the record_id by a full index
// (the one of the Filter leaves the deleted rows out).
func TestTheInputTablesHaveTheIndexesTheEraseSearches(t *testing.T) {
	t.Parallel()
	_, _, pool := retWorld(t, []Interface{Dept{}}, nil)
	for table, want := range map[string][]string{
		"approval_requests": {"USING gin (input jsonb_path_ops)", "approval_requests_record_id_all_idx"},
		"flow_runs":         {"USING gin (input jsonb_path_ops)", "flow_runs_record_id_all_idx"},
	} {
		rows, err := pool.Query(t.Context(), `SELECT indexdef FROM pg_indexes WHERE tablename = $1`, table)
		if err != nil {
			t.Fatal(err)
		}
		var defs []string
		for rows.Next() {
			var d string
			if err := rows.Scan(&d); err != nil {
				t.Fatal(err)
			}
			defs = append(defs, d)
		}
		rows.Close()
		all := strings.Join(defs, "\n")
		for _, w := range want {
			if !strings.Contains(all, w) {
				t.Errorf("%s has no index with %q:\n%s", table, w, all)
			}
		}
	}
}
