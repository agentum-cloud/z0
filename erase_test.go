// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	fl "github.com/agentum-cloud/z0/internal/flow"
)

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

// Law: Reference.erase_preserves. Go-must 1 (an erase works on a deleted record): a live record is 404, a stale version is 412, a deleted one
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

// Law: Reference.erase_preserves (Go-must 2: the foreign key of every edge, 23503, answers 409 referenced). A record that any record names,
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

// Go-must 3 (in_use): a flow run that is running, paused, incident or compensating and names the record refuses its erase with 409 in_use,
// whatever the rows say, and writes nothing; once the run is done the erase goes.
func TestEraseUnderALiveRunIs409InUse(t *testing.T) {
	onPostgres(t, func(t *testing.T, mk appMaker) {
		var base, fid, vid string
		var gotLive, gotDone int
		var codeLive string
		engineApp(t, mk, []string{fl.HandlerName}, func(b string) { base = b; fid, vid = flowFixture(t, b, "keep") }, map[string]func(context.Context, http.Handler){
			fl.HandlerName: func(ctx context.Context, api http.Handler) {
				rec := erased(t, base, "wickets", `{"title":"w"}`)
				c, _, b := apiReq(ctx, api, "POST", "/flow_runs", `{"flow_id":"`+fid+`","flow_version_id":"`+vid+`","record_id":"`+rec+`","one_per_record":true,"trigger_key":"k"}`)
				if c != 201 {
					t.Errorf("run: %d %s", c, b)
					return
				}
				run := idOf(t, b)
				var b2 string
				gotLive, b2 = erase(t, base, "wickets", rec, `"2"`)
				codeLive, _ = problemOf(b2)
				_, h, _ := apiReq(ctx, api, "GET", "/flow_runs/"+run, "")
				if c, _, b := apiReq(ctx, api, "PATCH", "/flow_runs/"+run, `{"status":"`+fl.RunDone+`"}`, "If-Match", h.Get("ETag"), "Content-Type", "application/merge-patch+json"); c != 200 {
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
	t.Cleanup(pool.Close)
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

// Go-must (rows): an erase is judged by the rows of its resource (here a deny for the actor ben) and asks the scope `<plural>:erase`, and
// by that scope alone; a refused erase leaves the record there.
func TestEraseIsJudgedByRowsAndItsScope(t *testing.T) {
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

// Ruling of G4 P2 (security): a resource whose delete is high impact has an erase that is too, from the same row source; a table that holds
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
	// ponytail: the pass with a voted request of its own is not tested: an approval_request cannot name a deleted record yet (HANDOFF-w5-g4-p2c, question).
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
