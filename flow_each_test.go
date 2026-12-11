// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	fl "github.com/agentum-cloud/z0/internal/flow"
)

// The each step of the driver (18.57; laws FlowEach: snapshot_kept, snapshot_whole_or_incident, item_judged_at_send, items_in_order,
// completed_item_paid_once, completed_never_resent). The list is the each rows of a batch; each item makes a refund (mk) and pays it (pay).

// EachRow is a record of the list an each runs over.
type EachRow struct{ Schema }

func (EachRow) Fields() []Field {
	return []Field{String("batch").MaxLen(10).Filter(), Int("amount").Min(0), String("note").MaxLen(20)}
}

func init() { rowsOf[reflect.TypeOf(EachRow{})] = "[" + allowRow + "]" }

const (
	itemMk  = `{"stepId":"mk","operationId":"create_refund","requestBody":{"amount":"$item.amount","note":"$item.note"},"outputs":{"rid":"$response.body#/id"}}`
	itemPay = `{"stepId":"pay","operationId":"pay_refund","parameters":{"id":"$steps.mk.rid"}}`
)

// eachWorld is a flowWorld with the each rows, where an each runs over at most most records.
func eachWorld(t *testing.T, mk appMaker, most string) *flowWorld {
	t.Helper()
	return worldOf(t, mk, []Interface{Refund{}, EachRow{}}, owned, withOpenFlowRules(), asAnnUnlessOwner, WithSettings(sMax), withSource(map[string]string{"z0.flow.each_max": most}))
}

func (w *flowWorld) eachRows(batch string, amounts ...int) {
	w.t.Helper()
	for i, a := range amounts {
		w.make("/each_rows", fmt.Sprintf(`{"batch":%q,"amount":%d,"note":"n%d"}`, batch, a, i))
	}
}

// eachDef is a definition of the each "e" over the each rows of a batch, with the steps after it.
func eachDef(batch, body string, after ...string) string {
	each := `{"stepId":"e","each":{"operationId":"list_each_rows","parameters":{"batch":"` + batch + `"}},"steps":[` + body + `]}`
	return defOf(append([]string{each}, after...)...)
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
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := eachWorld(t, mk, "3")
		w.eachRows("big", 1, 2, 3, 4)
		w.eachRows("fit", 1, 2, 3)
		run := w.eachRun(eachDef("big", itemMk+","+itemPay), "k1")
		if got := w.ends(run); got != fl.RunIncident {
			t.Fatalf("%s: %v", got, w.steps(run))
		}
		if r := w.run(run); r["why"] != fl.IncidentEachTooMany || r["node"] != "e" {
			t.Errorf("the incident is %v at %v", r["why"], r["node"])
		}
		if st := w.steps(run); len(st) != 1 || codeOf(st["e:items"]) != fl.IncidentEachTooMany || len(w.refunds()) != 0 {
			t.Errorf("rows %v, %d refunds: no item runs on a list that is too long", st, len(w.refunds()))
		}
		run = w.eachRun(eachDef("fit", itemMk+","+itemPay), "k2")
		if got := w.ends(run); got != fl.RunDone || len(w.refunds()) != 3 {
			t.Errorf("%s: %d refunds, rows %v", got, len(w.refunds()), w.steps(run))
		}
	})
}

// TestEachRunsOneItemAtATimeInOrder: the requests of the items are made in the order of the snapshot, the steps of one item before the next item.
func TestEachRunsOneItemAtATimeInOrder(t *testing.T) {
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
		if got := w.ends(run); got != fl.RunDone {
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

// TestEachItemsAreJudgedEachAtItsOwnSend: a row that denies the payment of one item's refund only: the items before it ran, the run is an incident at
// that item's step with not_allowed, and the items after it never ran.
func TestEachItemsAreJudgedEachAtItsOwnSend(t *testing.T) {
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
		if r := w.run(run); r["why"] != fl.CallNotAllowed || r["node"] != fmt.Sprintf("e:%d:pay", p) {
			t.Errorf("the incident is %v at %v, item %d", r["why"], r["node"], p)
		}
		if n := len(w.refunds()); n != p+1 {
			t.Errorf("%d refunds, want %d: the items before the refused one and its own", n, p+1)
		}
	})
}

// TestEachRetryResumesAtTheFailedItem: the vendor refuses item 1's refund. The list is read once, for the run and for its retry (a chit made since is
// not in it); the items done are never sent again; the failed one goes under the key of the next try, by its position: run:each:i:sub:try.
func TestEachRetryResumesAtTheFailedItem(t *testing.T) {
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
		if r := w.run(run); r["why"] != "invalid_record" || r["node"] != fmt.Sprintf("e:%d:mk", p) || len(w.refunds()) != p {
			t.Fatalf("incident %v at %v, %d refunds, item %d", r["why"], r["node"], len(w.refunds()), p)
		}
		w.eachRows("b", 99) // made after the snapshot
		mu.Lock()
		fail = false
		mu.Unlock()
		if code, m := w.call("POST", "/flow_runs/"+run+"/retry", "", "If-Match", w.etag("/flow_runs/"+run)); code != 200 {
			t.Fatalf("retry: %d %v", code, m)
		}
		if got := w.ends(run); got != fl.RunDone {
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
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := eachWorld(t, mk, "10")
		w.eachRows("b", 10, 20, 30)
		again := `{"stepId":"again","operationId":"pay_refund","parameters":{"id":"$steps.mk.rid"},"expect":["action_refused"]}`
		sum := `{"stepId":"sum","when":{"field":"$steps.e.failed","eq":3},"operationId":"create_refund","requestBody":{"amount":"$steps.e.count"}}`
		run := w.eachRun(eachDef("b", itemMk+","+itemPay+","+again, sum), "k1")
		if got := w.ends(run); got != fl.RunDone {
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
	onPostgres(t, func(t *testing.T, mk appMaker) {
		w := eachWorld(t, mk, "10")
		w.eachRows("b", 10, 20, 30)
		flowStopped.Store(true)
		t.Cleanup(func() { flowStopped.Store(false) })
		run := w.eachRun(eachDef("b", itemMk+","+itemPay), "k1")
		ctx := w.app.carry(t.Context())
		drive := func() error { return (&flowRunner{e: w.app.flow, ctx: ctx, api: w.app.engineAPI, id: run}).drive() }
		var wg sync.WaitGroup
		for range 2 {
			wg.Add(1)
			go func() { defer wg.Done(); _ = drive() }()
		}
		wg.Wait()
		_ = drive()
		if got := w.ends(run); got != fl.RunDone || len(w.refunds()) != 3 {
			t.Fatalf("%s: %d refunds, rows %v", got, len(w.refunds()), w.steps(run))
		}
		for _, r := range w.refunds() {
			if r["status"] != "paid" {
				t.Errorf("refund %v is not paid", r)
			}
		}
	})
}
