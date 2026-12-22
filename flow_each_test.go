// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	fl "github.com/agentum-cloud/z0/internal/flow"
	"github.com/agentum-cloud/z0/internal/flow/driver"
)

// The each step of the driver (18.57; laws FlowEach: snapshot_kept, snapshot_whole_or_incident, item_judged_at_send, items_in_order,
// completed_item_paid_once, completed_never_resent). The list is the each rows of a batch; each item makes a refund (mk) and pays it (pay).

// EachRow is a record of the list an each runs over.
type EachRow struct{ Schema }

func (EachRow) Fields() []Field {
	return []Field{String("batch").MaxLen(10).Filter(), Int("amount").Min(0).Filter(), String("note").MaxLen(20)}
}

func init() { rowsOf[reflect.TypeOf(EachRow{})] = "[" + allowRow + "]" }

const (
	itemMk  = `{"stepId":"mk","operationId":"create_refund","requestBody":{"amount":"$item.amount","note":"$item.note"},"outputs":{"rid":"$response.body#/id"}}`
	itemPay = `{"stepId":"pay","operationId":"pay_refund","parameters":{"id":"$steps.mk.rid"}}`
)

// BigRow is a record of a list that is more bytes than a snapshot may hold.
type BigRow struct{ Schema }

func (BigRow) Fields() []Field {
	return []Field{String("batch").MaxLen(10).Filter(), String("blob").MaxLen(600000)}
}

func init() { rowsOf[reflect.TypeOf(BigRow{})] = "[" + allowRow + "]" }

// itemMkU is itemMk with the undo that deletes the refund the item made.
const itemMkU = `{"stepId":"mk","operationId":"create_refund","requestBody":{"amount":"$item.amount","note":"$item.note"},"outputs":{"rid":"$response.body#/id"},` +
	`"compensate":{"operationId":"delete_refund","parameters":{"id":"$steps.mk.rid"}}}`

// eachWorld is a flowWorld with the each rows, where an each runs over at most most records.
func eachWorld(t *testing.T, mk appMaker, most string) *flowWorld {
	t.Helper()
	return worldOf(t, mk, []Interface{Refund{}, EachRow{}, BigRow{}}, owned, withOpenFlowRules(), asAnnUnlessOwner, plugSettings(sMax), withSource(map[string]string{"z0.flow.each_max": most}))
}

func (w *flowWorld) eachRows(batch string, amounts ...int) {
	w.t.Helper()
	for i, a := range amounts {
		w.make("/each_rows", fmt.Sprintf(`{"batch":%q,"amount":%d,"note":"n%d"}`, batch, a, i))
	}
}

// eachDef is a definition of the each "e" over the each rows of a batch, with the steps after it.
func eachDef(batch, body string, after ...string) string {
	return defOf(append([]string{eachStep(batch, body)}, after...)...)
}

// eachStep is the each step "e" over the each rows of a batch.
func eachStep(batch, body string) string {
	return `{"stepId":"e","each":{"operationId":"list_each_rows","parameters":{"batch":"` + batch + `"}},"steps":[` + body + `]}`
}

// eachRun makes a flow of the definition, grants it the refunds and starts a run.
func (w *flowWorld) eachRun(def, key string) string {
	w.t.Helper()
	fid, vid := w.flow("each"+key, def)
	w.rows(fid)
	return w.start(fid, vid, "bob", "", key)
}

// snapAmounts are the amounts of the items of the snapshot of the each "e", in the order they run.
func snapAmounts(w *flowWorld, run string) []int {
	b, _ := json.Marshal(w.steps(run)["e:items"]["outcome"])
	var o struct {
		Ok struct{ Items []struct{ Amount int } }
	}
	_ = json.Unmarshal(b, &o)
	var out []int
	for _, it := range o.Ok.Items {
		out = append(out, it.Amount)
	}
	return out
}

func bodyOf(r *http.Request) string {
	b, _ := io.ReadAll(r.Body)
	r.Body = io.NopCloser(bytes.NewReader(b))
	return string(b)
}

func problem(rw http.ResponseWriter, status int, code string) {
	rw.Header().Set("Content-Type", "application/problem+json")
	rw.WriteHeader(status)
	_ = json.NewEncoder(rw).Encode(map[string]any{"status": status, "code": code})
}

// TestEachOverTheBoundIsAnIncidentNeverAPrefix: a list of more records than each_max is the incident each_too_many, at the each, with no item row and no
// send (M1); a list of exactly the bound runs every item.
func TestEachOverTheBoundIsAnIncidentNeverAPrefix(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := eachWorld(t, mk, "3")
		w.eachRows("big", 1, 2, 3, 4)
		w.eachRows("fit", 1, 2, 3)
		run := w.eachRun(eachDef("big", itemMk+","+itemPay), "k1")
		if got := w.ends(run); got != fl.RunIncident {
			t.Fatalf("%s: %v", got, w.steps(run))
		}
		if r := w.run(run); r["incident_code"] != fl.IncidentEachTooMany || r["node"] != "e" {
			t.Errorf("the incident is %v at %v", r["incident_code"], r["node"])
		}
		if st := w.steps(run); len(st) != 1 || codeOf(st["e:items"]) != fl.IncidentEachTooMany || len(w.refunds()) != 0 {
			t.Errorf("rows %v, %d refunds: no item runs on a list that is too long", st, len(w.refunds()))
		}
		run = w.eachRun(eachDef("fit", itemMk+","+itemPay), "k2")
		if got := w.ends(run); got != fl.RunCompleted || len(w.refunds()) != 3 {
			t.Errorf("%s: %d refunds, rows %v", got, len(w.refunds()), w.steps(run))
		}
	})
}

// TestEachRunsOneItemAtATimeInOrder: the requests of the items are made in the order of the snapshot, the steps of one item before the next item.
func TestEachRunsOneItemAtATimeInOrder(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		var mu sync.Mutex
		var log []string
		tap(t, func(next http.Handler, rw http.ResponseWriter, r *http.Request) {
			if r.Method == "POST" && r.URL.Path == "/refunds" {
				var b struct{ Amount int }
				_ = json.Unmarshal([]byte(bodyOf(r)), &b)
				mu.Lock()
				log = append(log, fmt.Sprint("mk:", b.Amount))
				mu.Unlock()
			} else if r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/pay") {
				mu.Lock()
				log = append(log, "pay")
				mu.Unlock()
			}
			next.ServeHTTP(rw, r)
		})
		w := eachWorld(t, mk, "10")
		w.eachRows("b", 10, 20, 30)
		run := w.eachRun(eachDef("b", itemMk+","+itemPay), "k1")
		if got := w.ends(run); got != fl.RunCompleted {
			t.Fatalf("%s: %v", got, w.steps(run))
		}
		var want []string
		for _, a := range snapAmounts(w, run) {
			want = append(want, fmt.Sprint("mk:", a), "pay")
		}
		mu.Lock()
		defer mu.Unlock()
		if len(want) != 6 || !slices.Equal(log, want) {
			t.Errorf("requests %v, want %v", log, want)
		}
	})
}

// TestEachOverARangeFilterIsSavedAndRuns (19.9 item 3): an each's list takes the range filters the list offers (amount_gte, amount_lt on a Filter
// Int) beside an equality: the save accepts it, and the run lists the records in the range alone.
func TestEachOverARangeFilterIsSavedAndRuns(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := eachWorld(t, mk, "10")
		w.eachRows("r", 10, 20, 25, 30)
		w.eachRows("other", 20)
		def := defOf(`{"stepId":"e","each":{"operationId":"list_each_rows","parameters":{"batch":"r","amount_gte":15,"amount_lt":30}},"steps":[` + itemMk + `]}`)
		run := w.eachRun(def, "k1")
		if got := w.ends(run); got != fl.RunCompleted {
			t.Fatalf("%s: %v", got, w.steps(run))
		}
		got := snapAmounts(w, run)
		slices.Sort(got)
		if !slices.Equal(got, []int{20, 25}) || len(w.refunds()) != 2 {
			t.Errorf("items %v, %d refunds; want the amounts in [15, 30) of the batch, 20 and 25", got, len(w.refunds()))
		}
	})
}

// TestEachItemsAreJudgedEachAtItsOwnSend: a row that denies the payment of one item's refund only: the items before it ran, the run is an incident at
// that item's step with not_allowed, and the items after it never ran.
func TestEachItemsAreJudgedEachAtItsOwnSend(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := eachWorld(t, mk, "10")
		w.eachRows("b", 10, 20, 30)
		fid, vid := w.flow("each", eachDef("b", itemMk+","+itemPay))
		deny := `{"key":"no-twenty","when":{"all":[{"field":"$request.action","eq":"pay"},{"field":"$old.amount","eq":20}]},"then":{"effect":"deny"}}`
		activate(t, w.app, "", Refund{}, strings.Replace(refundRows(fid), "[", "["+deny+",", 1))
		run := w.start(fid, vid, "bob", "", "k1")
		if got := w.ends(run); got != fl.RunIncident {
			t.Fatalf("%s: %v", got, w.steps(run))
		}
		p := slices.Index(snapAmounts(w, run), 20)
		if r := w.run(run); r["incident_code"] != fl.IncidentNotAllowed || r["node"] != fmt.Sprintf("e:%d:pay", p) {
			t.Errorf("the incident is %v at %v, item %d", r["incident_code"], r["node"], p)
		}
		if n := len(w.refunds()); n != p+1 {
			t.Errorf("%d refunds, want %d: the items before the refused one and its own", n, p+1)
		}
	})
}

// TestEachRetryResumesAtTheFailedItem: the vendor refuses item 1's refund. The list is read once, for the run and for its retry (a chit made since is
// not in it); the items done are never sent again; the failed one goes under the key of the next try, by its position: run:each:i:sub:try.
func TestEachRetryResumesAtTheFailedItem(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		var mu sync.Mutex
		var keys []string
		lists, fail := 0, true
		tap(t, func(next http.Handler, rw http.ResponseWriter, r *http.Request) {
			mu.Lock()
			refuse := false
			if r.Method == "GET" && r.URL.Path == "/each_rows" {
				lists++
			}
			if r.Method == "POST" && r.URL.Path == "/refunds" {
				keys = append(keys, r.Header.Get("Idempotency-Key"))
				refuse = fail && strings.Contains(bodyOf(r), `"amount":20`)
			}
			mu.Unlock()
			if refuse {
				problem(rw, 400, "invalid_record")
				return
			}
			next.ServeHTTP(rw, r)
		})
		w := eachWorld(t, mk, "10")
		w.eachRows("b", 10, 20, 30)
		run := w.eachRun(eachDef("b", itemMk+","+itemPay), "k1")
		if got := w.ends(run); got != fl.RunIncident {
			t.Fatalf("%s: %v", got, w.steps(run))
		}
		p := slices.Index(snapAmounts(w, run), 20)
		if r := w.run(run); r["incident_code"] != "invalid_record" || r["node"] != fmt.Sprintf("e:%d:mk", p) || len(w.refunds()) != p {
			t.Fatalf("incident %v at %v, %d refunds, item %d", r["incident_code"], r["node"], len(w.refunds()), p)
		}
		w.eachRows("b", 99) // made after the snapshot
		mu.Lock()
		fail = false
		mu.Unlock()
		if code, m := w.call("POST", "/flow_runs/"+run+"/retry", "", "If-Match", w.etag("/flow_runs/"+run)); code != 200 {
			t.Fatalf("retry: %d %v", code, m)
		}
		if got := w.ends(run); got != fl.RunCompleted {
			t.Fatalf("%s: %v", got, w.steps(run))
		}
		var want []string
		for i := range 3 { // an item done is never sent again; a row made after the retry is made at the run's try
			if i <= p {
				want = append(want, fmt.Sprintf("%s:e:%d:mk:1", run, i))
			}
			if i >= p {
				want = append(want, fmt.Sprintf("%s:e:%d:mk:2", run, i))
			}
		}
		mu.Lock()
		defer mu.Unlock()
		if !slices.Equal(keys, want) || lists != 1 || len(w.refunds()) != 3 {
			t.Errorf("keys %v, want %v; %d reads of the list; %d refunds", keys, want, lists, len(w.refunds()))
		}
	})
}

// TestEachJoinOutputsAreReadLater: the join keeps the count and the failed (an item that ended in a refusal its step expects counts in failed); a
// later step reads both.
func TestEachJoinOutputsAreReadLater(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := eachWorld(t, mk, "10")
		w.eachRows("b", 10, 20, 30)
		again := `{"stepId":"again","operationId":"pay_refund","parameters":{"id":"$steps.mk.rid"},"expect":["action_refused"]}`
		sum := `{"stepId":"sum","when":{"field":"$steps.e.failed","eq":3},"operationId":"create_refund","requestBody":{"amount":"$steps.e.count"}}`
		run := w.eachRun(eachDef("b", itemMk+","+itemPay+","+again, sum), "k1")
		if got := w.ends(run); got != fl.RunCompleted {
			t.Fatalf("%s: %v", got, w.steps(run))
		}
		b, _ := json.Marshal(w.steps(run)["e"]["outcome"])
		if string(b) != `{"ok":{"count":3,"failed":3}}` {
			t.Errorf("the join is %s", b)
		}
		var sums int
		for _, r := range w.refunds() {
			if fmt.Sprint(r["amount"]) == "3" {
				sums++
			}
		}
		if sums != 1 || len(w.refunds()) != 4 {
			t.Errorf("%d refunds, %d of the count", len(w.refunds()), sums)
		}
	})
}

// TestEachTwoDeliveriesOneEffectPerItemSub: two runners drive the same run at once: one snapshot, and every item's refund is made once.
func TestEachTwoDeliveriesOneEffectPerItemSub(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := eachWorld(t, mk, "10")
		w.eachRows("b", 10, 20, 30)
		tuneOf(t).FlowStopped.Store(true)
		t.Cleanup(func() { tuneOf(t).FlowStopped.Store(false) })
		run := w.eachRun(eachDef("b", itemMk+","+itemPay), "k1")
		ctx := w.app.carry(t.Context())
		drive := func() error {
			return (&driver.Runner{Engine: w.app.flow, Ctx: ctx, API: w.app.engineAPI, ID: run}).Drive()
		}
		var wg sync.WaitGroup
		for range 2 {
			wg.Add(1)
			go func() { defer wg.Done(); _ = drive() }()
		}
		wg.Wait()
		_ = drive()
		if got := w.ends(run); got != fl.RunCompleted || len(w.refunds()) != 3 {
			t.Fatalf("%s: %d refunds, rows %v", got, len(w.refunds()), w.steps(run))
		}
		for _, r := range w.refunds() {
			if r["status"] != "paid" {
				t.Errorf("refund %v is not paid", r)
			}
		}
	})
}

// TestEachCancelledDeliveryThenRestartOneEffectPerItem (F4): the lease of a delivery ends in the middle of the loop (its context is cancelled when the
// refund of item 1 has landed, so the answer may be lost); the next delivery goes on from the rows: every item has one refund, paid, and a send
// repeated is under the key of its first (the stored answer), never a new one.
func TestEachCancelledDeliveryThenRestartOneEffectPerItem(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		var mu sync.Mutex
		var keys []string
		var cancelIt func()
		tap(t, func(next http.Handler, rw http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(rw, r)
			if r.Method != "POST" || r.URL.Path != "/refunds" {
				return
			}
			mu.Lock()
			defer mu.Unlock()
			keys = append(keys, r.Header.Get("Idempotency-Key"))
			if len(keys) == 2 && cancelIt != nil { // the effect of item 1 has landed
				cancelIt()
			}
		})
		w := eachWorld(t, mk, "10")
		w.eachRows("b", 10, 20, 30)
		tuneOf(t).FlowStopped.Store(true)
		t.Cleanup(func() { tuneOf(t).FlowStopped.Store(false) })
		run := w.eachRun(eachDef("b", itemMk+","+itemPay), "k1")
		lease, cancel := context.WithCancel(w.app.carry(t.Context()))
		defer cancel()
		mu.Lock()
		cancelIt = cancel
		mu.Unlock()
		_ = (&driver.Runner{Engine: w.app.flow, Ctx: lease, API: w.app.flow.Tapped(w.app.engineAPI), ID: run}).Drive()
		if got := w.run(run)["status"]; got != fl.RunRunning {
			t.Fatalf("the cancelled delivery left the run %v, want running: %v", got, w.steps(run))
		}
		if err := (&driver.Runner{Engine: w.app.flow, Ctx: w.app.carry(t.Context()), API: w.app.flow.Tapped(w.app.engineAPI), ID: run}).Drive(); err != nil {
			t.Fatalf("the next delivery: %v", err)
		}
		if got := w.ends(run); got != fl.RunCompleted || len(w.refunds()) != 3 {
			t.Fatalf("%s: %d refunds, rows %v", got, len(w.refunds()), w.steps(run))
		}
		for _, r := range w.refunds() {
			if r["status"] != "paid" {
				t.Errorf("refund %v is not paid", r)
			}
		}
		mu.Lock()
		defer mu.Unlock()
		if distinct := slices.Compact(slices.Sorted(slices.Values(keys))); len(distinct) != 3 {
			t.Errorf("the sends went under %v: three keys, one per item", keys)
		}
	})
}

// TestEachBodyWhenSkipsAnItem (F4): a body step with a `when` on the item is judged at each item: amounts 10, 20, 30 and `when $item.amount > 15`
// skip item 0 (its row is skipped) and make two refunds; the run is done.
func TestEachBodyWhenSkipsAnItem(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := eachWorld(t, mk, "10")
		w.eachRows("b", 10, 20, 30)
		mkBig := `{"stepId":"mk","when":{"field":"$item.amount","gt":15},"operationId":"create_refund","requestBody":{"amount":"$item.amount","note":"$item.note"}}`
		run := w.eachRun(eachDef("b", mkBig), "k1")
		if got := w.ends(run); got != fl.RunCompleted {
			t.Fatalf("%s: %v", got, w.steps(run))
		}
		small := slices.Index(snapAmounts(w, run), 10)
		if st := w.steps(run)[fmt.Sprintf("e:%d:mk", small)]; small < 0 || st["status"] != fl.StepSkipped {
			t.Errorf("the item of 10 (position %d): %v, want skipped", small, st)
		}
		if got := w.amounts(); !slices.Equal(got, []float64{20, 30}) {
			t.Errorf("the refunds: %v, want 20 and 30", got)
		}
	})
}

// TestEachOverTheBytesOfAValueIsAnIncident: a list that is more bytes than a JSON value may hold is the incident each_too_large, at the each, never a
// prefix and never a write the store refuses: no item runs.
func TestEachOverTheBytesOfAValueIsAnIncident(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := eachWorld(t, mk, "10")
		for range 2 {
			w.make("/big_rows", `{"batch":"x","blob":"`+strings.Repeat("a", 600000)+`"}`)
		}
		step := `{"stepId":"e","each":{"operationId":"list_big_rows","parameters":{"batch":"x"}},"steps":[` +
			`{"stepId":"mk","operationId":"create_refund","requestBody":{"amount":1,"note":"$item.blob"}}]}`
		run := w.eachRun(defOf(step), "k1")
		if got := w.ends(run); got != fl.RunIncident {
			t.Fatalf("%s: %v", got, w.steps(run))
		}
		if r := w.run(run); r["incident_code"] != fl.IncidentEachTooLarge || r["node"] != "e" {
			t.Errorf("the incident is %v at %v", r["incident_code"], r["node"])
		}
		if st := w.steps(run); len(st) != 1 || codeOf(st["e:items"]) != fl.IncidentEachTooLarge || len(w.refunds()) != 0 {
			t.Errorf("rows %v, %d refunds", st, len(w.refunds()))
		}
	})
}

// TestEachOverTheBytesOfThePlanIsAnIncident (W5-F F1, rwf-3): 16 body steps with a compensate and ids of 40 characters, in an each of 40: the plan of
// 736 items is 1,048,064 bytes and fits a JSON value, that of 737 is 1,049,488 and does not. A list of 737 (small items: the snapshot itself fits) is
// the incident each_too_large at the each at once, no item runs, and not a `driver` incident at the first compensation.
func TestEachOverTheBytesOfThePlanIsAnIncident(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := eachWorld(t, mk, "1000")
		w.eachRows("p", make([]int, 737)...)
		id := func(c string, i int) string { return fmt.Sprintf("%s%039d", c, i) }
		var body []string
		for i := range 16 {
			s := id("b", i)
			body = append(body, `{"stepId":"`+s+`","operationId":"create_refund","requestBody":{"amount":1},"outputs":{"rid":"$response.body#/id"},`+
				`"compensate":{"operationId":"delete_refund","parameters":{"id":"$steps.`+s+`.rid"}}}`)
		}
		e := id("e", 0)
		step := `{"stepId":"` + e + `","each":{"operationId":"list_each_rows","parameters":{"batch":"p"}},"steps":[` + strings.Join(body, ",") + `]}`
		run := w.eachRun(defOf(step), "k1")
		if got := w.ends(run); got != fl.RunIncident {
			t.Fatalf("%s: %v", got, w.steps(run))
		}
		if r := w.run(run); r["incident_code"] != fl.IncidentEachTooLarge || r["node"] != e {
			t.Errorf("the incident is %v at %v", r["incident_code"], r["node"])
		}
		if st := w.steps(run); len(st) != 1 || codeOf(st[e+":items"]) != fl.IncidentEachTooLarge || len(w.refunds()) != 0 {
			t.Errorf("%d rows, %d refunds: no item runs on a list whose plan is too large", len(st), len(w.refunds()))
		}
	})
}

// TestThePlanBoundCountsTheSnapshotsOfTheRun (rwf-2): the each that is being snapshotted counts its own n, an each already snapshotted its items (a
// failed or missing snapshot none), so two each steps share one plan.
func TestThePlanBoundCountsTheSnapshotsOfTheRun(t *testing.T) {
	t.Parallel()
	done := map[string]any{"status": fl.StepCompleted, "outcome": map[string]any{"ok": map[string]any{"items": []any{map[string]any{}, map[string]any{}, map[string]any{}}}}}
	rows := map[string]map[string]any{
		fl.SnapshotNode("a"): done,
		fl.SnapshotNode("b"): {"status": fl.StepFailed, "outcome": map[string]any{"no": map[string]any{"code": fl.IncidentEachTooMany}}},
	}
	items := driver.PlanItems(rows, "c", 7)
	for id, want := range map[string]int{"a": 3, "b": 0, "c": 7, "d": 0} {
		if got := items(id); got != want {
			t.Errorf("items of %s: %d, want %d", id, got, want)
		}
	}
}

// TestEachCompensationUndoesItemsLastFirst: compensate undoes the items last first, each item's steps last first, then the steps before the each; the
// undo of an item reads that item's own outputs ($steps.mk.rid), and goes under the key run:each:i:sub:undo:try.
func TestEachCompensationUndoesItemsLastFirst(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		calls, _ := tapDeletes(t, false)
		w := eachWorld(t, mk, "10")
		w.eachRows("b", 10, 20, 30)
		fid, vid := w.flow("each", defOf(reserve("a", 1), eachStep("b", itemMkU), refused(w.paidRefund())))
		w.rows(fid)
		run := w.start(fid, vid, "bob", "", "k1")
		if got := w.ends(run); got != fl.RunIncident {
			t.Fatalf("%s: %v", got, w.steps(run))
		}
		var want []undoCall
		for i := 2; i >= 0; i-- {
			want = append(want, undoCall{w.outputOf(run, fmt.Sprintf("e:%d:mk", i)), fmt.Sprintf("%s:e:%d:mk:undo:2", run, i)})
		}
		want = append(want, undoCall{w.outputOf(run, "a"), run + ":a:undo:2"})
		if code := w.move(run, "compensate"); code != 200 {
			t.Fatalf("compensate: %d", code)
		}
		w.until(run, fl.RunCompensated)
		if got := calls(); !slices.Equal(got, want) {
			t.Errorf("the undos went %v, want %v", got, want)
		}
		if plan := w.run(run)["plan"]; !reflect.DeepEqual(plan, []any{"e:2:mk", "e:1:mk", "e:0:mk", "a"}) {
			t.Errorf("the plan %v", plan)
		}
		for _, n := range []string{"a", "e:0:mk", "e:1:mk", "e:2:mk"} {
			if rows := w.stepRows(run, n); len(rows) != 1 || rows[0]["status"] != fl.StepCompensated {
				t.Errorf("step %s: %v", n, rows)
			}
		}
		if n := len(w.refunds()); n != 1 { // only the paid one that the refused step failed on
			t.Errorf("%d refunds are left: %v", n, w.refunds())
		}
	})
}

// TestAnItemUndoReadsItsOwnItem: the undo of an item's step reads that item as $item (a body made of its fields), so the three undos make the three
// amounts, last item first.
func TestAnItemUndoReadsItsOwnItem(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		var mu sync.Mutex
		var made []int
		tap(t, func(next http.Handler, rw http.ResponseWriter, r *http.Request) {
			if r.Method == "POST" && r.URL.Path == "/refunds" && strings.Contains(bodyOf(r), `"note":"undo"`) {
				var b struct{ Amount int }
				_ = json.Unmarshal([]byte(bodyOf(r)), &b)
				mu.Lock()
				made = append(made, b.Amount)
				mu.Unlock()
			}
			next.ServeHTTP(rw, r)
		})
		w := eachWorld(t, mk, "10")
		w.eachRows("b", 10, 20, 30)
		body := `{"stepId":"mk","operationId":"create_refund","requestBody":{"amount":"$item.amount","note":"$item.note"},` +
			`"compensate":{"operationId":"create_refund","requestBody":{"amount":"$item.amount","note":"undo"}}}`
		run := w.eachRun(eachDef("b", body, refused(w.paidRefund())), "k1")
		if got := w.ends(run); got != fl.RunIncident {
			t.Fatalf("%s: %v", got, w.steps(run))
		}
		if code := w.move(run, "compensate"); code != 200 {
			t.Fatalf("compensate: %d", code)
		}
		w.until(run, fl.RunCompensated)
		want := snapAmounts(w, run)
		slices.Reverse(want)
		mu.Lock()
		defer mu.Unlock()
		if !slices.Equal(made, want) {
			t.Errorf("the undos made %v, want %v", made, want)
		}
	})
}

// TestNothingToUndoSeesItemRows: a run whose only undo is in the body of an each can compensate (it is not nothing_to_undo), and a run whose each has no
// undo cannot.
func TestNothingToUndoSeesItemRows(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		_, _ = tapDeletes(t, false)
		w := eachWorld(t, mk, "10")
		w.eachRows("b", 10, 20)
		paid := w.paidRefund()
		run := w.eachRun(eachDef("b", itemMkU, refused(paid)), "k1")
		if got := w.ends(run); got != fl.RunIncident {
			t.Fatalf("%s: %v", got, w.steps(run))
		}
		if code := w.move(run, "compensate"); code != 200 {
			t.Fatalf("compensate of items that have an undo: %d", code)
		}
		w.until(run, fl.RunCompensated)
		run = w.eachRun(eachDef("b", itemMk, refused(paid)), "k2")
		if got := w.ends(run); got != fl.RunIncident {
			t.Fatalf("%s: %v", got, w.steps(run))
		}
		if code := w.move(run, "compensate"); code != 422 {
			t.Errorf("compensate of items with no undo: %d", code)
		}
	})
}

// TestPlanRefusedWhileAnItemIsUnknown: an item's step that was sent and has no answer is never left out of the plan (step_unknown), as a step of the
// run is not (compensate itself is refused first: the run is made compensating past the move's Hook here).
func TestPlanRefusedWhileAnItemIsUnknown(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		tuneOf(t).FlowPoll.Set(time.Hour) // the driver sends once on each move and then waits
		t.Cleanup(func() { tuneOf(t).FlowPoll.Set(0) })
		tap(t, func(next http.Handler, w http.ResponseWriter, r *http.Request) {
			if r.Method == "POST" && r.URL.Path == "/refunds" {
				w.WriteHeader(http.StatusServiceUnavailable) // never lands, never answers
				return
			}
			next.ServeHTTP(w, r)
		})
		w := eachWorld(t, mk, "10")
		w.eachRows("b", 10)
		run := w.eachRun(eachDef("b", itemMkU), "k1")
		eventually(t, "the item is sent and unknown", func() bool {
			rows := w.stepRows(run, "e:0:mk")
			return len(rows) == 1 && rows[0][fl.FieldSentAt] != nil
		})
		if code := w.move(run, "compensate"); code != 422 { // an item sent with no answer refuses the move first (FlowSettle)
			t.Fatalf("compensate: %d", code)
		}
		if _, err := w.pool.Exec(t.Context(), `UPDATE flow_runs SET status = 'compensating', compensation_started = true, try = 2 WHERE id = $1`, run); err != nil { // the move, past its Hook
			t.Fatal(err)
		}
		engine := w.app.carry(t.Context())
		_, h, _ := apiReq(engine, w.app.engineAPI, "GET", "/flow_runs/"+run, "")
		code, _, b := apiReq(engine, w.app.engineAPI, "PATCH", "/flow_runs/"+run, `{"planned":true}`, "If-Match", h.Get("ETag"), "Content-Type", "application/merge-patch+json")
		if code != 422 || !strings.Contains(b, "step_unknown") || w.run(run)["planned"] != false {
			t.Errorf("the plan of a run with an unknown item: %d %s", code, b)
		}
	})
}

// TestEachRetryRefusedWhileAnItemIsUnknown: an item whose send went past the window of its key is failed outcome_unknown, and retry is refused (a new
// try would send it again under a new key, with the first perhaps landed); terminate ends the run.
func TestEachRetryRefusedWhileAnItemIsUnknown(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		tuneOf(t).FlowPoll.Set(40 * time.Millisecond)
		tuneOf(t).FlowKeyWindow.Set(1500 * time.Millisecond)
		t.Cleanup(func() { tuneOf(t).FlowPoll.Set(0); tuneOf(t).FlowKeyWindow.Set(0) })
		tap(t, func(next http.Handler, w http.ResponseWriter, r *http.Request) {
			if r.Method == "POST" && r.URL.Path == "/refunds" && strings.Contains(bodyOf(r), `"amount":20`) {
				w.WriteHeader(http.StatusServiceUnavailable) // never lands, never answers
				return
			}
			next.ServeHTTP(w, r)
		})
		w := eachWorld(t, mk, "10")
		w.eachRows("b", 10, 20)
		run := w.eachRun(eachDef("b", itemMk), "k1")
		if got := w.ends(run); got != fl.RunIncident {
			t.Fatalf("%s: %v", got, w.steps(run))
		}
		p := slices.Index(snapAmounts(w, run), 20)
		if rows := w.stepRows(run, fmt.Sprintf("e:%d:mk", p)); len(rows) != 1 || rows[0]["status"] != fl.StepFailed || !strings.Contains(mustJSON(rows[0]["outcome"]), fl.IncidentOutcomeUnknown) {
			t.Fatalf("the item is not unknown: %v", rows)
		}
		code, m := w.call("POST", "/flow_runs/"+run+"/retry", "", "If-Match", w.etag("/flow_runs/"+run))
		if code != 422 || !strings.Contains(mustJSON(m), fl.IncidentOutcomeUnknown) {
			t.Errorf("retry of a run with an unknown item: %d %v", code, m)
		}
		if code := w.move(run, "terminate"); code != 200 {
			t.Errorf("terminate: %d", code)
		}
	})
}
