// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	fl "github.com/agentum-cloud/z0/internal/flow"
)

// The list step (19.10, docs/flow.md "a list"): a call of a list operation keeps the ids it lists, in the order of its sort, and the first; it reads
// through the public list as the flow's account, as an each's snapshot does, at most z0.flow.each_max records, and a drive past it never lists again.

// ListRow is a record a list step lists: a batch to filter by, a rank to sort by, a note that no step keeps.
type ListRow struct{ Schema }

func (ListRow) Fields() []Field {
	return []Field{String("batch").MaxLen(10).Filter(), Int("rank").Min(0).Sort(), String("note").MaxLen(20)}
}

func init() { rowsOf[reflect.TypeOf(ListRow{})] = "[" + allowRow + "]" }

const (
	// pickTop lists the rows of batch b, the highest rank first.
	pickTop = `{"stepId":"pick","operationId":"list_list_rows","parameters":{"batch":"b","sort":"-rank"}}`
	// gotRank reads the rank of the first, by its id.
	gotRank = `{"stepId":"got","operationId":"get_list_row","parameters":{"id":"$steps.pick.first"},"outputs":{"rank":"$response.body#/rank"}}`
	// mkRank makes a refund of that rank.
	mkRank = `{"stepId":"mk","operationId":"create_refund","requestBody":{"amount":"$steps.got.rank"}}`
)

// listWorld is a flowWorld with the list rows, where a list holds at most most records.
func listWorld(t *testing.T, mk appMaker, most string) *flowWorld {
	t.Helper()
	return worldOf(t, mk, []Interface{Refund{}, ListRow{}}, owned, withOpenFlowRules(), asAnnUnlessOwner, plugSettings(sMax), withSource(map[string]string{"z0.flow.each_max": most}))
}

// listRows makes a list row of each rank in the batch, and answers their ids.
func (w *flowWorld) listRows(batch string, ranks ...int) []string {
	w.t.Helper()
	var ids []string
	for _, r := range ranks {
		ids = append(ids, w.make("/list_rows", fmt.Sprintf(`{"batch":%q,"rank":%d,"note":"n%d"}`, batch, r, r)))
	}
	return ids
}

// TestAListStepSaves: a list step with an equality, a range and a sort is saved; a later step reads its first as an id and its ids as a set, another
// gives the first to an edge of the listed resource, and another filters by a reference and sorts by updated_at. The refusals are the rows of
// saveRefusals ("a list, ...", "the first of another, ...", "a list in an each": since deferred group E no list step is in an each's body).
func TestAListStepSaves(t *testing.T) {
	t.Parallel()
	_, save := definitionApp(t)
	const ok = `{` + onCreate + `"steps":[{"stepId":"l","operationId":"list_refund_requests","parameters":{"status":"approved","sort":"-created_at"}},` +
		`{"stepId":"g","when":{"all":[{"field":"$steps.l.first","ne":null},{"field":"$steps.l.ids","has":{"ref":"$input.id"}}]},"operationId":"get_refund_request","parameters":{"id":"$steps.l.first"}},` +
		`{"stepId":"p","operationId":"create_payout","requestBody":{"refund_request_id":{"ref":"$steps.l.first"},"amount":1}},` +
		`{"stepId":"m","operationId":"list_refund_requests","parameters":{"status":"$input.status","sort":"updated_at"}}]}`
	if code, body := save(ok); code != 201 {
		t.Fatalf("a list step: %d %s", code, body)
	}
}

// TestAListStepKeepsTheIdsOnlyInTheOrderOfItsSort: the row of the step keeps the ids of the batch, highest rank first, and the first, and no other
// field of a record (the rank and the note stay out); the step after reads the first's rank by its id, and the run pays it.
func TestAListStepKeepsTheIdsOnlyInTheOrderOfItsSort(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := listWorld(t, mk, "10")
		ids := w.listRows("b", 2, 9, 5)
		w.listRows("other", 99)
		in := `{"stepId":"in","when":{"field":"$steps.pick.ids","has":{"ref":"$steps.pick.first"}},"operationId":"create_refund","requestBody":{"amount":1}}`
		run := w.eachRun(defOf(pickTop, gotRank, mkRank, in), "k1")
		if got := w.ends(run); got != fl.RunCompleted {
			t.Fatalf("%s: %v", got, w.steps(run))
		}
		want := fmt.Sprintf(`{"ok":{"first":%q,"ids":[%q,%q,%q]}}`, ids[1], ids[1], ids[2], ids[0])
		if got := mustJSON(w.steps(run)["pick"]["outcome"]); got != want {
			t.Errorf("the list step kept %s, want %s", got, want)
		}
		if got := w.amounts(); !slices.Equal(got, []float64{1, 9}) {
			t.Errorf("the refunds %v, want the rank of the first, 9, and 1 of the step that reads the ids as a set", got)
		}
	})
}

// TestAListStepReadsAsTheFlow: the list is the flow's, through the read filter of the table in force: a row the flow may not list (its note is
// hidden) is not in the ids, though it sorts first, and the first is the one it may list.
func TestAListStepReadsAsTheFlow(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := listWorld(t, mk, "10")
		ids := w.listRows("b", 1, 2)
		hidden := w.make("/list_rows", `{"batch":"b","rank":3,"note":"hidden"}`)
		fid, vid := w.flow("list", defOf(pickTop))
		w.rows(fid)
		activate(t, w.app, "", ListRow{}, `[{"key":"people","when":{"field":"$request.kind","eq":"person"},"then":{"effect":"allow"}},`+
			`{"key":"flow","when":{"all":[{"field":"$actor.id","eq":"`+fid+`"},{"field":"note","ne":"hidden"}]},"then":{"effect":"allow"}}]`)
		run := w.start(fid, vid, "bob", "", "k1")
		if got := w.ends(run); got != fl.RunCompleted {
			t.Fatalf("%s: %v", got, w.steps(run))
		}
		out := mustJSON(w.steps(run)["pick"]["outcome"])
		if want := fmt.Sprintf(`{"ok":{"first":%q,"ids":[%q,%q]}}`, ids[1], ids[1], ids[0]); out != want || strings.Contains(out, hidden) {
			t.Errorf("the list step kept %s, want %s: the hidden row is not the flow's to list", out, want)
		}
	})
}

// TestAListStepOverTheBoundIsAnIncidentNeverAPrefix: a list of more records than each_max is the incident each_too_many at the step, its one row,
// and no step after it runs; a list of exactly the bound keeps every id.
func TestAListStepOverTheBoundIsAnIncidentNeverAPrefix(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := listWorld(t, mk, "2")
		w.listRows("b", 1, 2, 3)
		w.listRows("fit", 1, 2)
		run := w.eachRun(defOf(pickTop, gotRank, mkRank), "k1")
		if got := w.ends(run); got != fl.RunIncident {
			t.Fatalf("%s: %v", got, w.steps(run))
		}
		if r := w.run(run); r["incident_code"] != fl.IncidentEachTooMany || r["node"] != "pick" {
			t.Errorf("the incident is %v at %v", r["incident_code"], r["node"])
		}
		if st := w.steps(run); len(st) != 1 || codeOf(st["pick"]) != fl.IncidentEachTooMany || len(w.refunds()) != 0 {
			t.Errorf("rows %v, %d refunds: nothing runs past a list that is too long", st, len(w.refunds()))
		}
		run = w.eachRun(defOf(strings.Replace(pickTop, `"b"`, `"fit"`, 1), gotRank, mkRank), "k2")
		if got := w.ends(run); got != fl.RunCompleted || !slices.Equal(w.amounts(), []float64{2}) {
			t.Errorf("%s: %v, rows %v", got, w.amounts(), w.steps(run))
		}
		var o struct{ Ok struct{ IDs []string } }
		if out := mustJSON(w.steps(run)["pick"]["outcome"]); json.Unmarshal([]byte(out), &o) != nil || len(o.Ok.IDs) != 2 {
			t.Errorf("a list of the bound keeps %s, want its two ids", out)
		}
	})
}

// TestAListStepIsOneSnapshot (deferred group E, 1136; Lean FlowEach.snapshot_whole_or_incident: the list is the answer of one instant, whole):
// a list of more than one page (200), sorted by a field that a write changes between the first page and the second, keeps every id once, in the
// order the first page's instant had: the record moved past the cursor is not read again on the second page.
func TestAListStepIsOneSnapshot(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := listWorld(t, mk, "300")
		ranks := make([]int, 205)
		for i := range ranks {
			ranks[i] = i + 1
		}
		ids := w.listRows("b", ranks...)
		top := ids[len(ids)-1] // the highest rank: the first of the first page
		var moved atomic.Bool
		tap(t, func(next http.Handler, rw http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(rw, r)
			if r.Method == "GET" && r.URL.Path == "/list_rows" && r.URL.Query().Get("cursor") == "" && moved.CompareAndSwap(false, true) {
				if _, err := w.pool.Exec(t.Context(), `UPDATE list_rows SET rank = 0 WHERE id = $1`, top); err != nil { // after the cursor now
					t.Error(err)
				}
			}
		})
		run := w.eachRun(defOf(pickTop), "k1")
		if got := w.ends(run); got != fl.RunCompleted {
			t.Fatalf("%s: %v", got, w.steps(run))
		}
		var o struct{ Ok struct{ IDs []string } }
		if err := json.Unmarshal([]byte(mustJSON(w.steps(run)["pick"]["outcome"])), &o); err != nil {
			t.Fatal(err)
		}
		want := slices.Clone(ids)
		slices.Reverse(want)
		if !moved.Load() || !slices.Equal(o.Ok.IDs, want) {
			t.Errorf("moved %v: the list kept %d ids, want the %d of the first page's instant, each once, the moved one first", moved.Load(), len(o.Ok.IDs), len(want))
		}
	})
}

// TestARefusedListIsAnIncident: a list step has no expect, so a refused list is an incident at the step, its one failed row keeping the status
// and the code: a 403 is not_allowed, any other refusal read_refused; nothing after it runs.
func TestARefusedListIsAnIncident(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		var mu sync.Mutex
		status := 0
		tap(t, func(next http.Handler, rw http.ResponseWriter, r *http.Request) {
			mu.Lock()
			s := status
			mu.Unlock()
			if r.Method == "GET" && r.URL.Path == "/list_rows" {
				problem(rw, s, "refused")
				return
			}
			next.ServeHTTP(rw, r)
		})
		w := listWorld(t, mk, "10")
		w.listRows("b", 1)
		for i, c := range []struct {
			status int
			why    string
		}{{http.StatusForbidden, fl.IncidentNotAllowed}, {http.StatusNotFound, fl.IncidentReadRefused}} {
			mu.Lock()
			status = c.status
			mu.Unlock()
			run := w.eachRun(defOf(pickTop, gotRank, mkRank), fmt.Sprint("k", i))
			if got := w.ends(run); got != fl.RunIncident {
				t.Fatalf("%s: %v", got, w.steps(run))
			}
			if r := w.run(run); r["incident_code"] != c.why || r["node"] != "pick" {
				t.Errorf("a list refused %d: the incident is %v at %v, want %s", c.status, r["incident_code"], r["node"], c.why)
			}
			if st := w.steps(run); len(st) != 1 || st["pick"]["status"] != fl.StepFailed || codeOf(st["pick"]) != c.why {
				t.Errorf("a list refused %d: rows %v", c.status, st)
			}
		}
		if n := len(w.refunds()); n != 0 {
			t.Errorf("%d refunds after a refused list", n)
		}
	})
}

// TestAnEmptyListHasANullFirst: a list of no record is no refusal: the step is completed with no id and a NULL first, a `when` on the first decides
// the steps after it (the one that reads an id is skipped, the one for none runs), and the run is done.
func TestAnEmptyListHasANullFirst(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := listWorld(t, mk, "10")
		w.listRows("other", 1)
		some := `{"stepId":"some","when":{"field":"$steps.pick.first","ne":null},"operationId":"create_refund","requestBody":{"amount":1}}`
		none := `{"stepId":"none","when":{"field":"$steps.pick.first","eq":null},"operationId":"create_refund","requestBody":{"amount":7}}`
		run := w.eachRun(defOf(pickTop, some, none), "k1")
		if got := w.ends(run); got != fl.RunCompleted {
			t.Fatalf("%s: %v", got, w.steps(run))
		}
		st := w.steps(run)
		if got := mustJSON(st["pick"]["outcome"]); got != `{"ok":{"first":null,"ids":[]}}` || st["pick"]["status"] != fl.StepCompleted {
			t.Errorf("an empty list kept %v %s", st["pick"]["status"], got)
		}
		if st["some"]["status"] != fl.StepSkipped || !slices.Equal(w.amounts(), []float64{7}) {
			t.Errorf("some is %v, refunds %v: want it skipped and the refund of none", st["some"]["status"], w.amounts())
		}
	})
}

// TestAListStepIsNeverListedAgain: the step after the list is refused once (the vendor), and the run is an incident; a row made since sorts first.
// The retry goes on from the stored ids: the list is read once in all, and the refund is the rank of the first it kept, not of the new row.
func TestAListStepIsNeverListedAgain(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		var mu sync.Mutex
		lists, fail := 0, true
		tap(t, func(next http.Handler, rw http.ResponseWriter, r *http.Request) {
			mu.Lock()
			if r.Method == "GET" && r.URL.Path == "/list_rows" {
				lists++
			}
			refuse := fail && r.Method == "POST" && r.URL.Path == "/refunds"
			mu.Unlock()
			if refuse {
				problem(rw, 400, "invalid_record")
				return
			}
			next.ServeHTTP(rw, r)
		})
		w := listWorld(t, mk, "10")
		w.listRows("b", 4, 8)
		run := w.eachRun(defOf(pickTop, gotRank, mkRank), "k1")
		if got := w.ends(run); got != fl.RunIncident {
			t.Fatalf("%s: %v", got, w.steps(run))
		}
		if r := w.run(run); r["incident_code"] != "invalid_record" || r["node"] != "mk" {
			t.Fatalf("incident %v at %v", r["incident_code"], r["node"])
		}
		w.listRows("b", 50) // made after the list
		mu.Lock()
		fail = false
		mu.Unlock()
		if code, m := w.call("POST", "/flow_runs/"+run+"/retry", "", "If-Match", w.etag("/flow_runs/"+run)); code != 200 {
			t.Fatalf("retry: %d %v", code, m)
		}
		if got := w.ends(run); got != fl.RunCompleted {
			t.Fatalf("%s: %v", got, w.steps(run))
		}
		mu.Lock()
		defer mu.Unlock()
		if lists != 1 || !slices.Equal(w.amounts(), []float64{8}) || len(w.stepRows(run, "pick")) != 1 {
			t.Errorf("%d reads of the list, refunds %v, %d rows of the list step: want one read, the rank 8 it kept, one row", lists, w.amounts(), len(w.stepRows(run, "pick")))
		}
	})
}
