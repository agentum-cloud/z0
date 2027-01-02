// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/agentum-cloud/z0/internal/testdb"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	fl "github.com/agentum-cloud/z0/internal/flow"
	"github.com/agentum-cloud/z0/internal/flow/driver"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/outbox"
	"github.com/agentum-cloud/z0/pgtest"
)

// ---- flow_each ----

// The each step of the driver (laws FlowEach: snapshot_kept, snapshot_whole_or_incident, item_judged_at_send, items_in_order,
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
// send; a list of exactly the bound runs every item.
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

// TestEachOverARangeFilterIsSavedAndRuns: an each's list takes the range filters the list offers (amount_gte, amount_lt on a Filter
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

// TestEachCancelledDeliveryThenRestartOneEffectPerItem: the lease of a delivery ends in the middle of the loop (its context is cancelled when the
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

// TestEachBodyWhenSkipsAnItem: a body step with a `when` on the item is judged at each item: amounts 10, 20, 30 and `when $item.amount > 15`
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

// TestEachOverTheBytesOfThePlanIsAnIncident: 16 body steps with a compensate and ids of 40 characters, in an each of 40: the plan of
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

// ---- flow_wait ----

// The tests of the wait step (docs/flow.md, "Waiting"). The record waited for is a refund: `paidUntil` is TRUE once it is paid
// (a move, which never goes back), `noteOK` while its note says ok (which goes back and forth, for the tests of the level).
const (
	paidUntil = `{"field":"status","eq":"paid"}`
	noteOK    = `{"field":"note","eq":"ok"}`
)

// waitDef is a flow that waits for the refund of its input and then makes a refund of its own (the effect that must happen once or not at all).
func waitDef(until, timeout string) string {
	t := ""
	if timeout != "" {
		t = `,"timeout":"` + timeout + `"`
	}
	return `{"trigger":{"type":"refund.patch"},"steps":[{"stepId":"approval","wait":{"record":{"resource":"refund","id":"$input.id"},"until":` + until + t + `}},` + mkStep + `]}`
}

// quickPoll makes P of the polls 100 milliseconds for the test.
func quickPoll(t *testing.T) {
	t.Helper()
	tuneOf(t).FlowWaitPoll.Set(100 * time.Millisecond)
	t.Cleanup(func() { tuneOf(t).FlowWaitPoll.Set(0) })
}

// refund makes a refund with the body and answers its id.
func (w *flowWorld) refund(body string) string { return w.make("/refunds", body) }

// etag is the version of the record at path.
func (w *flowWorld) etag(path string) string {
	w.t.Helper()
	_, h, _ := hdo(w.t, "GET", w.base+path, "")
	return h.Get("ETag")
}

// patch merges body into the refund and fails the test when it is refused.
func (w *flowWorld) patch(id, body string) {
	w.t.Helper()
	code, _, b := hdo(w.t, "PATCH", w.base+"/refunds/"+id, body, "If-Match", w.etag("/refunds/"+id), "Content-Type", "application/merge-patch+json")
	if code != 200 {
		w.t.Fatalf("PATCH /refunds/%s %s: %d %s", id, body, code, b)
	}
}

// pay is the move that makes `paidUntil` TRUE.
func (w *flowWorld) pay(id string) {
	w.t.Helper()
	if code, _, b := hdo(w.t, "POST", w.base+"/refunds/"+id+"/pay", "", "If-Match", w.etag("/refunds/"+id)); code != 200 {
		w.t.Fatalf("pay: %d %s", code, b)
	}
}

// waitOn makes a flow of the definition (the flow may do all the refund table says), and a run of it for the refund.
func (w *flowWorld) waitOn(def, refund string) (fid, run string) {
	w.t.Helper()
	fid, vid := w.flow("approve", def)
	w.rows(fid)
	return fid, w.startIn(map[string]any{"id": refund}, fid, vid, "bob", refund, "k-"+refund)
}

// waits are the rows of flow_waits of the run.
func (w *flowWorld) waits(run string) []map[string]any {
	_, page := w.call("GET", "/flow_waits?flow_run_id="+run, "")
	items, _ := page["items"].([]any)
	var out []map[string]any
	for _, x := range items {
		out = append(out, x.(map[string]any))
	}
	return out
}

// eventually waits for f, up to pgtest.Patience.
func eventually(t *testing.T, what string, f func() bool) {
	t.Helper()
	for end := time.Now().Add(pgtest.Patience); !f(); time.Sleep(25 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("never: %s", what)
		}
	}
}

// waitUntil waits for the wall clock to reach at, for an instant of the database that the app's own clock must have passed.
func waitUntil(t *testing.T, at time.Time) {
	t.Helper()
	eventually(t, "the clock reaches "+at.Format(time.RFC3339Nano), func() bool { return !time.Now().Before(at) })
}

func (w *flowWorld) waitStatus(run string) string {
	if ws := w.waits(run); len(ws) == 1 {
		s, _ := ws[0]["status"].(string)
		return s
	}
	return ""
}

func codeOf(row map[string]any) string {
	b, _ := json.Marshal(row["outcome"])
	var o struct {
		No struct{ Code string }
	}
	_ = json.Unmarshal(b, &o)
	return o.No.Code
}

// TestMatchedAtRegistration: a record approved before the run reaches the wait is seen by the registration, in its own transaction: the wait is made
// matched, the run does not park, and the next step is made once.
func TestMatchedAtRegistration(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		rec := w.refund(`{"amount":100}`)
		w.pay(rec)
		_, run := w.waitOn(waitDef(paidUntil, "1h"), rec)
		if got := w.ends(run); got != fl.RunCompleted {
			t.Fatalf("%s: %v %v", got, w.steps(run), w.waits(run))
		}
		ws := w.waits(run)
		if len(ws) != 1 || ws[0]["status"] != fl.WaitMatched || ws[0]["wake_event_id"] != nil || ws[0]["deadline_kind"] != fl.DeadlineDuration || ws[0]["version"] != float64(1) { // version 1: made matched, never settled
			t.Errorf("the wait: %v", ws)
		}
		st := w.steps(run)
		if st["approval"]["status"] != fl.StepCompleted || st["mk"]["status"] != fl.StepCompleted {
			t.Errorf("the steps: %v", st)
		}
		if b, _ := json.Marshal(st["approval"]["outcome"]); string(b) != `{"ok":{"outcome":"matched"}}` {
			t.Errorf("the outcome of the wait: %s", b)
		}
		if n := len(w.refunds()); n != 2 { // the one waited for and the effect, once
			t.Errorf("%d refunds", n)
		}
	})
}

// TestTimeoutIsIncidentNoSend: a wait that is not matched by its deadline ends in timeout, the run is an incident (wait_timeout, kept on the row of
// the step), and what follows the wait is never sent.
func TestTimeoutIsIncidentNoSend(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		quickPoll(t)
		w := newFlowWorld(t, mk)
		rec := w.refund(`{"amount":100}`)
		_, run := w.waitOn(waitDef(paidUntil, "1s"), rec)
		if got := w.ends(run); got != fl.RunIncident {
			t.Fatalf("%s: %v %v", got, w.steps(run), w.waits(run))
		}
		st := w.steps(run)
		if w.waitStatus(run) != fl.WaitTimedOut || st["approval"]["status"] != fl.StepFailed || codeOf(st["approval"]) != fl.IncidentWaitTimeout || st["mk"] != nil {
			t.Errorf("the wait %v, the steps %v", w.waits(run), st)
		}
		if r := w.run(run); r["incident_code"] != fl.IncidentWaitTimeout || r["node"] != "approval" { // the run says why
			t.Errorf("the run says %v at %v", r["incident_code"], r["node"])
		}
		if n := len(w.refunds()); n != 1 {
			t.Errorf("%d refunds", n)
		}
	})
}

// TestUntilIsJudgedOnWhatTheRunReads: `until` reads the record as the run's get shows it. The rows hide `status` from the flow, so a refund that is
// paid already is not seen paid: the condition is undetermined, the wait goes on to its deadline and ends in timeout. With the field shown it is
// matched at once (the control), so the mask is the only difference.
func TestUntilIsJudgedOnWhatTheRunReads(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		quickPoll(t)
		for _, c := range []struct{ shown, ends string }{{`["amount","note"]`, fl.RunIncident}, {`["amount","note","status"]`, fl.RunCompleted}} {
			w := newFlowWorld(t, mk)
			fid, vid := w.flow("approve", waitDef(paidUntil, "1s"))
			who := `{"field":"$actor.id","eq":"` + fid + `"}`
			doc := tableOf(`[{"key":"people","when":{"field":"$request.kind","eq":"person"},"then":{"effect":"allow"}},` +
				`{"key":"flow-reads","when":{"all":[` + who + `,{"field":"$request.action","in":["get","list"]}]},"then":{"effect":"allow","fields":` + c.shown + `}},` +
				`{"key":"flow-writes","when":{"all":[` + who + `,{"field":"$request.action","in":["create"]}]},"then":{"effect":"allow"}}]`)
			doc["outputs"] = []any{map[string]any{"name": "effect", "values": []string{"deny", "allow"}}, map[string]any{"name": "fields", "type": "list"}}
			activateTable(t, w.app, "", Refund{}, doc)
			rec := w.refund(`{"amount":100}`)
			w.pay(rec)
			run := w.startIn(map[string]any{"id": rec}, fid, vid, "bob", rec, "k-"+rec)
			if got := w.ends(run); got != c.ends {
				t.Errorf("status shown to the flow %v: the run is %s, want %s: %v %v", c.shown, got, c.ends, w.steps(run), w.waits(run))
			}
			if c.ends == fl.RunIncident && (w.waitStatus(run) != fl.WaitTimedOut || codeOf(w.steps(run)["approval"]) != fl.IncidentWaitTimeout) {
				t.Errorf("the wait %v, the steps %v", w.waits(run), w.steps(run))
			}
		}
	})
}

// TestTimeoutOnlyIfNotTrue: an approval that commits between the timer and the settle wins: at the settle `until` is TRUE, and TRUE is matched
// whatever the clock says.
func TestTimeoutOnlyIfNotTrue(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		quickPoll(t)
		var w *flowWorld
		var rec string
		var once sync.Once
		tap(t, func(next http.Handler, wr http.ResponseWriter, r *http.Request) {
			if r.Method == "PATCH" && strings.HasPrefix(r.URL.Path, "/flow_waits/") && w != nil {
				_, ws := w.call("GET", "/flow_waits?limit=10", "")
				items, _ := ws["items"].([]any)
				if len(items) == 1 {
					d, _ := time.Parse(time.RFC3339Nano, items[0].(map[string]any)["deadline"].(string))
					if !time.Now().Before(d) {
						once.Do(func() { w.pay(rec) }) // the timer is due, the approval commits just before the settle
					}
				}
			}
			next.ServeHTTP(wr, r)
		})
		w = newFlowWorld(t, mk)
		rec = w.refund(`{"amount":100}`)
		_, run := w.waitOn(waitDef(paidUntil, "1s"), rec)
		if got := w.ends(run); got != fl.RunCompleted {
			t.Fatalf("%s: %v %v", got, w.steps(run), w.waits(run))
		}
		if w.waitStatus(run) != fl.WaitMatched || len(w.refunds()) != 2 {
			t.Errorf("the wait %v, %d refunds", w.waits(run), len(w.refunds()))
		}
	})
}

// TestLevelNotEdge: the wait is on the state of the record when it is settled, not on what was written: an approval that is taken back before the
// settle leaves the run waiting.
func TestLevelNotEdge(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		quickPoll(t)
		var closed atomic.Bool
		var past atomic.Int32 // the requests to the waits that came before the gate closed and have not ended
		open := make(chan struct{})
		tap(t, func(next http.Handler, wr http.ResponseWriter, r *http.Request) {
			if strings.HasPrefix(r.URL.Path, "/flow_waits") {
				past.Add(1) // counted before the gate is looked at, so the test that closed it and then reads 0 has seen every one past it end
				if closed.Load() {
					past.Add(-1)
					<-open
				} else {
					defer past.Add(-1)
				}
			}
			next.ServeHTTP(wr, r)
		})
		w := newFlowWorld(t, mk)
		rec := w.refund(`{"amount":100,"note":"x"}`)
		_, run := w.waitOn(waitDef(noteOK, "1h"), rec)
		eventually(t, "the wait is made", func() bool { return w.waitStatus(run) == fl.WaitWaiting })
		closed.Store(true)
		eventually(t, "the requests past the gate end", func() bool { return past.Load() == 0 })
		w.patch(rec, `{"note":"ok"}`)
		w.patch(rec, `{"note":"x"}`)
		close(open)
		w.quiet() // the deliveries the gate held have settled
		if s, _ := w.run(run)["status"].(string); s != fl.RunRunning || w.waitStatus(run) != fl.WaitWaiting || len(w.refunds()) != 1 {
			t.Fatalf("approved and taken back: the run %v, the wait %v, %d refunds", w.run(run)["status"], w.waits(run), len(w.refunds()))
		}
		w.patch(rec, `{"note":"ok"}`)
		if got := w.ends(run); got != fl.RunCompleted || len(w.refunds()) != 2 {
			t.Fatalf("%s: %v", got, w.steps(run))
		}
	})
}

// TestUndeterminedKeepsWaiting: a condition on a field that is NULL is not TRUE: the run goes on waiting, sends nothing, and the deadline ends it.
func TestUndeterminedKeepsWaiting(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		quickPoll(t)
		w := newFlowWorld(t, mk)
		rec := w.refund(`{"amount":100}`) // no note: NULL
		_, run := w.waitOn(waitDef(noteOK, "2s"), rec)
		eventually(t, "the wait is made", func() bool { return w.waitStatus(run) == fl.WaitWaiting })
		time.Sleep(700 * time.Millisecond)
		if s, _ := w.run(run)["status"].(string); s != fl.RunRunning || w.waitStatus(run) != fl.WaitWaiting {
			t.Fatalf("the run %v, the wait %v", w.run(run)["status"], w.waits(run))
		}
		if got := w.ends(run); got != fl.RunIncident || codeOf(w.steps(run)["approval"]) != fl.IncidentWaitTimeout || len(w.refunds()) != 1 {
			t.Fatalf("%s: %v", got, w.steps(run))
		}
	})
}

// TestStepRowAfterMatch: the row of the step that follows a wait is made when the wait has ended, so a wait longer than the window of the key does
// not use the window up: the send is made, lost, made again under the same key, once.
func TestStepRowAfterMatch(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		quickPoll(t)
		tuneOf(t).FlowPoll.Set(50 * time.Millisecond)
		tuneOf(t).FlowKeyWindow.Set(5 * time.Second)           // room for the second send on a slow machine
		tuneOf(t).FlowSendDeadline.Set(100 * time.Millisecond) // L = 200 ms: a send again is inside the window
		t.Cleanup(func() { tuneOf(t).FlowPoll.Set(0); tuneOf(t).FlowKeyWindow.Set(0); tuneOf(t).FlowSendDeadline.Set(0) })
		var mu sync.Mutex
		var keys []string
		lost := false
		tap(t, func(next http.Handler, wr http.ResponseWriter, r *http.Request) {
			if r.Method != "POST" || r.URL.Path != "/refunds" {
				next.ServeHTTP(wr, r)
				return
			}
			mu.Lock()
			keys = append(keys, r.Header.Get("Idempotency-Key"))
			first := !lost
			lost = true
			mu.Unlock()
			if first {
				next.ServeHTTP(httptest.NewRecorder(), r) // it lands
				wr.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			next.ServeHTTP(wr, r)
		})
		w := newFlowWorld(t, mk)
		rec := w.refund(`{"amount":100}`)
		_, run := w.waitOn(waitDef(paidUntil, "1h"), rec)
		waitUntil(t, time.Now().Add(6*time.Second)) // longer than the window of the key
		w.pay(rec)
		if got := w.ends(run); got != fl.RunCompleted {
			t.Fatalf("%s: %v", got, w.steps(run))
		}
		mu.Lock()
		defer mu.Unlock()
		// (a slow machine may lose more answers than the first: every send is of the one key)
		if len(keys) < 2 || len(slices.Compact(slices.Clone(keys))) != 1 || keys[0] != run+":mk:1" || codeOf(w.steps(run)["mk"]) == "outcome_unknown" || len(w.refunds()) != 2 {
			t.Errorf("keys %v, step %v, %d refunds", keys, w.steps(run)["mk"], len(w.refunds()))
		}
	})
}

// TestWaitSurvivesRestart: the row of the wait is the state: a second runner (another delivery of the run, as after a restart) finds it, registers
// nothing and ends without a RetryAt (the wait's own row looks at it); the approval then ends the one wait and the run goes on once.
func TestWaitSurvivesRestart(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		quickPoll(t)
		w := newFlowWorld(t, mk)
		rec := w.refund(`{"amount":100}`)
		_, run := w.waitOn(waitDef(paidUntil, "1h"), rec)
		eventually(t, "the wait is made", func() bool { return w.waitStatus(run) == fl.WaitWaiting })
		second := &driver.Runner{Engine: w.app.flow, Ctx: w.app.carry(t.Context()), API: w.app.engineAPI, ID: run}
		if err := second.Drive(); err != nil {
			t.Errorf("the second runner answered %v: a run that waits asks for no look of its own", err)
		}
		if n := len(w.waits(run)); n != 1 || len(w.steps(run)) != 0 {
			t.Fatalf("the second runner made rows: %v %v", w.waits(run), w.steps(run))
		}
		w.pay(rec)
		if got := w.ends(run); got != fl.RunCompleted || len(w.refunds()) != 2 || len(w.waits(run)) != 1 {
			t.Fatalf("%s: %v", got, w.steps(run))
		}
	})
}

// TestPollSettlesWithinP: with no wake (the lookup of the waits of a written record answers none), the wait's own row looks again within P and
// ends the wait: an end by a poll leaves wake_event_id empty. The bound is half the least P an app may set, at every race scale, so a P that is not
// the test's 300 ms (the setting's minimum of 10 s, or its default) fails.
func TestPollSettlesWithinP(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		tuneOf(t).FlowWaitPoll.Set(300 * time.Millisecond)
		t.Cleanup(func() { tuneOf(t).FlowWaitPoll.Set(0) })
		tap(t, func(next http.Handler, wr http.ResponseWriter, r *http.Request) {
			if r.Method == "GET" && r.URL.Path == "/flow_waits" && r.URL.Query().Get("record_id") != "" { // the wake's lookup
				wr.Header().Set("Content-Type", "application/json")
				_, _ = wr.Write([]byte(`{"items":[]}`))
				return
			}
			next.ServeHTTP(wr, r)
		})
		w := newFlowWorld(t, mk)
		rec := w.refund(`{"amount":100}`)
		_, run := w.waitOn(waitDef(paidUntil, "1h"), rec)
		eventually(t, "the wait is made", func() bool { return w.waitStatus(run) == fl.WaitWaiting })
		t0 := time.Now()
		w.pay(rec)
		if got := w.ends(run); got != fl.RunCompleted {
			t.Fatalf("%s: %v", got, w.steps(run))
		}
		if d := time.Since(t0); d > flowWaitPoll.Min/2 { // the wait's deadline is an hour
			t.Errorf("settled after %v, P is 300ms", d)
		}
		if ws := w.waits(run); len(ws) != 1 || ws[0]["status"] != fl.WaitMatched || ws[0]["wake_event_id"] != nil {
			t.Errorf("the wait: %v", ws)
		}
	})
}

// TestWaitDeadlineIsAbsoluteAndBounded: a wait that names no timeout gets the setting's (7 days), stored as an instant of the database's clock,
// kind duration; the setting itself cannot exceed 90 days.
func TestWaitDeadlineIsAbsoluteAndBounded(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		rec := w.refund(`{"amount":100}`)
		_, run := w.waitOn(waitDef(paidUntil, ""), rec)
		eventually(t, "the wait is made", func() bool { return w.waitStatus(run) == fl.WaitWaiting })
		d, err := time.Parse(time.RFC3339Nano, w.waits(run)[0]["deadline"].(string))
		if err != nil || time.Until(d) < 7*24*time.Hour-time.Minute || time.Until(d) > 7*24*time.Hour+time.Minute {
			t.Errorf("deadline %v (%v)", w.waits(run)[0]["deadline"], err)
		}
		if flowWaitTimeout.Max != 90*24*time.Hour || flowWaitPoll.Min != 10*time.Second || flowWaitPoll.Max != time.Hour {
			t.Errorf("bounds %v %v %v", flowWaitTimeout.Max, flowWaitPoll.Min, flowWaitPoll.Max)
		}
	})
}

// engineWait is a request to flow_waits of the wait of the run through the api of the engine's handler: the status and the body.
func (w *flowWorld) engineWait(run, method, body string) (int, string) {
	w.t.Helper()
	ws := w.waits(run)
	if len(ws) != 1 {
		w.t.Fatalf("waits %v", ws)
	}
	id := ws[0]["id"].(string)
	ctx := w.app.carry(w.t.Context())
	_, h, _ := apiReq(ctx, w.app.engineAPI, "GET", "/flow_waits/"+id, "")
	code, _, b := apiReq(ctx, w.app.engineAPI, method, "/flow_waits/"+id, body, "If-Match", h.Get("ETag"), "Content-Type", "application/merge-patch+json")
	return code, b
}

// TestSettleOnlyFromWaiting: a wait that has ended is not settled again, whatever the write says.
func TestSettleOnlyFromWaiting(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		rec := w.refund(`{"amount":100}`)
		w.pay(rec)
		_, run := w.waitOn(waitDef(paidUntil, "1h"), rec)
		if got := w.ends(run); got != fl.RunCompleted {
			t.Fatalf("%s", got)
		}
		for _, body := range []string{`{"wake_event_id":null}`, `{"status":"timed_out"}`} {
			if code, b := w.engineWait(run, "PATCH", body); code != 422 || !strings.Contains(b, "not_waiting") {
				t.Errorf("%s: %d %s", body, code, b)
			}
		}
		if w.waitStatus(run) != fl.WaitMatched {
			t.Errorf("the wait: %v", w.waits(run))
		}
	})
}

// TestLatePollAfterMatchKeepsMatched: a wait that matched stays matched: the record taken back and the deadline gone by, a late poll finds the
// wait ended, and the exit is the one.
func TestLatePollAfterMatchKeepsMatched(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		quickPoll(t)
		w := newFlowWorld(t, mk)
		rec := w.refund(`{"amount":100,"note":"x"}`)
		_, run := w.waitOn(waitDef(noteOK, "1s"), rec)
		eventually(t, "the wait is made", func() bool { return w.waitStatus(run) == fl.WaitWaiting })
		w.patch(rec, `{"note":"ok"}`)
		if got := w.ends(run); got != fl.RunCompleted {
			t.Fatalf("%s: %v", got, w.steps(run))
		}
		w.patch(rec, `{"note":"x"}`)
		waitUntil(t, w.deadlineOfWait(run).Add(100*time.Millisecond)) // past the deadline
		if code, b := w.engineWait(run, "PATCH", `{"wake_event_id":null}`); code != 422 || !strings.Contains(b, "not_waiting") {
			t.Errorf("a late settle: %d %s", code, b)
		}
		if st := w.steps(run); w.waitStatus(run) != fl.WaitMatched || st["approval"]["status"] != fl.StepCompleted || len(w.refunds()) != 2 {
			t.Errorf("the wait %v, the steps %v, %d refunds", w.waits(run), st, len(w.refunds()))
		}
	})
}

// TestRegistrationReadRefused: a run that may not read the record it waits for has no wait: the registration is refused before `until` is judged,
// the step is failed wait_read_refused, the run an incident, and nothing is sent.
func TestRegistrationReadRefused(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		rec := w.refund(`{"amount":100}`)
		w.pay(rec) // `until` is TRUE: only the refusal can stop the run
		fid, vid := w.flow("approve", waitDef(paidUntil, "1h"))
		deny := `{"key":"noread","when":{"all":[{"field":"$request.action","eq":"get"},{"field":"$actor.id","eq":"` + fid + `"}]},"then":{"effect":"deny"}}`
		activate(t, w.app, "", Refund{}, `[`+deny+`,`+refundRows(fid)[1:])
		run := w.startIn(map[string]any{"id": rec}, fid, vid, "bob", rec, "k1")
		if got := w.ends(run); got != fl.RunIncident {
			t.Fatalf("%s: %v", got, w.steps(run))
		}
		st := w.steps(run)
		if len(w.waits(run)) != 0 || st["approval"]["status"] != fl.StepFailed || codeOf(st["approval"]) != fl.IncidentWaitReadRefused || st["mk"] != nil || len(w.refunds()) != 1 {
			t.Errorf("waits %v, steps %v, %d refunds", w.waits(run), st, len(w.refunds()))
		}
	})
}

// TestReadAsRunAsksAsAllowedDoes: the read of a wait's registration (an app without WithAuth: the actor of the context) takes the principal as
// z0.Allowed does: a visitor keeps its mark, an empty actor that is no visitor reads nothing, and so does a read inside a question.
func TestReadAsRunAsksAsAllowedDoes(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name   string
		ctx    func() context.Context
		called bool
		actor  model.Actor
	}{
		{"visitor", func() context.Context { return model.WithActor(t.Context(), model.Actor{Anonymous: true}) }, true, model.Actor{Anonymous: true}},
		{"person", func() context.Context { return model.WithActor(t.Context(), model.Actor{ID: "ann"}) }, true, model.Actor{ID: "ann"}},
		{"no actor, no visitor", func() context.Context { return t.Context() }, false, model.Actor{}},
		{"an agent without a person", func() context.Context { return model.WithActor(t.Context(), model.Actor{Via: "bot"}) }, false, model.Actor{}},
		{"inside a question", func() context.Context {
			return model.WithQuestion(model.WithActor(t.Context(), model.Actor{ID: "ann"}))
		}, false, model.Actor{}},
	} {
		var got model.Actor
		called := false
		ctx := model.WithHooked(c.ctx(), &model.Hooked{Get: func(ctx context.Context, _, _ string) (map[string]any, bool, error) {
			called, got = true, model.ActorFrom(ctx)
			return map[string]any{"id": "r"}, true, nil
		}})
		_, found, err := readAsRun(ctx, "refund", "r", nil)
		if err != nil || called != c.called || found != c.called || got.ID != c.actor.ID || got.Anonymous != c.actor.Anonymous {
			t.Errorf("%s: read %v found %v actor %+v err %v, want read %v actor %+v", c.name, called, found, got, err, c.called, c.actor)
		}
	}
}

// TestWaitRecordGone: a record that is deleted while a run waits for it ends the wait gone and the run in an incident (wait_record_gone).
func TestWaitRecordGone(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		quickPoll(t)
		w := newFlowWorld(t, mk)
		rec := w.refund(`{"amount":100}`)
		_, run := w.waitOn(waitDef(paidUntil, "1h"), rec)
		eventually(t, "the wait is made", func() bool { return w.waitStatus(run) == fl.WaitWaiting })
		if code, _, b := hdo(t, "DELETE", w.base+"/refunds/"+rec, "", "If-Match", w.etag("/refunds/"+rec)); code != 204 && code != 200 {
			t.Fatalf("DELETE: %d %s", code, b)
		}
		if got := w.ends(run); got != fl.RunIncident {
			t.Fatalf("%s: %v", got, w.steps(run))
		}
		if w.waitStatus(run) != fl.WaitGone || codeOf(w.steps(run)["approval"]) != fl.IncidentWaitRecordGone {
			t.Errorf("the wait %v, the steps %v", w.waits(run), w.steps(run))
		}
	})
}

// The tests of the wake: a write of the record a run waits for wakes that run, whatever version is in force, through one row of the write's
// own; the poll of the wait's own row is the net under it, and the tests that name the wake keep P at its default of five minutes, so that only
// the wake can end a wait inside them.

// rowsFor lets a person do everything and each of the flows do what the refund table says of them: all of it.
func (w *flowWorld) rowsFor(flows ...string) {
	rows := `{"key":"people","when":{"field":"$request.kind","eq":"person"},"then":{"effect":"allow"}}`
	for i, f := range flows {
		rows += `,{"key":"flow` + string(rune('a'+i)) + `","when":{"field":"$actor.id","eq":"` + f + `"},"then":{"effect":"allow"}}`
	}
	activate(w.t, w.app, "", Refund{}, "["+rows+"]")
}

// runsOfVersion are the runs of the version.
func (w *flowWorld) runsOfVersion(version string) []map[string]any {
	_, page := w.call("GET", "/flow_runs?flow_version_id="+version, "")
	items, _ := page["items"].([]any)
	var out []map[string]any
	for _, x := range items {
		out = append(out, x.(map[string]any))
	}
	return out
}

// payQuiet is pay for a goroutine of a test: it answers the status and never stops the test.
func (w *flowWorld) payQuiet(id string) int {
	_, h, _ := hdo(w.t, "GET", w.base+"/refunds/"+id, "")
	req, _ := http.NewRequest("POST", w.base+"/refunds/"+id+"/pay", nil)
	req.Header.Set("If-Match", h.Get("ETag"))
	r, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0
	}
	_ = r.Body.Close()
	return r.StatusCode
}

// countLookups counts the waits lookups the wake makes for each record (GET /flow_waits with a record_id).
func countLookups(t *testing.T, mu *sync.Mutex, got map[string]int, then func(next http.Handler, wr http.ResponseWriter, r *http.Request)) {
	t.Helper()
	tap(t, func(next http.Handler, wr http.ResponseWriter, r *http.Request) {
		if id := r.URL.Query().Get("record_id"); r.Method == "GET" && r.URL.Path == "/flow_waits" && id != "" {
			mu.Lock()
			got[id]++
			mu.Unlock()
		}
		if then != nil {
			then(next, wr, r)
			return
		}
		next.ServeHTTP(wr, r)
	})
}

// TestNoLostWake: the record is written before, during and after the registration of the wait, by a writer and a run that start together (the
// order shifted at random), and every wait is matched, though P is five minutes: the registration reads the record and the write's Match reads
// the waits, each in its own SERIALIZABLE transaction, so one of them sees the other or the database aborts one and the retry does.
func TestNoLostWake(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		fid, vid := w.flow("approve", waitDef(paidUntil, "1h"))
		w.rows(fid)
		const n = 24
		recs, runs := make([]string, n), make([]string, n)
		var wg sync.WaitGroup
		for i := range n {
			recs[i] = w.refund(`{"amount":100}`)
			wg.Add(1)
			go func() {
				defer wg.Done()
				if i%2 == 0 {
					time.Sleep(time.Duration(i%6) * time.Millisecond)
				}
				if code := w.payQuiet(recs[i]); code != 200 {
					t.Errorf("pay %d: %d", i, code)
				}
			}()
			if i%2 == 1 {
				time.Sleep(time.Duration(i%6) * time.Millisecond)
			}
			runs[i] = w.startIn(map[string]any{"id": recs[i]}, fid, vid, "bob", recs[i], "k-"+recs[i])
		}
		wg.Wait()
		for i, run := range runs {
			if got := w.ends(run); got != fl.RunCompleted {
				t.Fatalf("run %d is %s: %v %v", i, got, w.steps(run), w.waits(run))
			}
			if s := w.waitStatus(run); s != fl.WaitMatched {
				t.Errorf("run %d: the wait is %q", i, s)
			}
		}
		if got := len(w.refunds()); got != 2*n {
			t.Errorf("%d refunds, want %d", got, 2*n)
		}
	})
}

// TestSettleOnce: the timer (the poll), the wake and the approval together, and the wake delivered again, end the wait once: one settle, one step row,
// one effect.
func TestSettleOnce(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		quickPoll(t)
		w := newFlowWorld(t, mk)
		rec := w.refund(`{"amount":100}`)
		_, run := w.waitOn(waitDef(paidUntil, "1h"), rec)
		eventually(t, "the wait is made", func() bool { return w.waitStatus(run) == fl.WaitWaiting })
		var wg sync.WaitGroup
		for range 4 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				r := &driver.Runner{Engine: w.app.flow, Ctx: w.app.carry(t.Context()), API: w.app.engineAPI, ID: run}
				for range 5 {
					_ = r.Wake(Event{ID: "redelivered", Resource: "refund", RecordID: rec})
					_ = r.Drive()
					time.Sleep(10 * time.Millisecond)
				}
			}()
		}
		w.pay(rec)
		wg.Wait()
		if got := w.ends(run); got != fl.RunCompleted {
			t.Fatalf("%s: %v", got, w.steps(run))
		}
		ws := w.waits(run)
		if len(ws) != 1 || ws[0]["status"] != fl.WaitMatched || ws[0]["version"] != float64(2) || len(w.steps(run)) != 2 || len(w.refunds()) != 2 {
			t.Errorf("the wait %v, the steps %v, %d refunds", ws, w.steps(run), len(w.refunds()))
		}
		(&driver.Runner{Engine: w.app.flow, Ctx: w.app.carry(t.Context()), API: w.app.engineAPI, ID: run}).Wake(Event{ID: "again", Resource: "refund", RecordID: rec}) //nolint:errcheck // nothing waits
		if n := len(w.refunds()); n != 2 {
			t.Errorf("a wake delivered after the end made %d refunds", n)
		}
	})
}

// TestCrashAfterSettle: the requests after the settle of the wait fail for a while: the row the settle left in its own transaction drives the run on
// once they answer, and does the next step, once.
func TestCrashAfterSettle(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		quickPoll(t)
		tuneOf(t).FlowPoll.Set(50 * time.Millisecond)
		t.Cleanup(func() { tuneOf(t).FlowPoll.Set(0) })
		var mu sync.Mutex
		settled, dead := false, 0
		tap(t, func(next http.Handler, wr http.ResponseWriter, r *http.Request) {
			mu.Lock()
			fail := settled && dead < 4
			if fail {
				dead++
			}
			mu.Unlock()
			if fail {
				wr.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			next.ServeHTTP(wr, r)
			if r.Method == "PATCH" && strings.HasPrefix(r.URL.Path, "/flow_waits/") {
				if rec, ok := wr.(*httptest.ResponseRecorder); ok && rec.Code == 200 {
					mu.Lock()
					settled = true
					mu.Unlock()
				}
			}
		})
		w := newFlowWorld(t, mk)
		rec := w.refund(`{"amount":100}`)
		_, run := w.waitOn(waitDef(paidUntil, "1h"), rec)
		eventually(t, "the wait is made", func() bool { return w.waitStatus(run) == fl.WaitWaiting })
		w.pay(rec)
		if got := w.ends(run); got != fl.RunCompleted || len(w.refunds()) != 2 || w.steps(run)["mk"]["status"] != fl.StepCompleted {
			t.Fatalf("%s: %v, %d refunds", got, w.steps(run), len(w.refunds()))
		}
		mu.Lock()
		defer mu.Unlock()
		if dead == 0 {
			t.Error("no request was made to fail: the crash was not made")
		}
	})
}

// TestStaleWakeOnLaterWait: a run waits twice for the same record in a row; a wake of the first delivered again while it waits the second settles
// the second by what the record is now: not yet, so it waits on, and the real write then ends it once.
func TestStaleWakeOnLaterWait(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		def := `{"trigger":{"type":"refund.patch"},"steps":[` +
			`{"stepId":"first","wait":{"record":{"resource":"refund","id":"$input.id"},"until":` + paidUntil + `,"timeout":"1h"}},` +
			`{"stepId":"second","wait":{"record":{"resource":"refund","id":"$input.id"},"until":{"field":"note","eq":"two"},"timeout":"1h"}},` + mkStep + `]}`
		w := newFlowWorld(t, mk)
		rec := w.refund(`{"amount":100}`)
		_, run := w.waitOn(def, rec)
		eventually(t, "the first wait is made", func() bool { return len(w.waits(run)) == 1 })
		w.pay(rec)
		eventually(t, "the second wait is made", func() bool { return len(w.waits(run)) == 2 })
		stale := &driver.Runner{Engine: w.app.flow, Ctx: w.app.carry(t.Context()), API: w.app.engineAPI, ID: run}
		_ = stale.Wake(Event{ID: "of-the-first", Resource: "refund", RecordID: rec})
		for _, x := range w.waits(run) {
			if x["node"] == "second" && (x["status"] != fl.WaitWaiting || x["version"] != float64(1)) {
				t.Fatalf("the stale wake changed the second wait: %v", x)
			}
		}
		w.patch(rec, `{"note":"two"}`)
		if got := w.ends(run); got != fl.RunCompleted || len(w.refunds()) != 2 || len(w.steps(run)) != 3 {
			t.Fatalf("%s: %v, %d refunds", got, w.steps(run), len(w.refunds()))
		}
	})
}

// TestWakeRetiredVersion: the wake does not look at which version is in force: a run of a version that was retired meanwhile wakes and ends, and the
// write that woke it starts the runs of the version in force only.
func TestWakeRetiredVersion(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		fid := w.make("/flows", `{"name":"versions","one_run_per_record":false}`)
		v1 := w.make("/flow_versions", `{"flow_id":"`+fid+`","definition":`+waitDef(paidUntil, "1h")+`}`)
		v2 := w.make("/flow_versions", `{"flow_id":"`+fid+`","definition":{"trigger":{"type":"refund.pay"},"steps":[{"stepId":"d","delay":"1h"}]}}`)
		w.rows(fid)
		rec := w.refund(`{"amount":100}`)
		w.activateVersion(v1)
		run := w.startIn(map[string]any{"id": rec}, fid, v1, "bob", rec, "k1")
		eventually(t, "the wait is made", func() bool { return w.waitStatus(run) == fl.WaitWaiting })
		w.activateVersion(v2) // v1 is retired
		w.pay(rec)
		if got := w.ends(run); got != fl.RunCompleted || len(w.refunds()) != 2 {
			t.Fatalf("%s: %v", got, w.steps(run))
		}
		eventually(t, "the run of v2", func() bool { return len(w.runsOfVersion(v2)) == 1 })
		if n := len(w.runsOfVersion(v1)); n != 1 {
			t.Errorf("%d runs of the retired version", n)
		}
	})
}

// TestWakeByAnotherFlow: the write that ends the wait is made by a run of another flow: the wake does not ask who wrote.
func TestWakeByAnotherFlow(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		rec := w.refund(`{"amount":100}`)
		f1, v1 := w.flow("waits", waitDef(paidUntil, "1h"))
		f2, v2 := w.flow("pays", defOf(payStep(rec)))
		w.rowsFor(f1, f2)
		run := w.startIn(map[string]any{"id": rec}, f1, v1, "bob", rec, "k1")
		eventually(t, "the wait is made", func() bool { return w.waitStatus(run) == fl.WaitWaiting })
		payer := w.startIn(nil, f2, v2, "bob", "", "k2")
		if got := w.ends(payer); got != fl.RunCompleted {
			t.Fatalf("the payer is %s: %v", got, w.steps(payer))
		}
		if got := w.ends(run); got != fl.RunCompleted || len(w.refunds()) != 2 {
			t.Fatalf("%s: %v", got, w.steps(run))
		}
	})
}

// TestOtherRecordNoWake: a write of a record nobody waits for leaves no wake row (no delivery looks at the waits); a write of the one waited for does.
func TestOtherRecordNoWake(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		var mu sync.Mutex
		got := map[string]int{}
		countLookups(t, &mu, got, nil)
		w := newFlowWorld(t, mk)
		rec := w.refund(`{"amount":100}`)
		other := w.refund(`{"amount":5}`)
		_, run := w.waitOn(waitDef(noteOK, "1h"), rec)
		eventually(t, "the wait is made", func() bool { return w.waitStatus(run) == fl.WaitWaiting })
		w.patch(other, `{"note":"ok"}`)
		w.patch(rec, `{"note":"x"}`)
		eventually(t, "the wake of the waited record", func() bool { mu.Lock(); defer mu.Unlock(); return got[rec] == 1 })
		time.Sleep(300 * time.Millisecond)
		mu.Lock()
		defer mu.Unlock()
		if got[other] != 0 || got[rec] != 1 {
			t.Errorf("lookups of the other record %d, of the waited one %d", got[other], got[rec])
		}
		if s, _ := w.run(run)["status"].(string); s != fl.RunRunning {
			t.Errorf("the run is %s", s)
		}
	})
}

// TestWakeRowNeverWaits: a wake that settles nothing (the record is still not what the wait wants) is delivered once and ends: it does not ask to be
// delivered again, though the retry delay is shortened to 50 ms.
func TestWakeRowNeverWaits(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		tuneOf(t).FlowPoll.Set(50 * time.Millisecond)
		old := tuneOf(t).tuneOutbox.Load()
		tune(t, func(r *outbox.Runner) { r.Poll = 20 * time.Millisecond }) // a row asked for again is delivered again within 70 ms
		t.Cleanup(func() { tuneOf(t).FlowPoll.Set(0); tuneOf(t).tuneOutbox.Store(old) })
		var mu sync.Mutex
		got := map[string]int{}
		countLookups(t, &mu, got, nil)
		w := newFlowWorld(t, mk)
		rec := w.refund(`{"amount":100,"note":"a"}`)
		_, run := w.waitOn(waitDef(noteOK, "1h"), rec)
		eventually(t, "the wait is made", func() bool { return w.waitStatus(run) == fl.WaitWaiting })
		w.patch(rec, `{"note":"b"}`)
		eventually(t, "the wake is delivered", func() bool { mu.Lock(); defer mu.Unlock(); return got[rec] >= 1 })
		w.quiet() // and not delivered again
		mu.Lock()
		defer mu.Unlock()
		if got[rec] != 1 {
			t.Errorf("the wake row was delivered %d times", got[rec])
		}
		if w.waitStatus(run) != fl.WaitWaiting {
			t.Errorf("the wait: %v", w.waits(run))
		}
	})
}

// TestTriggerAndWakeOnce: a write that starts a run of one flow and wakes a run of another does both, each once.
func TestTriggerAndWakeOnce(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		rec := w.refund(`{"amount":100}`)
		f1, v1 := w.flow("waits", waitDef(noteOK, "1h"))
		f2, v2 := w.flow("starts", `{"trigger":{"type":"refund.patch","criteria":{"field":"$input.note","eq":"ok"}},"steps":[`+mkStep+`]}`)
		w.rowsFor(f1, f2)
		w.activateVersion(v2)
		run := w.startIn(map[string]any{"id": rec}, f1, v1, "bob", rec, "k1")
		eventually(t, "the wait is made", func() bool { return w.waitStatus(run) == fl.WaitWaiting })
		w.patch(rec, `{"note":"ok"}`)
		if got := w.ends(run); got != fl.RunCompleted {
			t.Fatalf("the woken run is %s: %v", got, w.steps(run))
		}
		eventually(t, "the started run", func() bool { return len(w.runsOfVersion(v2)) == 1 && len(w.refunds()) == 3 })
		time.Sleep(500 * time.Millisecond)
		if n, r := len(w.runsOfVersion(v2)), len(w.refunds()); n != 1 || r != 3 {
			t.Errorf("%d started runs, %d refunds: want 1 and 3", n, r)
		}
	})
}

// TestEveryWriteLeavesWakeRow: three writes of the record, the first wake row still pending (the deliveries are held), leave three rows: an
// approval, its withdrawal and a second approval each have their own, none is dropped for the pending one.
func TestEveryWriteLeavesWakeRow(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		var mu sync.Mutex
		got := map[string]int{}
		var held atomic.Bool
		open := make(chan struct{})
		countLookups(t, &mu, got, func(next http.Handler, wr http.ResponseWriter, r *http.Request) {
			if held.Load() && strings.HasPrefix(r.URL.Path, "/flow_waits") {
				<-open
			}
			next.ServeHTTP(wr, r)
		})
		w := newFlowWorld(t, mk)
		rec := w.refund(`{"amount":100,"note":"x"}`)
		_, run := w.waitOn(waitDef(noteOK, "1h"), rec)
		eventually(t, "the wait is made", func() bool { return w.waitStatus(run) == fl.WaitWaiting })
		held.Store(true)
		w.patch(rec, `{"note":"ok"}`)
		w.patch(rec, `{"note":"x"}`)
		w.patch(rec, `{"note":"ok"}`)
		close(open)
		if got := w.ends(run); got != fl.RunCompleted {
			t.Fatalf("%s: %v", got, w.steps(run))
		}
		eventually(t, "three wake rows are delivered", func() bool { mu.Lock(); defer mu.Unlock(); return got[rec] == 3 }) // one for each write; a delivery that finds the wait over looks once and ends
		time.Sleep(300 * time.Millisecond)
		mu.Lock()
		defer mu.Unlock()
		if got[rec] != 3 {
			t.Errorf("%d wake rows delivered for three writes", got[rec])
		}
	})
}

// TestWakeSettleKeepsPollDeadline: a wake that settles nothing before the deadline writes nothing, and the wait's own row, which never moved, still
// ends the wait at the deadline, not P after the wake. The wake must be judged before the deadline: a machine too loaded for that in one timeout is
// given a longer one, so a late wake is never read as a fault.
func TestWakeSettleKeepsPollDeadline(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		const p = time.Minute // P: a wake that moved the wait's own row would end the wait a minute after it
		tuneOf(t).FlowWaitPoll.Set(p)
		old := tuneOf(t).tuneOutbox.Load()
		tune(t, func(r *outbox.Runner) { r.Poll = 20 * time.Millisecond })
		t.Cleanup(func() { tuneOf(t).FlowWaitPoll.Set(0); tuneOf(t).tuneOutbox.Store(old) })
		var judged atomic.Int32 // the status of the wake's write of the wait (its wake_event_id is not null); 0 until it is answered
		tap(t, func(next http.Handler, wr http.ResponseWriter, r *http.Request) {
			wake := false
			if r.Method == "PATCH" && strings.HasPrefix(r.URL.Path, "/flow_waits/") {
				b, _ := io.ReadAll(r.Body)
				r.Body = io.NopCloser(bytes.NewReader(b))
				wake = !strings.Contains(string(b), `"wake_event_id":null`)
			}
			next.ServeHTTP(wr, r)
			if rec, ok := wr.(*httptest.ResponseRecorder); ok && wake {
				judged.Store(int32(rec.Code))
			}
		})
		for _, timeout := range []time.Duration{2 * time.Second, 8 * time.Second, 20 * time.Second} {
			judged.Store(0)
			w := newFlowWorld(t, mk)
			rec := w.refund(`{"amount":100,"note":"x"}`)
			_, run := w.waitOn(waitDef(noteOK, timeout.String()), rec)
			eventually(t, "the wait is made", func() bool { return w.waitStatus(run) == fl.WaitWaiting })
			waitUntil(t, w.deadlineOfWait(run).Add(-timeout/2))
			woke := time.Now()
			w.patch(rec, `{"note":"y"}`) // a wake, before the deadline, that settles nothing
			eventually(t, "the wake is judged, or the wait ended before it", func() bool { return judged.Load() != 0 || w.waitStatus(run) != fl.WaitWaiting })
			if code := judged.Load(); code != http.StatusUnprocessableEntity { // the wake came after the deadline: it may end the wait in timeout, nothing else
				if s := w.waitStatus(run); code == http.StatusOK && s != fl.WaitTimedOut {
					t.Fatalf("a wake of a record that does not meet until ended the wait %s", s)
				}
				continue
			}
			if ws := w.waits(run); len(ws) != 1 || ws[0]["status"] != fl.WaitWaiting || ws[0]["version"] != float64(1) {
				t.Fatalf("the wake wrote to the wait: %v", ws)
			}
			if got := w.ends(run); got != fl.RunIncident || w.waitStatus(run) != fl.WaitTimedOut {
				t.Fatalf("%s: %v", got, w.waits(run))
			}
			if d := time.Since(woke); d >= p/2 {
				t.Errorf("the wait ended %v after the wake, its deadline was %v after it: the wake moved the wait's row by P", d, timeout/2)
			}
			return
		}
		t.Fatal("no wake was judged before the deadline of its wait, even of 20 s")
	})
}

// TestReadAsRunOutsideAHook: a masked read asked outside a hook (no getter on the context) is an error, and finds nothing.
func TestReadAsRunOutsideAHook(t *testing.T) {
	t.Parallel()
	if _, found, err := readAsRun(t.Context(), "refund", "r", nil); err == nil || found {
		t.Errorf("found %v, err %v", found, err)
	}
}

// ---- flow_wait_expect ----

// A wait that lists expect: ["wait_timeout"] goes on after its timeout, and the next step's `when` reads $steps.<wait>.code (docs/flow.md,
// "Waiting"): NULL when the wait matched, "wait_timeout" when it timed out.

const (
	afterTimeout = `{"stepId":"late","when":{"field":"$steps.approval.code","ne":null},"operationId":"create_refund","requestBody":{"amount":41}}`
	afterMatched = `{"stepId":"fine","when":{"field":"$steps.approval.code","eq":null},"operationId":"create_refund","requestBody":{"amount":42}}`
)

// waitExpectDef is waitDef with expect on the wait, and the two branches after it: a refund of 41 once it timed out, one of 42 once it matched.
func waitExpectDef(until, timeout string) string {
	return `{"trigger":{"type":"refund.patch"},"steps":[{"stepId":"approval","expect":["wait_timeout"],"wait":{"record":{"resource":"refund","id":"$input.id"},"until":` +
		until + `,"timeout":"` + timeout + `"}},` + afterTimeout + `,` + afterMatched + `]}`
}

// amounts are the amounts of the refunds, sorted: 100 is the record waited for, 41 and 42 the effects of the two branches.
func (w *flowWorld) amounts() []float64 {
	var out []float64
	for _, r := range w.refunds() {
		a, _ := r["amount"].(float64)
		out = append(out, a)
	}
	slices.Sort(out)
	return out
}

// TestWaitTimeoutExpectedGoesOn (Lean wait_timeout_expected_goes_on): the wait times out, its row is failed wait_timeout, the run goes on: the step
// that reads code ne null is sent, the one that reads eq null is skipped, and the run is done.
func TestWaitTimeoutExpectedGoesOn(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		quickPoll(t)
		w := newFlowWorld(t, mk)
		rec := w.refund(`{"amount":100}`)
		_, run := w.waitOn(waitExpectDef(paidUntil, "1s"), rec)
		if got := w.ends(run); got != fl.RunCompleted {
			t.Fatalf("%s: %v %v", got, w.steps(run), w.waits(run))
		}
		st := w.steps(run)
		if w.waitStatus(run) != fl.WaitTimedOut || st["approval"]["status"] != fl.StepFailed || codeOf(st["approval"]) != fl.IncidentWaitTimeout ||
			st["late"]["status"] != fl.StepCompleted || st["fine"]["status"] != fl.StepSkipped {
			t.Errorf("the wait %v, the steps %v", w.waits(run), st)
		}
		if got := w.amounts(); !slices.Equal(got, []float64{41, 100}) {
			t.Errorf("the refunds: %v", got)
		}
	})
}

// eqTimeoutDef is a wait that expects wait_timeout and a step that runs when its code is equal to "wait_timeout": a refund of 43.
func eqTimeoutDef(timeout string) string {
	return `{"trigger":{"type":"refund.patch"},"steps":[{"stepId":"approval","expect":["wait_timeout"],"wait":{"record":{"resource":"refund","id":"$input.id"},"until":` +
		paidUntil + `,"timeout":"` + timeout + `"}},` +
		`{"stepId":"late_eq","when":{"field":"$steps.approval.code","eq":"wait_timeout"},"operationId":"create_refund","requestBody":{"amount":43}}]}`
}

// TestWaitCodeEqualsWaitTimeout: after a timeout the step with `eq "wait_timeout"` runs. After a matched wait the code is NULL, and NULL eq a
// string is unknown, so the `when` is the incident when_unknown at that step, nothing sent (say `eq null` or `ne` to
// branch on a wait that may have matched).
func TestWaitCodeEqualsWaitTimeout(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		quickPoll(t)
		w := newFlowWorld(t, mk)
		rec := w.refund(`{"amount":100}`)
		_, run := w.waitOn(eqTimeoutDef("1s"), rec)
		if got := w.ends(run); got != fl.RunCompleted || w.steps(run)["late_eq"]["status"] != fl.StepCompleted || !slices.Equal(w.amounts(), []float64{43, 100}) {
			t.Errorf("after a timeout: the run is %s, the step late_eq %v, the refunds %v", got, w.steps(run)["late_eq"]["status"], w.amounts())
		}
	})
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		rec := w.refund(`{"amount":100}`)
		w.pay(rec)
		_, run := w.waitOn(eqTimeoutDef("1h"), rec)
		if got := w.ends(run); got != fl.RunIncident {
			t.Fatalf("after a matched wait: %s, the steps %v", got, w.steps(run))
		}
		if r := w.run(run); r["incident_code"] != fl.IncidentWhen || r["node"] != "late_eq" || !slices.Equal(w.amounts(), []float64{100}) {
			t.Errorf("the incident is %v at %v, the refunds %v: want when_unknown at late_eq and no refund", r["incident_code"], r["node"], w.amounts())
		}
	})
}

// TestWaitMatchedKeepsNoCode (Lean wait_matched_no_code): a matched wait that lists expect has no code: the eq null step runs, the ne null step
// is skipped.
func TestWaitMatchedKeepsNoCode(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		rec := w.refund(`{"amount":100}`)
		w.pay(rec)
		_, run := w.waitOn(waitExpectDef(paidUntil, "1h"), rec)
		if got := w.ends(run); got != fl.RunCompleted {
			t.Fatalf("%s: %v %v", got, w.steps(run), w.waits(run))
		}
		st := w.steps(run)
		if st["approval"]["status"] != fl.StepCompleted || st["late"]["status"] != fl.StepSkipped || st["fine"]["status"] != fl.StepCompleted {
			t.Errorf("the steps %v", st)
		}
		if got := w.amounts(); !slices.Equal(got, []float64{42, 100}) {
			t.Errorf("the refunds: %v", got)
		}
	})
}

// TestWaitDeadlinePastExpected: a deadline already past when the wait is made is a timeout at once, and with expect the run goes on at once.
func TestWaitDeadlinePastExpected(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := deadlineWorld(t, mk)
		def := `{"trigger":{"type":"promise.create"},"steps":[{"stepId":"approval","expect":["wait_timeout"],"wait":{"record":{"resource":"promise","id":"$input.id"},"until":` +
			noteOK + `,"deadline":"$input.promised_at"}},` + afterTimeout + `,` + afterMatched + `]}`
		_, run, _ := w.promiseRun(def, `{"note":"x","promised_at":"`+fromNow(-time.Hour)+`"}`)
		if got := w.ends(run); got != fl.RunCompleted || w.waitStatus(run) != fl.WaitTimedOut {
			t.Fatalf("the run is %s, the waits %v, the steps %v", got, w.waits(run), w.steps(run))
		}
		if st := w.steps(run); st["late"]["status"] != fl.StepCompleted || st["fine"]["status"] != fl.StepSkipped {
			t.Errorf("the steps %v", st)
		}
	})
}

// TestWaitRecordGoneStaysIncident: expect lists wait_timeout only: a record that is deleted while the run waits is still an incident, and neither
// branch is sent.
func TestWaitRecordGoneStaysIncident(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		quickPoll(t)
		w := newFlowWorld(t, mk)
		rec := w.refund(`{"amount":100}`)
		_, run := w.waitOn(waitExpectDef(paidUntil, "1h"), rec)
		eventually(t, "the wait is made", func() bool { return w.waitStatus(run) == fl.WaitWaiting })
		if code, _, b := hdo(t, "DELETE", w.base+"/refunds/"+rec, "", "If-Match", w.etag("/refunds/"+rec)); code != 204 && code != 200 {
			t.Fatalf("DELETE: %d %s", code, b)
		}
		if got := w.ends(run); got != fl.RunIncident {
			t.Fatalf("%s: %v", got, w.steps(run))
		}
		st := w.steps(run)
		if w.waitStatus(run) != fl.WaitGone || codeOf(st["approval"]) != fl.IncidentWaitRecordGone || st["late"] != nil || st["fine"] != nil {
			t.Errorf("the wait %v, the steps %v", w.waits(run), st)
		}
	})
}

// ---- flow_waitrow ----

// The tests of the wait's own row (Lean FlowWait, "What PostgreSQL and the Go must do", items 1 to 8; item 7 is kept by the tests of
// "flow_wait" above): a create that ends waiting leaves, in its own transaction, an outbox row of the wait's (tag poll), which looks at that wait
// alone and answers that wait's RetryAt or none; a settle out of waiting leaves the row that drives the run on (tag drive:<run>).

// twoWaits is a flow that waits for its refund twice: `first` until it is paid (listing wait_timeout in expect when expectFirst), then `second`
// until its note says two, each with its timeout, then makes a refund.
func twoWaits(first, second string, expectFirst bool) string {
	x := ""
	if expectFirst {
		x = `"expect":["wait_timeout"],`
	}
	return `{"trigger":{"type":"refund.patch"},"steps":[` +
		`{"stepId":"first",` + x + `"wait":{"record":{"resource":"refund","id":"$input.id"},"until":` + paidUntil + `,"timeout":"` + first + `"}},` +
		`{"stepId":"second","wait":{"record":{"resource":"refund","id":"$input.id"},"until":{"field":"note","eq":"two"},"timeout":"` + second + `"}},` +
		mkStep + `]}`
}

// waitAt is the wait of the run at the node, nil when it has none.
func (w *flowWorld) waitAt(run, node string) map[string]any {
	for _, x := range w.waits(run) {
		if x["node"] == node {
			return x
		}
	}
	return nil
}

// instantOf is the instant a member of a record holds.
func instantOf(t *testing.T, m map[string]any, k string) time.Time {
	t.Helper()
	at, err := time.Parse(time.RFC3339Nano, driver.Str(m, k))
	if err != nil {
		t.Fatalf("%s of %v: %v", k, m, err)
	}
	return at
}

type pollRow struct {
	status string
	due    time.Time
}

// pollRows are the outbox rows of the wait (handler z0_flow, tag poll), whatever their status.
func (w *flowWorld) pollRows(wait string) []pollRow {
	w.t.Helper()
	rows, err := w.pool.Query(w.t.Context(), `SELECT status, due_at FROM z0_outbox WHERE handler = $1 AND record_id = $2::uuid AND 'poll' = ANY(tags)`, fl.HandlerName, wait)
	if err != nil {
		w.t.Fatal(err)
	}
	defer rows.Close()
	var out []pollRow
	for rows.Next() {
		var r pollRow
		if err := rows.Scan(&r.status, &r.due); err != nil {
			w.t.Fatal(err)
		}
		out = append(out, r)
	}
	return out
}

// deliverPoll is one delivery of the row of the wait, as the runner makes it.
func (w *flowWorld) deliverPoll(wait string) error {
	return w.app.flow.Deliver(w.app.carry(w.t.Context()), w.app.engineAPI, Event{ID: "poll-" + wait, Resource: model.ResFlowWait, RecordID: wait, Tags: []string{"poll"}})
}

// TestPolledByOwnRegistration (Lean polled_by_own_registration, own_row_due; control run_row_loses_later_wait): with P
// at its default of five minutes, the first wait of a run is matched by a wake, and the drive that follows registers a second wait whose timeout is
// shorter than P: the second times out at its own deadline, not at a look of the run's row or of the first wait's.
func TestPolledByOwnRegistration(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		rec := w.refund(`{"amount":100}`)
		_, run := w.waitOn(twoWaits("1h", "2s", false), rec)
		eventually(t, "the first wait is made", func() bool { return len(w.waits(run)) == 1 })
		w.pay(rec)
		if got := w.ends(run); got != fl.RunIncident {
			t.Fatalf("%s: %v %v", got, w.steps(run), w.waits(run))
		}
		second := w.waitAt(run, "second")
		if second["status"] != fl.WaitTimedOut || codeOf(w.steps(run)["second"]) != fl.IncidentWaitTimeout || w.waitAt(run, "first")["status"] != fl.WaitMatched {
			t.Fatalf("the waits %v, the steps %v", w.waits(run), w.steps(run))
		}
		if late := instantOf(t, second, "updated_at").Sub(instantOf(t, second, "deadline")); late > 10*time.Second*raceScale {
			t.Errorf("the second wait timed out %v after its deadline: P is five minutes", late)
		}
	})
}

// TestTwoWaitsOwnDeadlines (item 2, the acceptance; Lean two_waits_own_deadlines): with P at five minutes, two waits of one run, each with its
// own deadline (the first lists wait_timeout in expect, so the run goes on to the second): each times out at its own deadline, seconds after it.
func TestTwoWaitsOwnDeadlines(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		rec := w.refund(`{"amount":100}`)
		_, run := w.waitOn(twoWaits("2s", "3s", true), rec)
		if got := w.ends(run); got != fl.RunIncident || codeOf(w.steps(run)["first"]) != fl.IncidentWaitTimeout || codeOf(w.steps(run)["second"]) != fl.IncidentWaitTimeout {
			t.Fatalf("%s: %v %v", got, w.steps(run), w.waits(run))
		}
		for _, node := range []string{"first", "second"} {
			x := w.waitAt(run, node)
			if late := instantOf(t, x, "updated_at").Sub(instantOf(t, x, "deadline")); x["status"] != fl.WaitTimedOut || late < 0 || late > 10*time.Second*raceScale {
				t.Errorf("the wait %s ended %v %v after its deadline: P is five minutes", node, x["status"], late)
			}
		}
	})
}

// TestRegWNoPollRow (item 3; Lean regW): a create of a wait that ends at once (matched: the record was paid before the run got there) leaves no
// row of its own; one that ends waiting leaves exactly one.
func TestRegWNoPollRow(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		paid := w.refund(`{"amount":100}`)
		w.pay(paid)
		fid, vid := w.flow("approve", waitDef(paidUntil, "1h"))
		w.rows(fid)
		at := w.startIn(map[string]any{"id": paid}, fid, vid, "bob", paid, "k-"+paid)
		if got := w.ends(at); got != fl.RunCompleted || w.waitStatus(at) != fl.WaitMatched {
			t.Fatalf("%s: %v", got, w.waits(at))
		}
		if rows := w.pollRows(w.waits(at)[0]["id"].(string)); len(rows) != 0 {
			t.Errorf("a wait made matched has rows of its own: %v", rows)
		}
		open := w.refund(`{"amount":100}`)
		later := w.startIn(map[string]any{"id": open}, fid, vid, "bob", open, "k-"+open)
		eventually(t, "the wait is made", func() bool { return w.waitStatus(later) == fl.WaitWaiting })
		if rows := w.pollRows(w.waits(later)[0]["id"].(string)); len(rows) != 1 {
			t.Errorf("a wait made waiting has %d rows of its own, want 1", len(rows))
		}
	})
}

// TestDecideWRetryAtByDeadline (item 4; Lean decideW, own_row_due): a delivery of the wait's row before its deadline, `until` FALSE, answers a
// RetryAt at or before the deadline: the deadline as the Hook stored it when the next period comes after it, else t0 + k·P (t0 the wait's
// created_at); the wait stays waiting.
func TestDecideWRetryAtByDeadline(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		tuneOf(t).FlowWaitPoll.Set(time.Hour)
		t.Cleanup(func() { tuneOf(t).FlowWaitPoll.Set(0) })
		w := newFlowWorld(t, mk)
		rec := w.refund(`{"amount":100}`)
		_, run := w.waitOn(waitDef(paidUntil, "30s"), rec)
		eventually(t, "the wait is made", func() bool { return w.waitStatus(run) == fl.WaitWaiting })
		x := w.waits(run)[0]
		id, deadline, t0 := x["id"].(string), instantOf(t, x, "deadline"), instantOf(t, x, "created_at")
		var wait *outbox.WaitError
		if err := w.deliverPoll(id); !errors.As(err, &wait) || !wait.At.Equal(deadline) {
			t.Errorf("P an hour: the delivery answered %v, want RetryAt the deadline %s", err, deadline)
		}
		tuneOf(t).FlowWaitPoll.Set(time.Second)
		if err := w.deliverPoll(id); !errors.As(err, &wait) || wait.At.After(deadline) || !wait.At.After(time.Now()) || wait.At.Sub(t0)%time.Second != 0 {
			t.Errorf("P a second: the delivery answered %v, want RetryAt a whole number of seconds after %s, ahead and not after %s", err, t0, deadline)
		}
		if w.waitStatus(run) != fl.WaitWaiting {
			t.Errorf("the wait: %v", w.waits(run))
		}
	})
}

// TestRowEnds (item 5; Lean row_ends): after a wake matches the wait, its own row ends at its next delivery, which answers no RetryAt, so no wait
// out of waiting keeps a row due.
func TestRowEnds(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		quickPoll(t)
		w := newFlowWorld(t, mk)
		rec := w.refund(`{"amount":100}`)
		_, run := w.waitOn(waitDef(paidUntil, "1h"), rec)
		eventually(t, "the wait is made", func() bool { return w.waitStatus(run) == fl.WaitWaiting })
		w.pay(rec)
		if got := w.ends(run); got != fl.RunCompleted {
			t.Fatalf("%s: %v", got, w.steps(run))
		}
		id := w.waits(run)[0]["id"].(string)
		eventually(t, "the row of the matched wait ends", func() bool {
			rows := w.pollRows(id)
			return len(rows) == 1 && rows[0].status == "delivered"
		})
		if err := w.deliverPoll(id); err != nil {
			t.Errorf("a delivery of the row of a matched wait answered %v, want none", err)
		}
	})
}

// TestPollWhilePaused (Lean FlowMoves2, a poll while paused ends and is not rescheduled): the wait's own row of a
// paused run settles nothing; before the deadline it looks at the deadline, past it once more at deadline + P (a resume while this clock is
// past the deadline and the database's is not still has that look to come: TestPollSettlesAResumeInsideTheSkew), and it ends at that look;
// the resume then settles the wait in its own drive (not matched: timeout, the incident wait_timeout).
func TestPollWhilePaused(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		tuneOf(t).FlowWaitPoll.Set(time.Hour)
		t.Cleanup(func() { tuneOf(t).FlowWaitPoll.Set(0) })
		w := newFlowWorld(t, mk)
		_, run := waiting(t, w, "5s")
		w.mustMove(run, "pause")
		x := w.waits(run)[0]
		id, deadline := x["id"].(string), instantOf(t, x, "deadline")
		var wait *outbox.WaitError
		if ahead := time.Now().Before(deadline.Add(-time.Second)); ahead {
			if err := w.deliverPoll(id); !errors.As(err, &wait) || !wait.At.Equal(deadline) {
				t.Errorf("paused, before the deadline: %v, want RetryAt the deadline %s", err, deadline)
			}
		}
		const p = 2 * time.Second
		tuneOf(t).FlowWaitPoll.Set(p) // one P past the deadline comes within the test
		waitUntil(t, deadline.Add(100*time.Millisecond))
		if err := w.deliverPoll(id); !errors.As(err, &wait) || !wait.At.Equal(deadline.Add(p)) {
			t.Errorf("paused, past the deadline by less than P: %v, want RetryAt the deadline + P, %s", err, deadline.Add(p))
		}
		waitUntil(t, deadline.Add(p+100*time.Millisecond))
		if err := w.deliverPoll(id); err != nil {
			t.Errorf("paused, one P past the deadline: %v, want the row ended", err)
		}
		if w.waitStatus(run) != fl.WaitWaiting {
			t.Fatalf("a paused run's wait was settled: %v", w.waits(run))
		}
		w.mustMove(run, "resume")
		if got := w.ends(run); got != fl.RunIncident || w.waitStatus(run) != fl.WaitTimedOut {
			t.Errorf("%s: %v", got, w.waits(run))
		}
	})
}

// TestPollSettlesAResumeInsideTheSkew (Lean FlowMoves2.resume_times_out, which needs the wait's own row still
// pending): the row of a paused run's wait, past its deadline, is due once more at deadline + P. A resume lands in between while the database's
// clock is still before the deadline (made so: the resume's drive is answered not_due, as that clock would answer it), and its drive
// leaves the wait to the row: the row's one look settles it, timeout and the incident wait_timeout, at deadline + P and not before.
func TestPollSettlesAResumeInsideTheSkew(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		const p = 2 * time.Second
		tuneOf(t).FlowWaitPoll.Set(p)
		t.Cleanup(func() { tuneOf(t).FlowWaitPoll.Set(0) })
		w := newFlowWorld(t, mk)
		_, run := waiting(t, w, "3s")
		w.mustMove(run, "pause")
		x := w.waits(run)[0]
		id, last := x["id"].(string), instantOf(t, x, "deadline").Add(p)
		var skewed atomic.Bool
		tap(t, func(next http.Handler, rw http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodPatch && r.URL.Path == "/flow_waits/"+id && skewed.CompareAndSwap(true, false) {
				rw.Header().Set("Content-Type", "application/problem+json")
				rw.WriteHeader(http.StatusUnprocessableEntity)
				_, _ = fmt.Fprintf(rw, `{"code":"invalid_record","errors":[{"field":"/status","code":%q}]}`, fl.FaultNotDue)
				return
			}
			next.ServeHTTP(rw, r)
		})
		eventually(t, "the row of the paused wait is due at deadline + P", func() bool {
			rows := w.pollRows(id)
			return len(rows) == 1 && rows[0].status == "pending" && rows[0].due.Sub(last).Abs() < time.Millisecond
		})
		skewed.Store(true)
		w.mustMove(run, "resume")
		if got := w.ends(run); got != fl.RunIncident || w.waitStatus(run) != fl.WaitTimedOut || skewed.Load() {
			t.Fatalf("%s: %v, the resume's drive met the clock behind: %v", got, w.waits(run), !skewed.Load())
		}
		if at := instantOf(t, w.waits(run)[0], "updated_at"); at.Before(last) {
			t.Errorf("the wait was settled at %s, before the look at deadline + P, %s", at, last)
		}
	})
}

// TestPollRefusedSettleIsIncident: a settle the Hook refuses for a reason no waiting mends (here the node of the wait is no
// wait step of the run's version any more, not_a_wait) makes the run an incident `driver` at the wait's node, and the delivery of the wait's row
// ends: no backoff to a dead row with no incident.
func TestPollRefusedSettleIsIncident(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := newFlowWorld(t, mk)
		_, run := waiting(t, w, "1h")
		def := `{"trigger":{"type":"refund.patch"},"steps":[{"stepId":"approval","delay":"1h"},` + mkStep + `]}`
		if _, err := testdb.Fixture(t, w.pool).Exec(t.Context(), `UPDATE flow_versions SET definition = $2::jsonb WHERE id = $1`, w.run(run)["flow_version_id"], def); err != nil { // past its Hook
			t.Fatal(err)
		}
		id := w.waits(run)[0]["id"].(string)
		eventually(t, "the delivery of the row of a wait whose settle is refused ends", func() bool {
			var again *outbox.WaitError
			err := w.deliverPoll(id)
			if err != nil && !errors.As(err, &again) {
				t.Fatalf("the delivery answered %v", err)
			}
			// the app's own delivery may have been first: the run is an incident then, this one looks again at the deadline, and it is the row that ended
			return err == nil || !slices.ContainsFunc(w.pollRows(id), func(r pollRow) bool { return r.status == "pending" })
		})
		if r := w.run(run); r["status"] != fl.RunIncident || r["incident_code"] != fl.IncidentDriver || r["node"] != "approval" {
			t.Errorf("the run: %v", r)
		}
	})
}

// TestDriveRowEachStepOnce (Lean Outbox.outbox_atomic_all, FlowWait.polled_by_own_registration with any h₂,
// FlowDecide.one_decision_per_try, two_drives_one_commits): two waits of one run, each settled by its own row, leave one drive row each, written
// with the settle; two drives of the run at once after each settle, as two deliveries, take every step once: one wait and one step row per node,
// one effect. The drives overlap by force: the first create of each round's drives (fl.WithHold, after the Hook's read) waits until the other's
// is there too, as in TestDecideBothOpenOneCommits.
func TestDriveRowEachStepOnce(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		tuneOf(t).FlowStopped.Store(true) // the handler drives nothing: the test is every drive
		t.Cleanup(func() { tuneOf(t).FlowStopped.Store(false) })
		w := newFlowWorld(t, mk)
		rec := w.refund(`{"amount":100}`)
		_, run := w.waitOn(twoWaits("1h", "1h", false), rec)
		runner := func(id string) *driver.Runner {
			return &driver.Runner{Engine: w.app.flow, Ctx: w.app.carry(t.Context()), API: w.app.engineAPI, ID: id}
		}
		drives := func() {
			both := make(chan struct{})
			var met atomic.Int32
			var wg sync.WaitGroup
			for range 2 {
				var once sync.Once
				ctx := fl.WithHold(w.app.carry(t.Context()), func() { // the drive's first create, inside its transaction, meets the other's
					once.Do(func() {
						if met.Add(1) == 2 {
							close(both)
						}
						select {
						case <-both:
						case <-time.After(pgtest.Patience):
						}
					})
				})
				wg.Go(func() {
					for range 20 { // a RetryAt (a contention, a version read again) is delivered again
						err := (&driver.Runner{Engine: w.app.flow, Ctx: ctx, API: w.app.engineAPI, ID: run}).DriveSafe()
						if !errors.As(err, new(*outbox.WaitError)) {
							if err != nil {
								t.Errorf("a drive: %v", err)
							}
							return
						}
					}
				})
			}
			wg.Wait()
			if met.Load() != 2 {
				t.Errorf("%d drives met inside a create: the drives did not overlap", met.Load())
			}
		}
		settle := func(node string) {
			id := w.waitAt(run, node)["id"].(string)
			if err := runner(id).Poll(Event{ID: "poll-" + id, Resource: model.ResFlowWait, RecordID: id, Tags: []string{"poll"}}); err != nil || w.waitAt(run, node)["status"] != fl.WaitMatched {
				t.Fatalf("the settle of %s: %v, the waits %v", node, err, w.waits(run))
			}
		}
		drives() // both register `first`: one wait, the other reads it
		w.pay(rec)
		settle("first")
		drives()
		w.patch(rec, `{"note":"two"}`)
		settle("second")
		drives()
		if r := w.run(run); r["status"] != fl.RunCompleted {
			t.Fatalf("the run: %v, the steps %v", r, w.steps(run))
		}
		var rows int
		if err := w.pool.QueryRow(t.Context(), `SELECT count(*) FROM z0_outbox WHERE handler = $1 AND $2 = ANY(tags)`, fl.HandlerName, "drive:"+run).Scan(&rows); err != nil || rows != 2 {
			t.Errorf("the drive rows of the run: %d %v, want 2", rows, err)
		}
		_, page := w.call("GET", "/flow_steps?flow_run_id="+run, "")
		if items, _ := page["items"].([]any); len(items) != 3 || len(w.waits(run)) != 2 || w.effects() != 1 {
			t.Errorf("the steps %v, the waits %v, %d effects: want one row per node and one effect", items, w.waits(run), w.effects())
		}
	})
}

// TestOwnRowMovedByNoOther (Lean polled_by_own_registration with any h₂, Eng.own): the first wait is matched by a wake and the run
// waits at the second. The delivery of the first wait's row ends that row: it answers no RetryAt (never the second wait's next look), and the
// second wait's row stays as its create and its own first look made it, due at its created_at + P.
func TestOwnRowMovedByNoOther(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		const p = 5 * time.Minute // the setting's default
		w := newFlowWorld(t, mk)
		rec := w.refund(`{"amount":100}`)
		_, run := w.waitOn(twoWaits("1h", "1h", false), rec)
		eventually(t, "the first wait is made", func() bool { return len(w.waits(run)) == 1 })
		w.pay(rec)
		var second string
		eventually(t, "the second wait's row has looked once", func() bool {
			x := w.waitAt(run, "second")
			if x == nil {
				return false
			}
			second = x["id"].(string)
			rows := w.pollRows(second)
			return len(rows) == 1 && rows[0].status == "pending" && rows[0].due.After(time.Now().Add(time.Minute))
		})
		before := w.pollRows(second)[0].due
		if d := before.Sub(instantOf(t, w.waitAt(run, "second"), "created_at").Add(p)); d < -time.Millisecond || d > time.Millisecond {
			t.Errorf("the second wait's row is due %s, %v off its created_at + P", before, d)
		}
		if err := w.deliverPoll(w.waitAt(run, "first")["id"].(string)); err != nil {
			t.Errorf("the delivery of the matched first wait's row answered %v, want none", err)
		}
		if rows := w.pollRows(second); len(rows) != 1 || rows[0].status != "pending" || !rows[0].due.Equal(before) {
			t.Errorf("the second wait's row moved: %v, was due %s", rows, before)
		}
		if x := w.waitAt(run, "second"); x["status"] != fl.WaitWaiting || x["version"] != float64(1) {
			t.Errorf("the second wait: %v", x)
		}
	})
}

// TestWaitKeyOneRowOnRetry (item 8; Lean regOk, FlowDecide's key): a create of a wait held in its transaction while a write of the record it
// reads commits is aborted by the database (40001) and made again: one wait, one row of its own.
func TestWaitKeyOneRowOnRetry(t *testing.T) {
	t.Parallel()
	onPostgres(t, func(t *testing.T, mk appMaker) {
		d := newDecideWorld(t, mk)
		run, rec := d.start()
		at := driver.StepInstant()
		g := d.race(t, run, func(r *driver.Runner) (bool, error) { return d.register(r, rec, at) },
			func(*driver.Runner) (bool, error) { d.w.patch(rec, `{"note":"x"}`); return true, nil })
		if g.tries < 2 {
			t.Fatalf("the create took %d tries: the transactions did not overlap", g.tries)
		}
		if g.secondAgain || g.secondErr != nil {
			t.Fatalf("the registration: %v %v, answered %s", g.secondAgain, g.secondErr, g.answer)
		}
		ws := d.w.waits(run)
		if len(ws) != 1 || ws[0]["status"] != fl.WaitWaiting {
			t.Fatalf("the waits: %v", ws)
		}
		if rows := d.w.pollRows(ws[0]["id"].(string)); len(rows) != 1 {
			t.Errorf("the wait has %d rows of its own, want 1", len(rows))
		}
	})
}

// A version saved before table signatures keeps the same row and version
// trace. Neither proves the declared kind of the result a later step reads.
func TestUnsignedTableAcrossWait(t *testing.T) {
	t.Parallel()
	quickPoll(t)
	boot := pgBoot(t, []Interface{Refund{}}, owned, withOpenFlowRules(), asAnnUnlessOwner, withOpenFlowRules("decision", "decision_version"))
	w, ts := boot()
	id := w.make("/decisions", `{"name":"rate"}`)
	ver := w.make("/decision_versions", `{"decision_id":"`+id+`","table":{"hit":"FIRST","outputs":[{"name":"n","type":"string"}],"default":{"n":""},"rows":[{"key":"give","then":{"n":"saved"}}]}}`)
	if code, doc := w.call("POST", "/decisions/"+id+"/activate", `{"active_version_id":"`+ver+`"}`, "If-Match", w.etag("/decisions/"+id)); code != 200 {
		t.Fatal(code, doc)
	}
	refund := w.refund(`{"amount":100}`)
	fid, run := w.waitOn(`{"trigger":{"type":"refund.patch"},"steps":[
		{"stepId":"first","operationId":"evaluate_decision","parameters":{"id":"rate"},"requestBody":{"inputs":{}},"outputs":{"old":"$response.body#/outputs/n"}},
		{"stepId":"hold","wait":{"record":{"resource":"refund","id":"$input.id"},"until":`+paidUntil+`,"timeout":"1h"}},
		{"stepId":"after","operationId":"create_refund","requestBody":{"amount":21,"note":"$steps.first.old"}}]}`, refund)
	eventually(t, "run parked after evaluate", func() bool { return w.waitStatus(run) == fl.WaitWaiting })
	vid := w.run(run)["flow_version_id"].(string)
	if code, doc := w.call("POST", "/flows/"+fid+"/activate", `{"active_version_id":"`+vid+`"}`, "If-Match", w.etag("/flows/"+fid)); code != 200 {
		t.Fatal(code, doc)
	}
	if _, err := testdb.Fixture(t, w.pool).Exec(t.Context(), `UPDATE flow_versions SET definition = definition #- '{steps,0,signature}' WHERE id = $1`, vid); err != nil {
		t.Fatal(err)
	}
	w = restarted(t, w, ts, boot)
	if code, doc := w.call("POST", "/flow_runs", `{"flow_id":"`+fid+`","record_id":"`+w.refund(`{"amount":90}`)+`"}`); code != 422 || !strings.Contains(mustJSON(doc), "missing_signature") {
		t.Errorf("manual start: %d %v", code, doc)
	}
	w.pay(refund)
	if state := w.ends(run); state != fl.RunIncident || statusOf(w, run, "first") != fl.StepCompleted || statusOf(w, run, "after") != "" {
		t.Fatalf("unsigned result after restart: %s %v", state, w.steps(run))
	}
}
