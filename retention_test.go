// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/platform"
	"github.com/agentum-cloud/z0/internal/testdb"

	"github.com/jackc/pgx/v5/pgxpool"

	fl "github.com/agentum-cloud/z0/internal/flow"
	"github.com/agentum-cloud/z0/pgtest"
)

// ---- erase ----

// Shred is a resource whose rows let everything through except an erase by the actor ben: the rows judge an erase as they judge a delete.
type Shred struct{ Schema }

func (Shred) Fields() []Field { return []Field{String("note").MaxLen(20).Optional()} }

func init() {
	rowsOf[reflect.TypeOf(Shred{})] = `[{"key":"no-ben","when":{"all":[{"field":"$request.action","eq":"erase"},{"field":"$actor.id","eq":"ben"}]},"then":{"effect":"deny"}},` + allowRow + `]`
}

// erased makes a record by body, deletes it, and returns its id; its deleted version is 2.
func erased(t *testing.T, base, plural, body string) string {
	t.Helper()
	c, h, b := hdo(t, "POST", base+"/"+plural, body)
	if c != 201 {
		t.Fatalf("create in %s: %d %s", plural, c, b)
	}
	id := idOf(t, b)
	if c, _, b := hdo(t, "DELETE", base+"/"+plural+"/"+id, "", "If-Match", h.Get("ETag")); c != 204 {
		t.Fatalf("delete in %s: %d %s", plural, c, b)
	}
	return id
}

// erase asks to erase record id at version v.
func erase(t *testing.T, base, plural, id, v string) (int, string) {
	t.Helper()
	c, _, b := hdo(t, "POST", base+"/"+plural+"/"+id+"/erase", "", "If-Match", v)
	return c, b
}

// Law: Reference.erase_preserves
// An erase works on a deleted record: a live record is 404, a stale version is 412, a deleted one
// is 204 and is then in no list, even one that asks for the deleted; a second erase is 404.
func TestEraseNeedsADeletedRecord(t *testing.T) {
	t.Parallel()
	_, ts := postgresApp(t, []Interface{Dept{}}, asAnn)
	c, _, b := hdo(t, "POST", ts.URL+"/depts", `{"name":"a"}`)
	live := idOf(t, b)
	if c != 201 {
		t.Fatalf("create: %d %s", c, b)
	}
	if c, b := erase(t, ts.URL, "depts", live, `"1"`); c != 404 {
		t.Errorf("erase of a live record: %d %s, want 404", c, b)
	}
	id := erased(t, ts.URL, "depts", `{"name":"b"}`)
	if c, b := erase(t, ts.URL, "depts", id, `"1"`); c != 412 {
		t.Errorf("erase at a stale version: %d %s, want 412", c, b)
	}
	if c, _, b := hdo(t, "POST", ts.URL+"/depts/"+id+"/erase", ""); c != 428 {
		t.Errorf("erase with no If-Match: %d %s, want 428", c, b)
	}
	if c, b := erase(t, ts.URL, "depts", id, `"2"`); c != 204 || b != "" {
		t.Errorf("erase of a deleted record: %d %s, want 204", c, b)
	}
	if c, _, b := hdo(t, "GET", ts.URL+"/depts?include_deleted=true", ""); c != 200 || strings.Contains(b, id) || !strings.Contains(b, live) {
		t.Errorf("the list with the deleted after an erase: %d %s", c, b)
	}
	if c, b := erase(t, ts.URL, "depts", id, `"2"`); c != 404 {
		t.Errorf("a second erase: %d %s, want 404", c, b)
	}
	if c, _, b := hdo(t, "POST", ts.URL+"/depts/"+id+"/restore", "", "If-Match", `"2"`); c != 404 {
		t.Errorf("restore of an erased record: %d %s, want 404", c, b)
	}
}

// Law: Reference.erase_preserves
// The foreign key of every edge, 23503, answers 409 referenced. A record that any record names,
// a deleted one too, is not erased, and nothing is written by the refusal; it goes once the namers are gone.
func TestEraseOfAReferencedRecordIs409(t *testing.T) {
	t.Parallel()
	_, ts := postgresApp(t, []Interface{Dept{}, Transfer{}}, asAnn)
	dept := erased(t, ts.URL, "depts", `{"name":"d"}`)
	c, _, b := hdo(t, "POST", ts.URL+"/depts", `{"name":"g"}`)
	if c != 201 {
		t.Fatalf("create: %d %s", c, b)
	}
	named := idOf(t, b)
	c, _, b = hdo(t, "POST", ts.URL+"/transfers", `{"from_id":"`+named+`","to_id":"`+named+`"}`)
	if c != 201 {
		t.Fatalf("transfer: %d %s", c, b)
	}
	tr := idOf(t, b)
	if c, _, b := hdo(t, "DELETE", ts.URL+"/transfers/"+tr, "", "If-Match", `"1"`); c != 204 {
		t.Fatalf("delete transfer: %d %s", c, b)
	}
	if c, _, b := hdo(t, "DELETE", ts.URL+"/depts/"+named, "", "If-Match", `"1"`); c != 204 { // the namer is deleted: the delete goes (check B asks live records)
		t.Fatalf("delete dept: %d %s", c, b)
	}
	c, b2 := erase(t, ts.URL, "depts", named, `"2"`)
	if code, _ := problemOf(b2); c != 409 || code != "referenced" {
		t.Errorf("erase of a dept a deleted transfer names: %d %s, want 409 referenced", c, b2)
	}
	if c, b := erase(t, ts.URL, "transfers", tr, `"2"`); c != 204 {
		t.Fatalf("erase of the namer: %d %s", c, b)
	}
	if c, b := erase(t, ts.URL, "depts", named, `"2"`); c != 204 {
		t.Errorf("erase once the namer is gone: %d %s, want 204", c, b)
	}
	if c, b := erase(t, ts.URL, "depts", dept, `"2"`); c != 204 {
		t.Errorf("erase of a dept nobody names: %d %s, want 204", c, b)
	}
}

// In use: a flow run that is running, paused, incident or compensating and names the record refuses its erase with 409 in_use,
// whatever the rows say, and writes nothing; once the run is done the erase goes.
func TestEraseUnderALiveRunIs409InUse(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		var base, fid, vid string
		var gotLive, gotDone int
		var codeLive string
		engineApp(t, mk, []string{fl.HandlerName}, func(b string) { base = b; fid, vid = flowFixture(t, b, "keep") }, map[string]func(context.Context, http.Handler){
			fl.HandlerName: func(ctx context.Context, api http.Handler) {
				rec := erased(t, base, "wickets", `{"title":"w"}`)
				c, _, b := apiReq(ctx, api, "POST", "/flow_runs", `{"flow_id":"`+fid+`","flow_version_id":"`+vid+`","record_id":"`+rec+`","one_run_per_record":true,"trigger_key":"k"}`)
				if c != 201 {
					t.Errorf("run: %d %s", c, b)
					return
				}
				run := idOf(t, b)
				var b2 string
				gotLive, b2 = erase(t, base, "wickets", rec, `"2"`)
				codeLive, _ = problemOf(b2)
				_, h, _ := apiReq(ctx, api, "GET", "/flow_runs/"+run, "")
				if c, _, b := apiReq(ctx, api, "PATCH", "/flow_runs/"+run, `{"status":"`+fl.RunCompleted+`"}`, "If-Match", h.Get("ETag"), "Content-Type", "application/merge-patch+json"); c != 200 {
					t.Errorf("end the run: %d %s", c, b)
				}
				gotDone, _ = erase(t, base, "wickets", rec, `"2"`)
			},
		})
		if gotLive != 409 || codeLive != "in_use" || gotDone != 204 {
			t.Errorf("erase under a live run: %d %s, after it is done: %d; want 409 in_use, 204", gotLive, codeLive, gotDone)
		}
	})
}

// Law: Files.erase_releases. An erase frees the file of each File field, as a delete of the record never did: the file row stays for the
// sweep, with no owner and the time of the release.
func TestEraseReleasesItsFiles(t *testing.T) {
	t.Parallel()
	schemas := []Interface{Claim{}}
	u := pgDB(t, schemas, allowAllSeed(schemas)...)
	pool, err := pgxpool.New(t.Context(), u)
	if err != nil {
		t.Fatal(err)
	}
	after(t, pool.Close)
	a, err := New(schemas, append(allowAllSeed(schemas), WithPool(pool), asAnn)...)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(a)
	t.Cleanup(func() { ts.Close(); a.Close() })
	c, _, b := hdo(t, "POST", ts.URL+"/claims/receipt/upload", "\x89PNG\r\n\x1a\n", "Content-Type", "image/png")
	if c != 201 {
		t.Fatalf("upload: %d %s", c, b)
	}
	file := idOf(t, b)
	id := erased(t, ts.URL, "claims", `{"title":"t","receipt":"`+file+`"}`)
	owned := func() (owner, released bool) {
		if err := pool.QueryRow(t.Context(), `SELECT owner_resource IS NOT NULL, released_at IS NOT NULL FROM z0_files WHERE id = $1`, file).Scan(&owner, &released); err != nil {
			t.Fatal(err)
		}
		return owner, released
	}
	if o, r := owned(); !o || r {
		t.Fatalf("a deleted record keeps its file: owned %t, released %t", o, r)
	}
	if c, b := erase(t, ts.URL, "claims", id, `"2"`); c != 204 {
		t.Fatalf("erase: %d %s", c, b)
	}
	if o, r := owned(); o || !r {
		t.Errorf("after the erase the file is owned %t, released %t; want released", o, r)
	}
}

// The rows: an erase is judged by the rows of its resource (here a deny for the actor ben) and asks the scope `<plural>:erase`, and
// by that scope alone; a refused erase leaves the record there.
func TestEraseIsJudgedByRowsAndItsScope(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		f := newScoped(t, mk, []Interface{Shred{}})
		_, _, b := f.call("ann|shreds:create", "POST", "/shreds", `{}`)
		id := idOf(t, b)
		if c, _, b := f.call("ann|shreds:delete", "DELETE", "/shreds/"+id, "", "If-Match", `"1"`); c != 204 {
			t.Fatalf("delete: %d %s", c, b)
		}
		path := "/shreds/" + id + "/erase"
		c, h, b := f.call("ann|shreds:read shreds:delete shreds:restore", "POST", path, "", "If-Match", `"2"`)
		wantScope(t, "an erase without its scope", c, h, b, "shreds:erase")
		if c, _, b := f.call("ben|shreds:read shreds:erase", "POST", path, "", "If-Match", `"2"`); c != 403 {
			t.Errorf("an erase the rows deny: %d %s, want 403", c, b)
		} else if code, _ := problemOf(b); code == "insufficient_scope" {
			t.Errorf("the rows' refusal answers as a missing scope: %s", b)
		}
		if c, _, b := f.call("ann|shreds:erase", "POST", path, "", "If-Match", `"2"`); c != 204 {
			t.Errorf("an erase with its scope and no row against it: %d %s, want 204", c, b)
		}
	})
}

// holdsDeed is a deny row on the delete and the erase of a deed that no used approval request lifts (the approval policy of docs/policy.md).
const holdsDeed = `{"key":"deed-needs-approval","when":{"all":[{"field":"$request.action","in":["delete","erase"]},{"any":[{"field":"$request.approval_request","eq":null},{"field":"$input.votes","lt":1}]}]},"then":{"effect":"deny"}}`

// A resource whose delete is high impact has an erase that is too, from the same row source; a table that holds
// the delete by approval holds the erase the same way: refused uncited, passed with a voted request, which is then used.
func TestEraseIsAsHighImpactAsDelete(t *testing.T) {
	t.Parallel()
	f := feAppWith(t, apVerify, map[string]string{"deed": holdsDeed}, map[string]string{"deed": votesInput}, Deed{})
	d := f.make(apAlice, "/deeds", `{}`)
	// run does op ("delete" or "erase") on the deed as Bob, at version v, citing r ("" cites none)
	run := func(op, v, r string) (int, string) {
		method, path := "DELETE", "/deeds/"+d
		if op == "erase" {
			method, path = "POST", path+"/erase"
		}
		hdr := []string{"If-Match", `"` + v + `.z0"`}
		if r != "" {
			hdr = append(hdr, "Approval-Request", r)
		}
		return f.do(apBob, method, path, "", hdr...)
	}
	// ask makes Bob's request for op on the deed and has Alice vote for it
	ask := func(op string) string {
		r := f.make(apBob, "/approval_requests", `{"operation":"`+op+`_deed","record_id":"`+d+`","input":{},"expires_at":"`+inAnHour()+`"}`)
		if code, b := f.vote(apAlice, r); code != 201 {
			t.Fatalf("Alice's vote for the %s: %d %s", op, code, b)
		}
		return r
	}
	code, b := run("delete", "1", "")
	mustHave(t, "an uncited delete", code, b, 403, "deed-needs-approval")
	del := ask("delete")
	code, b = run("delete", "1", del)
	mustHave(t, "the delete citing its voted request", code, b, 204)

	code, b = run("erase", "2", "")
	mustHave(t, "an uncited erase", code, b, 403, "deed-needs-approval")
	if code, b = run("erase", "2", del); code != 409 {
		t.Errorf("an erase citing the used request of the delete: %d %s, want 409 approval_refused", code, b)
	}
	// the request names the deleted record (Needs StateDeleted), is voted, and lifts the hold of the erase, once
	er := ask("erase")
	code, b = run("erase", "2", er)
	mustHave(t, "the erase citing its voted request", code, b, 204)
	if s := f.status(er); s != "used" {
		t.Errorf("the request of the erase is %v after its run, want used", s)
	}
}

// holdsDeedRestore holds the restore of a deed as holdsDeed holds its delete and erase.
const holdsDeedRestore = `{"key":"deed-restore-needs-approval","when":{"all":[{"field":"$request.action","eq":"restore"},{"any":[{"field":"$request.approval_request","eq":null},{"field":"$input.votes","lt":1}]}]},"then":{"effect":"deny"}}`

// An approval request names a record in the state its operation needs, so a restore and an erase held by approval are
// lifted by a voted request of a deleted record. The requester's rows judge the deleted record as their own call would (unknown_reference
// where they do not let them read it), and the version of the deleted record binds the citation (the snapshot law, whatever the state).
func TestApprovalNamesADeletedRecord(t *testing.T) {
	t.Parallel()
	f := feAppWith(t, apVerify, map[string]string{"deed": holdsDeed + "," + holdsDeedRestore + "," + daveReadsNone}, map[string]string{"deed": votesInput}, Deed{})
	// voted is Bob's request for op on the deed id, which Alice approved
	voted := func(op, id string) string {
		r := f.make(apBob, "/approval_requests", `{"operation":"`+op+`_deed","record_id":"`+id+`","input":{},"expires_at":"`+inAnHour()+`"}`)
		if code, b := f.vote(apAlice, r); code != 201 {
			t.Fatalf("Alice's vote for the %s: %d %s", op, code, b)
		}
		return r
	}
	// step does op ("delete", "restore" or "erase") on the deed id at version v, citing r, as Bob
	step := func(op, id, v, r string) (int, string) {
		method, path := "POST", "/deeds/"+id+"/"+op
		if op == "delete" {
			method, path = "DELETE", "/deeds/"+id
		}
		return f.do(apBob, method, path, "", "If-Match", `"`+v+`.z0"`, "Approval-Request", r)
	}
	deleted := func() string { // a deed made and deleted (version 2), the delete passed by its voted request
		id := f.make(apAlice, "/deeds", `{}`)
		if code, b := step("delete", id, "1", voted("delete", id)); code != 204 {
			t.Fatalf("delete: %d %s", code, b)
		}
		return id
	}

	// a restore: held by its row, lifted by a voted request that names the deleted record, which is then used
	d := deleted()
	code, b := f.do(apBob, "POST", "/deeds/"+d+"/restore", "", "If-Match", `"2.z0"`)
	mustHave(t, "an uncited restore", code, b, 403, "deed-restore-needs-approval")
	r := voted("restore", d)
	code, b = step("restore", d, "2", r)
	mustHave(t, "the restore citing its voted request", code, b, 200)
	if s := f.status(r); s != "used" {
		t.Errorf("the request of the restore is %v after its run, want used", s)
	}
	if v := f.get(apAlice, "/deeds/"+d)["version"]; v != float64(3) {
		t.Errorf("the restored deed is at version %v, want 3", v)
	}

	// a deleted record the requester cannot read is answered as one that is not there
	e := deleted()
	body := func(id string) string {
		return `{"operation":"erase_deed","record_id":"` + id + `","input":{},"expires_at":"` + inAnHour() + `"}`
	}
	code, unread := f.do(apDave, "POST", "/approval_requests", body(e))
	_, gone := f.do(apDave, "POST", "/approval_requests", body("0b1c2d3e-4f50-4a61-8b72-93a4b5c6d7e8"))
	if code != 422 || !strings.Contains(unread, "unknown_reference") || !strings.Contains(gone, "unknown_reference") {
		t.Errorf("a deleted deed Dave cannot read: %d %s; a missing one: %s: want the same answer", code, unread, gone)
	}

	// A restore and an erase have nothing to act on in a LIVE record: a request for either is unknown_reference, as for a missing one
	live := f.make(apAlice, "/deeds", `{}`)
	for _, op := range []string{"restore", "erase"} {
		c, b := f.do(apBob, "POST", "/approval_requests", `{"operation":"`+op+`_deed","record_id":"`+live+`","input":{},"expires_at":"`+inAnHour()+`"}`)
		if c != 422 || !strings.Contains(b, "unknown_reference") {
			t.Errorf("a request to %s a live deed: %d %s, want 422 unknown_reference", op, c, b)
		}
	}

	// a request for the erase, then a restore and a delete again: the version of the deleted record moved, so the citation is refused and stays open
	stale := voted("erase", e)
	if code, b := step("restore", e, "2", voted("restore", e)); code != 200 {
		t.Fatalf("restore: %d %s", code, b)
	}
	if code, b := step("delete", e, "3", voted("delete", e)); code != 204 {
		t.Fatalf("delete again: %d %s", code, b)
	}
	code, b = step("erase", e, "4", stale)
	mustHave(t, "an erase citing a request of version 2", code, b, 409, "approval_refused")
	if s := f.status(stale); s != "open" {
		t.Errorf("the refused request is %v, want open", s)
	}
}

// The catalogue has the erase row on every stored resource, an Immutable one too: the same path, scope, If-Match and Idempotency-Key, and its
// two 409 codes; Scopes lists its scope.
func TestEraseRowInTheCatalogue(t *testing.T) {
	t.Parallel()
	schemas := []Interface{Frozen{}, Purchase{}}
	ops, err := Operations(schemas)
	if err != nil {
		t.Fatal(err)
	}
	for res, plural := range map[string]string{"frozen": "frozens", "purchase": "purchases"} {
		i := slices.IndexFunc(ops, func(o Operation) bool { return o.Resource == res && o.Name == "erase" })
		if i < 0 {
			t.Errorf("%s has no erase row", res)
			continue
		}
		o := ops[i]
		if o.Method != "POST" || o.Path != "/"+plural+"/{id}/erase" || o.Scope != plural+":erase" || o.Op != OpErase || !o.IfMatch || !o.Idempotent || o.Effect != "write" {
			t.Errorf("the erase row of %s: %+v", res, o)
		}
		for _, code := range []string{"in_use", "not_found", "invalid_header"} {
			if !slices.Contains(o.Errors, code) {
				t.Errorf("the erase row of %s lacks the error %s: %v", res, code, o.Errors)
			}
		}
	}
	names, err := Scopes(schemas)
	if err != nil || !slices.Contains(names, "frozens:erase") || !slices.Contains(names, "purchases:erase") {
		t.Errorf("Scopes lacks the erase scopes: %v %v", names, err)
	}
	b, _ := json.Marshal(ops)
	if !strings.Contains(string(b), `"erase_frozen"`) {
		t.Errorf("the operations lack erase_frozen")
	}
}

// ---- erase_mask ----

const (
	insApproval = `INSERT INTO approval_requests (id, version, created_at, updated_at, operation, resource, record_id, input, authors, expires_at, status)
		VALUES ($1, 1, now(), now(), 'delete', $2, $3, $4::jsonb, '[]', now() + interval '1 day', 'pending')`
	insVote = `INSERT INTO approvals (id, version, created_at, updated_at, approval_request_id, verdict, reason, by_author)
		VALUES (gen_random_uuid(), 1, now(), now(), $1, 'approve', 'REASON', false)`
	insRun = `INSERT INTO flow_runs (id, version, created_at, updated_at, input, record_id, one_run_per_record, status, try, planned, compensation_started)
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

// Law: Audit.erase_scrubs
// An erase masks, in its own transaction, the input of the approval requests and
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
		execSQL(t, pool, `UPDATE approval_requests SET reason = 'REASON' WHERE id = $1`, a.id)
		execSQL(t, pool, insVote, a.id)
	}
	runs := []struct{ id, record, input, want string }{
		{ids("b1"), d, `{"amount":"SECRET-R1"}`, maskedMembers},
		{ids("b2"), other, `{"to_id":"` + d + `","amount":"SECRET-R2"}`, `{"to_id": {"changed": true}, "amount": {"changed": true}}`},
		{ids("b3"), other, `{"amount":"SECRET-R3","memo":"` + d + `"}`, `{"amount":"SECRET-R3","memo":"` + d + `"}`},
		{ids("b4"), other, `{"amount":"SECRET-R4"}`, `{"amount":"SECRET-R4"}`},
	}
	for _, r := range runs {
		execSQL(t, pool, insRun, r.id, r.input, r.record, "completed")
	}
	if c, b := erase(t, ts.URL, "depts", d, `"2"`); c != 204 {
		t.Fatalf("erase: %d %s", c, b)
	}
	for _, a := range approvals {
		if !inputIs(t, pool, "approval_requests", a.id, a.want) {
			t.Errorf("approval request %s (%s): its input is not %s", a.id, a.input, a.want)
		}
		for _, sql := range []string{`SELECT reason FROM approval_requests WHERE id = $1`, `SELECT reason FROM approvals WHERE approval_request_id = $1`} {
			var reason *string
			if err := pool.QueryRow(t.Context(), sql, a.id).Scan(&reason); err != nil || (reason == nil) != (a.input != a.want) {
				t.Errorf("%s of %s: %v (%v), want it gone with the input and only then", sql, a.id, reason, err)
			}
		}
	}
	for _, r := range runs {
		if !inputIs(t, pool, "flow_runs", r.id, r.want) {
			t.Errorf("flow run %s (%s): its input is not %s", r.id, r.input, r.want)
		}
	}
}

// Law: Reference.erase_preserves
// The in_use check asks the predicate the mask uses. A run that is going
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
	execSQL(t, pool, `UPDATE flow_runs SET status = 'completed' WHERE id = $1`, run)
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

// Law: Reference.due_closure_erasable
// z0.data.erase_set_max caps the set one round erases. A due record whose closure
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

// A closure that is larger than the cap only because its referrers are due too is erased in rounds, the referrers first: no due record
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

// The mask and the in_use check search the input of two tables of core by a GIN jsonb_path_ops index each, and the record_id by a full index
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

// ---- retention ----

// Knob is the resource of the overrides of these tests, whose Hook asks CheckSetting as contrib/settings does.
type Knob struct{ Schema }

func (Knob) Fields() []Field {
	return []Field{String("key").MaxLen(100).Unique(), String("value").MaxLen(100), Enum("status").Values("active", "off").Default("active")}
}

func (Knob) Hook() Hook {
	return func(ctx context.Context, req Request, rec map[string]any) error {
		key, _ := rec["key"].(string)
		switch req.Op {
		case OpDelete:
			return CheckSetting(ctx, key, nil)
		case OpCreate, OpUpdate, OpPatch:
			value, _ := rec["value"].(string)
			return CheckSetting(ctx, key, json.RawMessage(value))
		}
		return nil
	}
}

// Retcase is a resource whose table admits ann only: no row admits the handler of the retention pass.
type Retcase struct{ Schema }

func (Retcase) Fields() []Field { return []Field{String("note").MaxLen(20).Optional()} }

// TwinA and TwinB name each other (optional edges): a cycle across two resources.
type TwinA struct{ Schema }

func (TwinA) Fields() []Field { return nil }
func (TwinA) Edges() []Edge   { return []Edge{To("twin", TwinB{}).Optional()} }

type TwinB struct{ Schema }

func (TwinB) Fields() []Field { return nil }
func (TwinB) Edges() []Edge   { return []Edge{To("twin", TwinA{}).Optional()} }

// Warden names a dept and refuses its own erase: a member the rows keep.
type Warden struct{ Schema }

func (Warden) Fields() []Field { return nil }
func (Warden) Edges() []Edge   { return []Edge{To("dept", Dept{})} }

// Trail is an Immutable resource only its plugin's handler writes, deletes or erases, as contrib/audit's Audit is.
type Trail struct{ Schema }

func (Trail) Fields() []Field { return []Field{String("note").MaxLen(20).Optional()} }
func (Trail) Immutable() bool { return true }

func init() {
	for _, s := range []Interface{Knob{}, TwinA{}, TwinB{}, Trail{}} {
		rowsOf[reflect.TypeOf(s)] = "[" + allowRow + "]"
	}
	rowsOf[reflect.TypeOf(Retcase{})] = `[{"key":"ann","when":{"field":"$actor.id","eq":"ann"},"then":{"effect":"allow"}}]`
	rowsOf[reflect.TypeOf(Warden{})] = `[{"key":"no-erase","when":{"field":"$request.action","eq":"erase"},"then":{"effect":"deny"}},` + allowRow + `]`
}

const (
	day1   = "86400000"  // milliseconds, as a duration is stored
	days3  = "259200000" // 3 days
	days5  = "432000000"
	days8  = "691200000"
	days9  = "777600000"
	days10 = "864000000"
	days20 = "1728000000"
)

// retWorld is an app over schemas, its windows read from src (a source of stored values), and the pool to age rows with.
func retWorld(t *testing.T, schemas []Interface, src map[string]string, more ...Option) (*App, *httptest.Server, *pgxpool.Pool) {
	t.Helper()
	u := pgDB(t, schemas, allowAllSeed(schemas)...)
	pool, err := pgxpool.New(t.Context(), u)
	if err != nil {
		t.Fatal(err)
	}
	after(t, pool.Close)
	a, err := New(schemas, append(append(allowAllSeed(schemas), withTuning(tuneOf(t)), WithPool(pool), asAnn, withSource(src)), more...)...)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(a)
	t.Cleanup(func() { ts.Close(); a.Close() })
	return a, ts, pool
}

// ageDeleted says the record of table was deleted days days ago.
func ageDeleted(t *testing.T, pool *pgxpool.Pool, table, id string, days int) {
	t.Helper()
	if _, err := pool.Exec(t.Context(), `UPDATE `+table+` SET deleted_at = now() - $2 * interval '1 day' WHERE id = $1`, id, days); err != nil {
		t.Fatal(err)
	}
}

func rowCount(t *testing.T, pool *pgxpool.Pool, table, id string) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM `+table+` WHERE id = $1`, id).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// Law: Reference.due_referrers_due
// A retention setting is read only for a stored resource of the app (the bare key and an unknown
// resource are 422), and keep_for is refused for a resource an edge names (a deleted one could stay named for ever).
func TestRetentionSettingsNeedAResource(t *testing.T) {
	t.Parallel()
	_, ts := postgresApp(t, []Interface{Dept{}, Transfer{}, Knob{}}, plugSettings(sMax), plugSettingsResource("knobs"))
	set := func(key string) int {
		c, _, b := hdo(t, "POST", ts.URL+"/knobs", `{"key":"`+key+`","value":"`+day1+`"}`)
		if c == 422 && !strings.Contains(b, "key") {
			t.Errorf("%s: a 422 that does not name the key: %s", key, b)
		}
		return c
	}
	for key, want := range map[string]int{
		"z0.data.erase_after":          422, // the bare key
		"z0.data.keep_for":             422,
		"z0.data.erase_after@nowhere":  422, // no such resource
		"z0.data.keep_for@dept":        422, // a transfer and a dept name a dept
		"z0.data.keep_for@transfer":    201, // nothing names a transfer
		"z0.data.erase_after@transfer": 201,
	} {
		if c := set(key); c != want {
			t.Errorf("%s: %d, want %d", key, c, want)
		}
	}
}

// Law: Reference.due_referrers_due
// Along an edge a referrer's window is no longer than its target's, whichever is written, and a
// reset (a delete of the row) is held to the same rule; two writes that each hold alone and cross are not both kept.
func TestEraseWindowsFollowTheEdges(t *testing.T) {
	t.Parallel()
	_, ts := postgresApp(t, []Interface{Dept{}, Transfer{}, Knob{}}, plugSettings(sMax), plugSettingsResource("knobs"))
	rows := map[string]string{} // the id of the row of each key
	put := func(key, value string) int {
		c, h, b := hdo(t, "POST", ts.URL+"/knobs", `{"key":"`+key+`","value":"`+value+`"}`)
		if c == 201 {
			rows[key] = idOf(t, b)
			rows[key+"#etag"] = h.Get("ETag")
		}
		return c
	}
	patch := func(key, value string) int {
		c, _, _ := hdo(t, "PATCH", ts.URL+"/knobs/"+rows[key], `{"value":"`+value+`"}`, "If-Match", rows[key+"#etag"], "Content-Type", "application/merge-patch+json")
		return c
	}
	const dept, transfer = "z0.data.erase_after@dept", "z0.data.erase_after@transfer"
	if c := put(dept, days10); c != 422 { // a referrer that is never erased names a target that is
		t.Errorf("dept 10 d while transfer is never: %d, want 422", c)
	}
	for _, key := range []string{transfer, dept} {
		if c := put(key, map[string]string{transfer: days8, dept: days10}[key]); c != 201 {
			t.Fatalf("%s: %d, want 201", key, c)
		}
	}
	if c := patch(transfer, days20); c != 422 { // longer than dept's 10 d
		t.Errorf("transfer 20 d under a dept of 10 d: %d, want 422", c)
	}
	if c := patch(dept, days5); c != 422 { // shorter than transfer's 8 d
		t.Errorf("dept 5 d under a transfer of 8 d: %d, want 422", c)
	}
	if c, _, _ := hdo(t, "DELETE", ts.URL+"/knobs/"+rows[transfer], "", "If-Match", rows[transfer+"#etag"]); c != 422 { // transfer would be never, dept is 10 d
		t.Errorf("reset of transfer while dept is finite: %d, want 422", c)
	}
	var wg sync.WaitGroup
	codes := make([]int, 2)
	for i, f := range []func() int{func() int { return patch(transfer, days9) }, func() int { return patch(dept, days8) }} {
		wg.Add(1)
		go func() { defer wg.Done(); codes[i] = f() }()
	}
	wg.Wait()
	if codes[0] == 200 && codes[1] == 200 {
		t.Errorf("transfer 9 d and dept 8 d both kept: %v", codes)
	}
}

// On a cycle of resources (TwinA and TwinB name each other) a window of never is no order: the windows are set one by one or in one /batch,
// and the second must equal the first (the Lean Mono allows equal windows); an unequal one is 422 either way.
func TestEraseWindowsOfACycleAreSetEqual(t *testing.T) {
	t.Parallel()
	_, ts := postgresApp(t, []Interface{TwinA{}, TwinB{}, Knob{}}, plugSettings(sMax), plugSettingsResource("knobs"))
	post := func(key, value string) int {
		c, _, _ := hdo(t, "POST", ts.URL+"/knobs", `{"key":"`+key+`","value":"`+value+`"}`)
		return c
	}
	const a, b = "z0.data.erase_after@twina", "z0.data.erase_after@twinb"
	if c := post(a, days5); c != 201 {
		t.Fatalf("the first window of the cycle: %d, want 201", c)
	}
	if c := post(b, days8); c != 422 {
		t.Errorf("a second window that differs: %d, want 422", c)
	}
	if c := post(b, days5); c != 201 {
		t.Errorf("a second window that equals the first: %d, want 201", c)
	}
	_, ts2 := postgresApp(t, []Interface{TwinA{}, TwinB{}, Knob{}}, plugSettings(sMax), plugSettingsResource("knobs"))
	op := func(key, value string) string {
		return `{"resource":"knobs","op":"create","body":{"key":"` + key + `","value":"` + value + `"}}`
	}
	if c, _, body := hdo(t, "POST", ts2.URL+"/batch", `{"operations":[`+op(a, days9)+`,`+op(b, days9)+`]}`); c != 200 {
		t.Errorf("both windows of the cycle in one /batch: %d %s, want 200", c, body)
	}
}

// Law: Reference.due_closure_erasable
// The pass erases a deleted record past its window and past the floor of 8 days: 9 d with a
// window of 1 d goes, 7 d stays (the floor), 9 d with a window of 30 d or none stays.
func TestThePassErasesPastWindowAndFloor(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		src          map[string]string
		gone9, gone7 bool
	}{
		"1 day":  {map[string]string{"z0.data.erase_after@order": day1}, true, false},
		"never":  {nil, false, false},
		"20 day": {map[string]string{"z0.data.erase_after@order": days20}, false, false},
	} {
		t.Run(name, func(t *testing.T) {
			a, ts, pool := retWorld(t, []Interface{Order{}}, tc.src)
			o9 := erased(t, ts.URL, "orders", `{"number":"a"}`)
			o7 := erased(t, ts.URL, "orders", `{"number":"b"}`)
			ageDeleted(t, pool, "orders", o9, 9)
			ageDeleted(t, pool, "orders", o7, 7)
			var log bytes.Buffer
			a.retain(t.Context(), &log)
			if got := rowCount(t, pool, "orders", o9) == 0; got != tc.gone9 {
				t.Errorf("9 days deleted: gone %t, want %t (%s)", got, tc.gone9, log.String())
			}
			if got := rowCount(t, pool, "orders", o7) == 0; got != tc.gone7 {
				t.Errorf("7 days deleted: gone %t, want %t", got, tc.gone7)
			}
		})
	}
}

// Law: Tokens.erase_one_clock
// The pass reads the clock ONCE, from the database (the stamps of deleted_at are the database's now()), never the host's. The database's
// clock here lags the host's by 3 days (the schema lag shadows now() on the app's pool, as the identity tests do): a record deleted 9 days ago by the
// host's clock is 6 by the database's, below the floor of 8 days, and stays; one deleted 12 days ago is 9 and goes. The host's clock would erase both.
func TestThePassReadsTheDatabasesClock(t *testing.T) {
	t.Parallel()
	pgtest.Own(t) // the test adds a schema to the database
	schemas := []Interface{Order{}}
	u := pgDB(t, schemas, allowAllSeed(schemas)...)
	pool, err := pgxpool.New(t.Context(), u) // the true clock: it ages the rows
	if err != nil {
		t.Fatal(err)
	}
	after(t, pool.Close)
	if _, err := pool.Exec(t.Context(), `CREATE SCHEMA lag;
		CREATE FUNCTION lag.now() RETURNS timestamptz LANGUAGE sql STABLE AS $$ SELECT pg_catalog.now() - interval '3 days' $$;
		CREATE FUNCTION lag.clock_timestamp() RETURNS timestamptz LANGUAGE sql VOLATILE AS $$ SELECT pg_catalog.clock_timestamp() - interval '3 days' $$`); err != nil {
		t.Fatal(err)
	}
	cfg := pool.Config()
	cfg.ConnConfig.RuntimeParams["search_path"] = `"$user", public, lag, pg_catalog`
	lagged, err := pgxpool.NewWithConfig(t.Context(), cfg) // the app's: its now() lags
	if err != nil {
		t.Fatal(err)
	}
	after(t, lagged.Close)
	a, err := New(schemas, append(allowAllSeed(schemas), withTuning(tuneOf(t)), WithPool(lagged), asAnn, withSource(map[string]string{"z0.data.erase_after@order": day1}))...)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(a)
	t.Cleanup(func() { ts.Close(); a.Close() })
	o9 := erased(t, ts.URL, "orders", `{"number":"a"}`)
	o12 := erased(t, ts.URL, "orders", `{"number":"b"}`)
	ageDeleted(t, pool, "orders", o9, 9)
	ageDeleted(t, pool, "orders", o12, 12)
	var log bytes.Buffer
	a.retain(t.Context(), &log)
	if rowCount(t, pool, "orders", o9) != 1 {
		t.Errorf("a record 9 days deleted by the host's clock, 6 by the database's, was erased (%s)", log.String())
	}
	if rowCount(t, pool, "orders", o12) != 0 {
		t.Errorf("a record 12 days deleted by the host's clock, 9 by the database's, stays (%s)", log.String())
	}
}

// A pass whose read of the database's clock fails erases nothing: with the context cancelled it says nothing (the app is stopping), with the
// context live (the pool closed) it says one line about the database's clock.
func TestAPassWithNoClockErasesNothing(t *testing.T) {
	t.Parallel()
	a, ts, pool := retWorld(t, []Interface{Order{}}, map[string]string{"z0.data.erase_after@order": day1})
	id := erased(t, ts.URL, "orders", `{"number":"a"}`)
	ageDeleted(t, pool, "orders", id, 9) // due
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	var log bytes.Buffer
	a.retain(cancelled, &log)
	if log.Len() != 0 || rowCount(t, pool, "orders", id) != 1 {
		t.Errorf("a cancelled pass: %q, the row left %d; want no line and the row", log.String(), rowCount(t, pool, "orders", id))
	}
	other, err := pgxpool.NewWithConfig(t.Context(), pool.Config()) // counts the rows once the app's pool is closed
	if err != nil {
		t.Fatal(err)
	}
	after(t, other.Close)
	pool.Close()
	a.retain(t.Context(), &log)
	if n := strings.Count(log.String(), "\n"); n != 1 || !strings.Contains(log.String(), "the database's clock") {
		t.Errorf("a pass with the pool closed said %d lines: %q, want one about the database's clock", n, log.String())
	}
	if rowCount(t, other, "orders", id) != 1 {
		t.Error("a pass with no clock erased the due row")
	}
}

// The pass is judged by the rows as any request is: a table that admits no handler z0_retention erases nothing, and the pass says
// so in one line.
func TestThePassIsJudgedByRows(t *testing.T) {
	t.Parallel()
	a, ts, pool := retWorld(t, []Interface{Retcase{}}, map[string]string{"z0.data.erase_after@retcase": day1})
	id := erased(t, ts.URL, "retcases", `{"note":"x"}`)
	ageDeleted(t, pool, "retcases", id, 9)
	var log bytes.Buffer
	a.retain(t.Context(), &log)
	if rowCount(t, pool, "retcases", id) != 1 {
		t.Errorf("a record was erased though no row admits the pass")
	}
	if n := strings.Count(log.String(), "\n"); n != 1 || !strings.Contains(log.String(), "z0_retention") {
		t.Errorf("the pass said %d lines: %q, want one that names the handler", n, log.String())
	}
}

// Law: Reference.due_closure_erasable
// A cycle across two resources is erased by ONE set (its two deletes in one statement: two
// separate deletes would fail on the first foreign key).
func TestACycleAcrossTwoResourcesIsErasedAsOneSet(t *testing.T) {
	t.Parallel()
	a, ts, pool := retWorld(t, []Interface{TwinA{}, TwinB{}}, map[string]string{"z0.data.erase_after@twina": day1, "z0.data.erase_after@twinb": day1})
	_, _, b := hdo(t, "POST", ts.URL+"/twinas", `{}`)
	x := idOf(t, b)
	_, _, b = hdo(t, "POST", ts.URL+"/twinbs", `{"twin_id":"`+x+`"}`)
	y := idOf(t, b)
	for _, s := range []string{
		`UPDATE twinas SET twin_id = '` + y + `', deleted_at = now() - interval '9 days' WHERE id = '` + x + `'`,
		`UPDATE twinbs SET deleted_at = now() - interval '9 days' WHERE id = '` + y + `'`,
	} {
		if _, err := pool.Exec(t.Context(), s); err != nil {
			t.Fatal(err)
		}
	}
	var log bytes.Buffer
	a.retain(t.Context(), &log)
	if rowCount(t, pool, "twinas", x)+rowCount(t, pool, "twinbs", y) != 0 {
		t.Errorf("the cycle was not erased: %s", log.String())
	}
}

// Law: Reference.drop_refused_closed
// A member the rows refuse keeps every member it names, to a fixpoint, and the rest of the pass goes
// on: a dept a refused keeper names stays with the keeper, a dept nobody names goes.
func TestARefusedMemberKeepsWhatItNames(t *testing.T) {
	t.Parallel()
	w := map[string]string{"z0.data.erase_after@dept": day1, "z0.data.erase_after@warden": day1}
	a, ts, pool := retWorld(t, []Interface{Dept{}, Warden{}}, w)
	named := erased(t, ts.URL, "depts", `{"name":"named"}`)
	free := erased(t, ts.URL, "depts", `{"name":"free"}`)
	_, _, b := hdo(t, "POST", ts.URL+"/depts", `{"name":"live"}`)
	live := idOf(t, b)
	_, _, b = hdo(t, "POST", ts.URL+"/wardens", `{"dept_id":"`+live+`"}`)
	keeper := idOf(t, b)
	// the keeper names the dept 'named' when it is deleted: set by SQL, as a live keeper cannot name a deleted dept through the API
	for _, s := range []string{
		`UPDATE wardens SET dept_id = '` + named + `', deleted_at = now() - interval '9 days' WHERE id = '` + keeper + `'`,
		`UPDATE depts SET deleted_at = now() - interval '9 days' WHERE id IN ('` + named + `', '` + free + `')`,
	} {
		if _, err := pool.Exec(t.Context(), s); err != nil {
			t.Fatal(err)
		}
	}
	var log bytes.Buffer
	a.retain(t.Context(), &log)
	if rowCount(t, pool, "depts", named) != 1 || rowCount(t, pool, "wardens", keeper) != 1 {
		t.Errorf("the refused keeper or the dept it names was erased: %s", log.String())
	}
	if rowCount(t, pool, "depts", free) != 0 {
		t.Errorf("the dept nobody names stayed: %s", log.String())
	}
}

// A referrer the closure adds that is deleted but not yet past its own window stays, and the dept it names with it: the pass erases a
// due dept together with the due records that name it, never with one that is not due.
func TestAReferrerNotYetDueKeepsWhatItNames(t *testing.T) {
	t.Parallel()
	w := map[string]string{"z0.data.erase_after@dept": day1, "z0.data.erase_after@transfer": day1}
	a, ts, pool := retWorld(t, []Interface{Dept{}, Transfer{}}, w)
	dept := func(name string) string {
		_, _, b := hdo(t, "POST", ts.URL+"/depts", `{"name":"`+name+`"}`)
		return idOf(t, b)
	}
	named, other, free := dept("named"), dept("other"), dept("free")
	_, _, b := hdo(t, "POST", ts.URL+"/transfers", `{"from_id":"`+named+`","to_id":"`+other+`"}`)
	young := idOf(t, b) // deleted 2 days ago: past no floor, so not due
	for _, s := range []string{
		`UPDATE transfers SET deleted_at = now() - interval '2 days' WHERE id = '` + young + `'`,
		`UPDATE depts SET deleted_at = now() - interval '9 days' WHERE id IN ('` + named + `', '` + free + `')`,
	} {
		if _, err := pool.Exec(t.Context(), s); err != nil {
			t.Fatal(err)
		}
	}
	var log bytes.Buffer
	a.retain(t.Context(), &log)
	if rowCount(t, pool, "depts", named) != 1 || rowCount(t, pool, "transfers", young) != 1 {
		t.Errorf("a referrer not yet due was erased with the dept it names: %s", log.String())
	}
	if rowCount(t, pool, "depts", free) != 0 {
		t.Errorf("the dept nobody names stayed: %s", log.String())
	}
}

// Husk is a resource whose rows refuse the delete of the retention pass and admit everything else, its erase too.
type Husk struct{ Schema }

func (Husk) Fields() []Field { return []Field{String("note").MaxLen(20).Optional()} }

func init() {
	rowsOf[reflect.TypeOf(Husk{})] = `[{"key":"no-pass-delete","when":{"all":[{"field":"$request.action","eq":"delete"},{"field":"$request.handler","eq":"z0_retention"}]},"then":{"effect":"deny"}},` + allowRow + `]`
}

// Each retention key of a resource is read on its own. A keep_for whose delete the rows refuse (said in one
// line) does not keep the erase_after of the same resource from erasing the deleted record past its window.
func TestARefusedKeepDoesNotSkipTheEraseOfTheSameResource(t *testing.T) {
	t.Parallel()
	a, ts, pool := retWorld(t, []Interface{Husk{}}, map[string]string{"z0.data.keep_for@husk": day1, "z0.data.erase_after@husk": day1})
	gone := erased(t, ts.URL, "husks", `{"note":"gone"}`)
	ageDeleted(t, pool, "husks", gone, 9)
	_, _, b := hdo(t, "POST", ts.URL+"/husks", `{"note":"old"}`)
	live := idOf(t, b)
	execSQL(t, pool, `UPDATE husks SET created_at = now() - interval '10 days' WHERE id = $1`, live)
	var log bytes.Buffer
	a.retain(t.Context(), &log)
	if rowCount(t, pool, "husks", gone) != 0 {
		t.Errorf("the deleted record past its window stayed: %s", log.String())
	}
	if rowCount(t, pool, "husks", live) != 1 || !strings.Contains(log.String(), "retention of husk") {
		t.Errorf("the live old record or the refusal line is wrong: %q", log.String())
	}
}

// The loop of the app runs the pass. With a short purgeEvery a tick alone, with no call of the pass, erases a due record.
func TestTheLoopRunsTheRetentionPass(t *testing.T) {
	t.Parallel()
	t.Cleanup(func() { tuneOf(t).purgeEvery.Set(0) })
	tuneOf(t).purgeEvery.Set(20 * time.Millisecond)
	_, ts, pool := retWorld(t, []Interface{Order{}}, map[string]string{"z0.data.erase_after@order": day1})
	id := erased(t, ts.URL, "orders", `{"number":"a"}`)
	ageDeleted(t, pool, "orders", id, 9)
	for end := time.Now().Add(pgtest.Patience); rowCount(t, pool, "orders", id) != 0 && time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
	}
	if rowCount(t, pool, "orders", id) != 0 {
		t.Error("the due record was not erased by the loop of the app")
	}
}

// Law: Reference.due_closure_erasable
// keep_for is the only deleter of a trail a plugin owns: a request's delete or erase of its
// rows is 403 whatever the rows say, the pass deletes (soft) the rows older than keep_for as the plugin's handler and leaves the younger, and
// with no erase_after it erases nothing.
func TestKeepForIsTheOnlyDeleter(t *testing.T) {
	t.Parallel()
	hd, opt := WithPlugin(Plugin{Name: "trail", Handler: Handler{Only: []Need{{Resource: "trail", Op: OpCreate}, {Resource: "trail", Op: OpDelete}}}})
	a, ts, pool := retWorld(t, []Interface{Trail{}}, map[string]string{"z0.data.keep_for@trail": day1}, opt)
	var old, young string
	err := Do(a.Context(t.Context()), AsHandler(hd), func(tx Tx) error {
		o, err := tx.Create("trail", map[string]any{"note": "old"})
		if err != nil {
			return err
		}
		y, err := tx.Create("trail", map[string]any{"note": "young"})
		old, young = o["id"].(string), y["id"].(string)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if c, _, b := hdo(t, "POST", ts.URL+"/trails", `{"note":"forged"}`); c != 403 {
		t.Errorf("a request's create of a trail row: %d %s, want 403", c, b)
	}
	if c, _, b := hdo(t, "DELETE", ts.URL+"/trails/"+young, "", "If-Match", `"1"`); c != 403 {
		t.Errorf("a request's delete of a trail row: %d %s, want 403", c, b)
	}
	if _, err := pool.Exec(t.Context(), `UPDATE trails SET created_at = now() - interval '10 days' WHERE id = $1`, old); err != nil {
		t.Fatal(err)
	}
	a.retain(t.Context(), io.Discard)
	deleted := func(id string) bool {
		var n int
		if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM trails WHERE id = $1 AND deleted_at IS NOT NULL`, id).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n == 1
	}
	if !deleted(old) || deleted(young) {
		t.Errorf("after the pass: the old row deleted %t, the young one %t; want true, false", deleted(old), deleted(young))
	}
	if rowCount(t, pool, "trails", old) != 1 {
		t.Errorf("the pass erased a row with no erase_after")
	}
	if c, _, b := hdo(t, "POST", ts.URL+"/trails/"+old+"/erase", "", "If-Match", `"2"`); c != 403 {
		t.Errorf("a request's erase of a deleted trail row: %d %s, want 403", c, b)
	}
}

// ExpiringTally is a Private resource with a required expires_at, as a token is: the pass keeps a row of it until that instant.
type ExpiringTally struct{ Schema }

func (ExpiringTally) Private() platform.Private { return true }
func (ExpiringTally) Plural() string            { return "tally" }
func (ExpiringTally) Fields() []Field           { return []Field{Time("expires_at")} }

func init() { rowsOf[reflect.TypeOf(ExpiringTally{})] = "[" + allowRow + "]" }

// Law: Reference.due_closure_erasable. A Private row with a required expires_at is not erased before it, though it was deleted past erase_after and
// the floor (a used refresh token stays until its end, so its replay still revokes the family); a row whose expires_at has passed is erased by the
// same pass.
func TestAPrivateRowIsKeptUntilItsExpiresAt(t *testing.T) {
	t.Parallel()
	a, _, pool := retWorld(t, []Interface{ExpiringTally{}}, map[string]string{"z0.data.erase_after@expiring_tally": day1})
	put := func(expires string) string {
		var id string
		err := pool.QueryRow(t.Context(), `INSERT INTO tally (id, version, created_at, updated_at, expires_at, deleted_at)
			VALUES (gen_random_uuid(), 1, now(), now(), now() + $1::interval, now() - interval '9 days') RETURNING id`, expires).Scan(&id)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	ahead, ended := put("1 day"), put("-1 hour")
	var log bytes.Buffer
	a.retain(t.Context(), &log)
	if rowCount(t, pool, "tally", ahead) != 1 {
		t.Errorf("a row whose expires_at is ahead was erased: %s", log.String())
	}
	if rowCount(t, pool, "tally", ended) != 0 {
		t.Errorf("a row whose expires_at has passed stayed: %s", log.String())
	}
	execSQL(t, pool, `UPDATE tally SET expires_at = now() - interval '1 minute' WHERE id = $1`, ahead)
	a.retain(t.Context(), &log)
	if rowCount(t, pool, "tally", ahead) != 0 {
		t.Errorf("the row stayed after its expires_at: %s", log.String())
	}
}

const insOutcome = `INSERT INTO flow_steps(id,version,created_at,updated_at,flow_run_id,node,try,status,decided_at,outcome)
		 VALUES(gen_random_uuid(),1,now(),now(),$1,$2,1,'completed',now(),$3::jsonb)`

func checkOutcome(t *testing.T, pool *pgxpool.Pool, run, node, want string) {
	t.Helper()
	var got string
	var same bool
	if err := pool.QueryRow(t.Context(), `SELECT outcome::text, outcome = $3::jsonb FROM flow_steps WHERE flow_run_id=$1 AND node=$2`, run, node, want).Scan(&got, &same); err != nil || !same {
		t.Errorf("%s: got %s, want %s (%v)", node, got, want, err)
	}
}

// The retention pass writes the trail through the control login on a protected installation.
type Audit struct{ Schema }

func (Audit) Fields() []Field {
	return []Field{
		String("resource").MaxLen(63), JSON("changes"), String("record_id").MaxLen(36).NotEdge().Comment("The record that was written.").Optional(),
		Int("record_version").Optional(), String("op").MaxLen(16).Optional(), String("action").MaxLen(63).Optional(),
		String("handler").MaxLen(63).Optional(), String("request_id").MaxLen(255).NotEdge().Comment("The request that wrote the record.").Optional(),
	}
}

func TestEraseDueUnderLiveRun(t *testing.T) {
	t.Parallel()
	schemas := []Interface{Bare{}}
	trail := module("audit", []Interface{Audit{}}, nil, firstTable("audit", "retention", ""))
	store := pgStoreWith(t, nil, schemas, trail)
	a, err := New(schemas, store, trail, withSource(map[string]string{"z0.data.erase_after@audit": day1}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	pool := testdb.Fixture(t, newConfig([]Option{store}).pool)
	id, run := model.NewID(), model.NewID()
	execSQL(t, pool, `INSERT INTO audits(id, version, created_at, updated_at, deleted_at, resource, changes)
		VALUES ($1,2,now(),now(),now()-interval '9 days','bare','{}')`, id)
	execSQL(t, pool, insRun, run, `{"name":"gone"}`, id, "paused")
	execSQL(t, pool, insOutcome, run, "copy", `{"ok":{"cell":"gone"}}`)
	var log bytes.Buffer
	a.retain(t.Context(), &log)
	if rowCount(t, pool, "audits", id) != 1 || !inputIs(t, pool, "flow_runs", run, `{"name":"gone"}`) {
		t.Fatal("live run changed", log.String())
	}
	checkOutcome(t, pool, run, "copy", `{"ok":{"cell":"gone"}}`)
	execSQL(t, pool, `UPDATE flow_runs SET status='completed' WHERE id=$1`, run)
	a.retain(t.Context(), &log)
	if rowCount(t, pool, "audits", id) != 0 || !inputIs(t, pool, "flow_runs", run, `{"name":{"changed":true}}`) {
		t.Fatal("due record stayed after the run ended", log.String())
	}
	checkOutcome(t, pool, run, "copy", `{"ok":{"cell":{"changed":true}}}`)
}

func TestControlEraseUnderLiveRun(t *testing.T) {
	t.Parallel()
	schemas := []Interface{Bare{}}
	opts := append(seedTables(openTables()...), asAnn)
	store := pgStoreWith(t, nil, schemas, opts...)
	pool := newConfig([]Option{store}).pool
	a, err := New(schemas, append(opts, store)...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	ts := httptest.NewServer(a)
	t.Cleanup(ts.Close)
	id, run := erased(t, ts.URL, "decisions", `{"name":"unused"}`), model.NewID()
	execSQL(t, pool, insRun, run, `{"name":"gone"}`, id, "incident")
	execSQL(t, pool, insOutcome, run, "copy", `{"ok":{"cell":"gone"}}`)
	remove := func() (int, string) { return erase(t, ts.URL, "decisions", id, `"2"`) }
	if c, b := remove(); c != 409 || !strings.Contains(b, "in_use") {
		t.Fatal(c, b)
	}
	checkOutcome(t, pool, run, "copy", `{"ok":{"cell":"gone"}}`)
	execSQL(t, pool, `UPDATE flow_runs SET status='completed' WHERE id=$1`, run)
	if c, b := remove(); c != 204 {
		t.Fatal(c, b)
	}
	checkOutcome(t, pool, run, "copy", `{"ok":{"cell":{"changed":true}}}`)
}

// Only another run's list keeps the erased value.
func TestEraseFlowOutcomes(t *testing.T) {
	t.Parallel()
	_, ts, pool := retWorld(t, []Interface{Dept{}, Transfer{}}, nil)
	id := erased(t, ts.URL, "depts", `{"name":"gone"}`)
	run, other := model.NewID(), model.NewID()
	execSQL(t, pool, insRun, run, `{"name":"gone"}`, id, "completed")
	execSQL(t, pool, insRun, other, `{}`, nil, "completed")
	execSQL(t, pool, insOutcome, run, "read", `{"ok":{"name":"gone"}}`)
	execSQL(t, pool, insOutcome, run, "copy", `{"ok":{"cell":"gone"}}`)
	for _, owner := range []string{run, other} {
		execSQL(t, pool, insOutcome, owner, "e:items", `{"ok":{"items":[{"id":"`+id+`","name":"gone"}]}}`)
	}
	if code, b := erase(t, ts.URL, "depts", id, `"2"`); code != 204 || !inputIs(t, pool, "flow_runs", run, `{"name":{"changed":true}}`) {
		t.Fatal(code, b)
	}
	checkOutcome(t, pool, run, "read", `{"ok":{"name":{"changed":true}}}`)
	checkOutcome(t, pool, run, "copy", `{"ok":{"cell":{"changed":true}}}`)
	checkOutcome(t, pool, run, "e:items", `{"ok":{"items":{"changed":true}}}`)
	checkOutcome(t, pool, other, "e:items", `{"ok":{"items":[{"id":"`+id+`","name":"gone"}]}}`)
}
