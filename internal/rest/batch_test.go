// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package rest

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/testdb"
)

type batchReply struct {
	Results []struct {
		Op     string
		Status int
		Record model.Record
	}
	Errors []struct {
		Index  int
		Status int
		Detail string
	}
	Detail string
}

// batch posts operations to the batch path of resource and decodes the answer.
func batch(h http.Handler, resource, operations string, hdr ...string) (int, batchReply, string) {
	operations = strings.ReplaceAll(operations, `{"op":`, `{"resource":"`+resource+`","op":`)
	var w = send(h, "POST", "/batch", `{"operations":[`+operations+`]}`, "Idempotency-Key", func() string {
		if len(hdr) > 0 {
			return hdr[0]
		}
		return ""
	}())
	var r batchReply
	_ = json.Unmarshal(w.Body.Bytes(), &r) // the caller reads the code and the body too
	return w.Code, r, w.Body.String()
}

func ordersWith(t *testing.T, h http.Handler) []string {
	t.Helper()
	var p page
	unmarshal(t, do(h, "GET", "/orders?limit=200", "").Body.Bytes(), &p)
	var out []string
	for _, r := range p.Items {
		out = append(out, r["number"].(string))
	}
	return out
}

func TestBatchDoesEveryOperationInOrder(t *testing.T) {
	t.Parallel()
	h := newServer(t)
	a := create(t, h, `{"number":"A"}`)
	b := create(t, h, `{"number":"B"}`)
	c := create(t, h, `{"number":"C"}`)
	code, r, body := batch(h, "orders", fmt.Sprintf(`
		{"op":"create","body":{"number":"N","total":1}},
		{"op":"update","id":%q,"body":{"number":"A2"}},
		{"op":"patch","id":%q,"if_match":1,"body":{"total":9}},
		{"op":"delete","id":%q},
		{"op":"create","body":{"number":"M"}}`, a, b, c))
	if code != 200 || len(r.Results) != 5 {
		t.Fatalf("%d %s", code, body)
	}
	wantOps := []string{"create", "update", "patch", "delete", "create"}
	wantStatus := []int{201, 200, 200, 204, 201}
	for i, res := range r.Results {
		if res.Op != wantOps[i] || res.Status != wantStatus[i] {
			t.Errorf("result %d: %s %d, want %s %d", i, res.Op, res.Status, wantOps[i], wantStatus[i])
		}
		if (res.Record == nil) != (wantStatus[i] == 204) {
			t.Errorf("result %d: record %v", i, res.Record)
		}
	}
	if got := strings.Join(ordersWith(t, h), " "); got != "A2 B N M" {
		t.Errorf("after the batch: %s", got)
	}
	if g := do(h, "GET", "/orders/"+b, ""); !strings.Contains(g.Body.String(), `"total":9`) || g.Header().Get("ETag") != `"2"` {
		t.Errorf("the patched record: %s %q", g.Body, g.Header().Get("ETag"))
	}
	if g := do(h, "GET", "/orders/"+c, ""); g.Code != 404 {
		t.Errorf("the deleted record: %d", g.Code)
	}
}

func TestBatchOperationsSeeEachOther(t *testing.T) {
	t.Parallel()
	h := newServer(t)
	id := create(t, h, `{"number":"A"}`)
	// the same record changed twice in one batch: versions follow, and a restore undoes a delete
	code, r, body := batch(h, "orders", fmt.Sprintf(`
		{"op":"update","id":%q,"body":{"number":"A2"}},
		{"op":"patch","id":%q,"if_match":2,"body":{"total":3}},
		{"op":"delete","id":%q,"if_match":3},
		{"op":"restore","id":%q,"if_match":4},
		{"op":"restore","id":%q}`, id, id, id, id, id))
	if code != 200 {
		t.Fatalf("%d %s", code, body)
	}
	if v := r.Results[3].Record["version"]; v != float64(5) {
		t.Errorf("the version after update, patch, delete and restore: %v, want 5", v)
	}
	if g := do(h, "GET", "/orders/"+id, ""); g.Code != 200 || !strings.Contains(g.Body.String(), `"A2"`) || g.Header().Get("ETag") != `"5"` {
		t.Errorf("the record: %d %s %q", g.Code, g.Body, g.Header().Get("ETag"))
	}
}

// TestBatchIsAtomic: one operation that fails leaves no trace of the others.
func TestBatchIsAtomic(t *testing.T) {
	t.Parallel()
	h := newServer(t)
	id := create(t, h, `{"number":"A"}`)
	missing := "00000000-0000-4000-8000-000000000000"
	for name, c := range map[string]struct {
		ops    string
		status int
		index  int
	}{
		"a record that is not there": {fmt.Sprintf(`{"op":"create","body":{"number":"N"}},{"op":"update","id":%q,"body":{"number":"X"}},{"op":"patch","id":%q,"body":{"total":1}}`, id, missing), 404, 2},
		"a stale version":            {fmt.Sprintf(`{"op":"create","body":{"number":"N"}},{"op":"patch","id":%q,"if_match":7,"body":{"total":1}}`, id), 412, 1},
		"a delete of nothing":        {fmt.Sprintf(`{"op":"update","id":%q,"body":{"number":"X"}},{"op":"delete","id":%q}`, id, missing), 404, 1},
	} {
		code, r, body := batch(h, "orders", c.ops)
		if code != c.status || len(r.Errors) != 1 || r.Errors[0].Index != c.index || r.Errors[0].Status != c.status {
			t.Errorf("%s: %d %s", name, code, body)
		}
		if got := strings.Join(ordersWith(t, h), " "); got != "A" {
			t.Errorf("%s left traces: %s", name, got)
		}
		if g := do(h, "GET", "/orders/"+id, ""); g.Header().Get("ETag") != `"1"` {
			t.Errorf("%s changed the record: %q", name, g.Header().Get("ETag"))
		}
	}
}

func TestBatchNamesEveryInvalidOperation(t *testing.T) {
	t.Parallel()
	h := newServer(t)
	id := create(t, h, `{"number":"A"}`)
	code, r, body := batch(h, "orders", fmt.Sprintf(`
		{"op":"create","body":{"number":"N"}},
		{"op":"create","body":{"total":1}},
		{"op":"update","id":%q,"body":{"number":"X","extra":1}},
		{"op":"patch","id":"nope","body":{}},
		{"op":"fly"},
		{"op":"delete","id":%q,"body":{}},
		{"op":"create","id":%q,"body":{"number":"Y"}},
		{"op":"update","id":%q},
		{"op":"delete","id":%q,"if_match":0},
		{"op":"create","body":{"number":"Z"},"if_match":1},
		{"op":"create","body":{"number":"W"},"more":1},
		7`, id, id, id, id, id))
	if code != 400 {
		t.Fatalf("%d %s", code, body)
	}
	var indexes []int
	for _, e := range r.Errors {
		indexes = append(indexes, e.Index)
		if e.Status != 400 || e.Detail == "" {
			t.Errorf("error %+v", e)
		}
	}
	if fmt.Sprint(indexes) != "[1 2 3 4 5 6 7 8 9 10 11]" { // all but the first
		t.Errorf("operations at fault: %v in %s", indexes, body)
	}
	if got := strings.Join(ordersWith(t, h), " "); got != "A" {
		t.Errorf("an invalid batch wrote: %s", got)
	}
}

func TestBatchRequestShape(t *testing.T) {
	t.Parallel()
	h := newServer(t)
	many := strings.TrimSuffix(strings.Repeat(`{"op":"create","body":{"number":"N"}},`, model.MaxBatch+1), ",")
	for name, c := range map[string]string{
		"no operations":     `{"operations":[]}`,
		"too many":          `{"operations":[` + many + `]}`,
		"not a list":        `{"operations":{}}`,
		"missing":           `{}`,
		"another member":    `{"operations":[{"op":"create","body":{"number":"N"}}],"atomic":false}`,
		"not an object":     `[]`,
		"nothing":           ``,
		"trailing data":     `{"operations":[{"op":"create","body":{"number":"N"}}]} {}`,
		"an id that is not": `{"operations":[{"op":"delete","id":"1"}]}`,
	} {
		if w := withType(h, "POST", "/batch", c, "application/json"); w.Code != 400 {
			t.Errorf("%s: want 400, got %d %s", name, w.Code, w.Body)
		}
	}
	if w := withType(h, "POST", "/batch", `{"operations":[]}`, "text/plain"); w.Code != 415 {
		t.Errorf("a batch that is not JSON: %d", w.Code)
	}
	exactly := strings.TrimSuffix(strings.Repeat(`{"op":"create","body":{"number":"N"}},`, model.MaxBatch), ",")
	if code, r, _ := batch(h, "orders", exactly); code != 200 || len(r.Results) != model.MaxBatch {
		t.Errorf("%d operations: %d", model.MaxBatch, code)
	}
}

func TestBatchKeepsUniqueFields(t *testing.T) {
	t.Parallel()
	h := productServer(t)
	post := func(ops string) (int, batchReply, string) { return batch(h, "products", ops) }
	one := func(name, sku string) string {
		return fmt.Sprintf(`{"op":"create","body":{"name":%q,"price":1,"listed_at":"2026-11-01T08:00:00Z","sku":%q}}`, name, sku)
	}
	before := len(get(t, h, "limit=200").Items)
	// two creates of one sku inside the batch
	code, r, body := post(one("x", "S1") + "," + one("y", "S1"))
	if code != 409 || len(r.Errors) != 1 || r.Errors[0].Index != 1 || !strings.Contains(r.Detail, "sku") {
		t.Errorf("a clash inside a batch: %d %s", code, body)
	}
	if len(get(t, h, "limit=200").Items) != before {
		t.Error("the first of the two stayed")
	}
	// one that clashes with a record already there
	if code, _, _ := post(one("x", "S2")); code != 200 {
		t.Fatal(code)
	}
	if code, r, _ := post(one("a", "S3") + "," + one("b", "S2")); code != 409 || r.Errors[0].Index != 1 {
		t.Errorf("a clash with a record: %d %+v", code, r.Errors)
	}
	// a delete frees the value for a create later in the same batch
	id := get(t, h, "name=x").Items[0]["id"].(string)
	if code, _, body := post(fmt.Sprintf(`{"op":"delete","id":%q},`, id) + one("z", "S2")); code != 200 {
		t.Errorf("a delete and a create of the freed value: %d %s", code, body)
	}
}

func TestBatchWithAnIdempotencyKey(t *testing.T) {
	t.Parallel()
	h := newServer(t)
	ops := `{"op":"create","body":{"number":"A"}},{"op":"create","body":{"number":"B"}}`
	code1, r1, body1 := batch(h, "orders", ops, "bk")
	code2, r2, body2 := batch(h, "orders", ops, "bk")
	if code1 != 200 || code2 != 200 || body1 != body2 || len(r1.Results) != 2 || len(r2.Results) != 2 {
		t.Fatalf("replay: %d %d\n%s\n%s", code1, code2, body1, body2)
	}
	if got := strings.Join(ordersWith(t, h), " "); got != "A B" {
		t.Errorf("a replayed batch wrote again: %s", got)
	}
	if code, _, _ := batch(h, "orders", `{"op":"create","body":{"number":"C"}}`, "bk"); code != 422 {
		t.Errorf("the key with another batch: %d", code)
	}
	// a batch that fails keeps no key
	if code, _, _ := batch(h, "orders", `{"op":"create","body":{"number":"D"}},{"op":"delete","id":"00000000-0000-4000-8000-000000000000"}`, "bk2"); code != 404 {
		t.Fatal(code)
	}
	if code, _, _ := batch(h, "orders", `{"op":"create","body":{"number":"D"}}`, "bk2"); code != 200 {
		t.Errorf("the key of a failed batch, used again: %d", code)
	}
}

func TestBatchAtTheSameTimeAppliesOne(t *testing.T) {
	t.Parallel()
	h := newServer(t)
	id := create(t, h, `{"number":"A"}`)
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			code, _, body := batch(h, "orders", fmt.Sprintf(`{"op":"patch","id":%q,"if_match":1,"body":{"total":%d}},{"op":"create","body":{"number":"N%d"}}`, id, i, i))
			if code != 200 && code != 412 {
				t.Errorf("%d %s", code, body)
			}
		})
	}
	wg.Wait()
	if n := len(ordersWith(t, h)); n != 2 { // one batch won; the others were refused whole, creates too
		t.Errorf("%d records, want 2", n)
	}
	if g := do(h, "GET", "/orders/"+id, ""); g.Header().Get("ETag") != `"2"` {
		t.Errorf("version %q, want one batch", g.Header().Get("ETag"))
	}
}

func TestSpecDocumentsTheBatch(t *testing.T) {
	t.Parallel()
	raw, _ := OpenAPI([]model.Resource{order})
	var spec struct {
		Paths map[string]map[string]json.RawMessage
	}
	unmarshal(t, raw, &spec)
	op := string(spec.Paths["/batch"]["post"])
	for _, want := range []string{`"batch"`, `"orders"`, `"order_create"`, `"oneOf"`, `"maxItems": 100`, `"Idempotency-Key"`, `"errors"`, `"415"`, `"422"`, `"412"`, `"order_patch"`} {
		if !strings.Contains(op, want) && !strings.Contains(string(raw), want) {
			t.Errorf("the batch path lacks %s", want)
		}
	}
	for _, kind := range []string{"create", "update", "patch", "delete", "restore"} {
		if !strings.Contains(op, `"const": "`+kind+`"`) {
			t.Errorf("no variant for %s", kind)
		}
	}
}

// TestOnlyARecordHasAnETag: the answer of a batch is no record, so it has no version to tag.
func TestOnlyARecordHasAnETag(t *testing.T) {
	t.Parallel()
	h := newServer(t)
	w := withType(h, "POST", "/batch", `{"operations":[{"resource":"orders","op":"create","body":{"number":"E1"}}]}`, "application/json")
	if w.Code != 200 || len(w.Header().Values("ETag")) != 0 {
		t.Errorf("batch: %d, ETag %q", w.Code, w.Header().Get("ETag"))
	}
	if w := do(h, "POST", "/orders", `{"number":"E2"}`); w.Header().Get("ETag") != `"1"` {
		t.Errorf("create: ETag %q", w.Header().Get("ETag"))
	}
}

// A batch operation that changes a record names its version, as a write alone
// does; the answer says which operations did not, and nothing was done.
func TestBatchOperationsNeedIfMatch(t *testing.T) {
	t.Parallel()
	h := newServer(t)
	id := create(t, h, `{"number":"A"}`)
	ops := fmt.Sprintf(`{"operations":[{"resource":"orders","op":"create","body":{"number":"B"}},{"resource":"orders","op":"update","id":%[1]q,"body":{"number":"A2"}},{"resource":"orders","op":"patch","id":%[1]q,"body":{"total":1}},{"resource":"orders","op":"delete","id":%[1]q},{"resource":"orders","op":"restore","id":%[1]q}]}`, id)
	w := send(h, "POST", "/batch", ops, "If-Match", "") // sent as it is, not completed by the test
	var r struct {
		Errors []struct {
			Index, Status int
			Code, Detail  string
		}
	}
	unmarshal(t, w.Body.Bytes(), &r)
	if w.Code != 400 || len(r.Errors) != 4 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	for i, e := range r.Errors {
		if e.Index != i+1 || e.Status != 428 || e.Code != model.CodePreconditionRequired || !strings.Contains(e.Detail, "no option turns this off: read the record, send its version as if_match") {
			t.Errorf("item %d: %+v", i, e)
		}
	}
	if got := strings.Join(ordersWith(t, h), " "); got != "A" {
		t.Errorf("nothing was done, but the orders are %s", got)
	}
}

// Item 0 of a batch is stamped exactly At, and item i At plus i microseconds.
func TestBatchStampsItemIAtPlusIMicroseconds(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 1, 2, 3, 4, 5, 123456000, time.UTC)
	var res model.Record
	err := testdb.NewStore(t, order).Do(context.Background(), func(tx model.Tx) (err error) {
		var ops []batchOp // operations(order)[1] is the create
		for _, n := range []string{"A", "B", "C"} {
			ops = append(ops, batchOp{r: order, row: operations(order)[1], body: model.Record{"number": n}})
		}
		res, _, err = runBatch(context.Background(), tx, ops, model.Stamp{At: at, By: "u"})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	for i, r := range res["results"].([]any) {
		want := model.TimeText(at.Add(time.Duration(i) * time.Microsecond))
		if got := r.(map[string]any)["record"].(model.Record)["updated_at"]; got != want {
			t.Errorf("item %d: updated_at %v, want %v", i, got, want)
		}
	}
}
