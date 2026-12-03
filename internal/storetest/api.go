// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package storetest

import (
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/rest"
)

// RunAPI runs the API tests: a rest.Handler over the Store that mk returns, driven
// over HTTP. The rules under test are z0's own; what they prove here is that the
// Store gives them the transactions they rely on.
func RunAPI(t *testing.T, mk func(t *testing.T, rs []model.Resource) model.Store) {
	t.Run("JSON", func(t *testing.T) { runAPIJSON(t, mk) })
	for name, fn := range map[string]func(*testing.T, http.Handler){
		"SystemFields":    apiSystemFields,
		"ClientID":        apiClientID,
		"IfMatch":         apiIfMatch,
		"SoftDelete":      apiSoftDelete,
		"Unique":          apiUnique,
		"ConcurrentPatch": apiConcurrentPatch,
		"ContendedPatch":  apiContendedPatch,
		"Idempotency":     apiIdempotency,
		"Batch":           apiBatch,
		"SameAnswers":     apiSameAnswers,
		"Hypermedia":      apiHypermedia,
		"References":      apiReferences,
		"Text":            apiText,
	} {
		t.Run(name, func(t *testing.T) {
			rs := Resources()
			h, err := rest.Handler(rs, mk(t, rs))
			if err != nil {
				t.Fatal(err)
			}
			fn(t, versioned(h))
		})
	}
}

// apiJSON: a PATCH merges inside a JSON field as RFC 7396 says (a null member is deleted, an object merges recursively, an array or a
// scalar replaces), and a merge that ends past the caps is refused with the faults of a write. The same on every Store.
func apiJSON(t *testing.T, h http.Handler) {
	r := mustCreate(t, h, "sheets", `{"name":"a","data":{"a":{"x":1,"y":2},"list":[1,2],"keep":true}}`)
	path := "/sheets/" + r.rec["id"].(string)
	patch := func(body string) reply { return call(h, "PATCH", path, body) }
	if p := patch(`{"data":{"a":{"y":null,"z":3.50},"list":[9]}}`); p.code != 200 || !strings.Contains(p.body, `"data":{"a":{"x":1,"z":3.50},"keep":true,"list":[9]}`) {
		t.Errorf("a merge inside the value: %d %s", p.code, p.body)
	}
	if g := call(h, "GET", path, ""); !strings.Contains(g.body, `"data":{"a":{"x":1,"z":3.50},"keep":true,"list":[9]}`) {
		t.Errorf("the merged value is stored: %s", g.body)
	}
	if p := patch(`{"data":5}`); p.code != 200 || !strings.Contains(p.body, `"data":5`) {
		t.Errorf("a scalar replaces: %d %s", p.code, p.body)
	}
	if p := patch(`{"data":{"a":[1]}}`); p.code != 200 || !strings.Contains(p.body, `"data":{"a":[1]}`) {
		t.Errorf("an object replaces a scalar: %d %s", p.code, p.body)
	}
	deep := strings.Repeat(`{"d":`, 64) + `1` + strings.Repeat(`}`, 64) // 64 objects under the root object: level 65
	if p := patch(`{"data":{"n":` + deep + `}}`); p.code != 400 || !strings.Contains(p.body, `"too_deep"`) {
		t.Errorf("a merge that ends past 64 levels: %d %.200s", p.code, p.body)
	}
	if p := patch(`{"data":null}`); p.code != 200 || strings.Contains(p.body, `"data"`) {
		t.Errorf("null removes the value: %d %s", p.code, p.body)
	}
}

// runAPIJSON is RunAPI's test of a JSON field, on a resource of its own.
func runAPIJSON(t *testing.T, mk func(t *testing.T, rs []model.Resource) model.Store) {
	rs := []model.Resource{{Name: "sheet", Plural: "sheets", Fields: []model.Field{
		{Name: "name", Type: model.String, MaxLength: 20}, {Name: "data", Type: model.JSON, Optional: true}}}}
	h, err := rest.Handler(rs, mk(t, rs))
	if err != nil {
		t.Fatal(err)
	}
	apiJSON(t, versioned(h))
}

// Post sends a JSON body to the API over s and returns the status and the body of the answer.
func Post(rs []model.Resource, s model.Store, path, body string) (code int, answer string, err error) {
	h, err := rest.Handler(rs, s)
	if err != nil {
		return 0, "", err
	}
	r := call(h, "POST", path, body)
	return r.code, r.body, nil
}

// versioned wraps h so that a write that names no version names the current one:
// the checks that are not about If-Match need not carry it. A request that sets
// the header itself, even to "", is passed on as it is.
// internal/rest/autoversion_test.go has a larger one (it also versions a batch; it cannot import this package): change the two together.
func versioned(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		path := strings.TrimSuffix(req.URL.Path, "/restore")
		if _, own := req.Header["If-Match"]; !own && (req.Method == "PUT" || req.Method == "PATCH" || req.Method == "DELETE" || path != req.URL.Path) {
			version := int64(1) // a record that is not there still reaches its 404
			g := call(h, "GET", path, "")
			if g.code != 200 { // a deleted record is among the listed ones
				g = call(h, "GET", path[:strings.LastIndex(path, "/")]+"?include_deleted=true&limit=200", "")
				for _, it := range anyItems(g.rec) {
					if it["id"] == path[strings.LastIndex(path, "/")+1:] {
						g.rec = it
					}
				}
			}
			if v, ok := g.rec["version"].(float64); ok {
				version = int64(v)
			}
			req.Header.Set("If-Match", fmt.Sprintf(`"%d"`, version))
		}
		h.ServeHTTP(w, req)
	})
}

func anyItems(page model.Record) (items []model.Record) {
	list, _ := page["items"].([]any)
	for _, it := range list {
		if m, ok := it.(map[string]any); ok {
			items = append(items, m)
		}
	}
	return items
}

type reply struct {
	code int
	hdr  http.Header
	body string
	rec  model.Record
}

func call(h http.Handler, method, path, body string, hdr ...string) reply {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	r := reply{code: w.Code, hdr: w.Header(), body: w.Body.String()}
	_ = jsonv2.Unmarshal(w.Body.Bytes(), &r.rec) // a 204 has no body
	return r
}

func as(h http.Handler, actor string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.ServeHTTP(w, r.WithContext(model.WithActor(r.Context(), model.Actor{ID: actor})))
	})
}

func mustCreate(t *testing.T, h http.Handler, resource, body string) reply {
	t.Helper()
	r := call(h, "POST", "/"+resource, body)
	if r.code != 201 {
		t.Fatalf("create %s: %d %s", body, r.code, r.body)
	}
	return r
}

func apiSystemFields(t *testing.T, h http.Handler) {
	ann, bob, dee := as(h, "ann"), as(h, "bob"), as(h, "dee")
	created := mustCreate(t, ann, "orders", `{"number":"A","created_by":"mallory","deleted_at":"2020-01-01T00:00:00Z"}`)
	id := created.rec["id"].(string)
	path := "/orders/" + id
	got := call(h, "GET", path, "")
	if got.rec["created_by"] != "ann" || got.rec["updated_by"] != "ann" || got.rec["deleted_at"] != nil {
		t.Fatalf("after create: %v", got.rec)
	}
	if got.rec["created_at"] != got.rec["updated_at"] {
		t.Errorf("created_at %v, updated_at %v", got.rec["created_at"], got.rec["updated_at"])
	}
	createdAt := got.rec["created_at"]

	for _, c := range [][2]string{{"PUT", `{"number":"B","id":"x"}`}, {"PATCH", `{"total":5,"id":"x"}`}} {
		if r := call(bob, c[0], path, c[1]); r.code != 200 || r.rec["id"] != id {
			t.Fatalf("%s: %d %s", c[0], r.code, r.body)
		}
		got = call(h, "GET", path, "")
		if got.rec["id"] != id || got.rec["created_by"] != "ann" || got.rec["created_at"] != createdAt || got.rec["updated_by"] != "bob" {
			t.Fatalf("after %s: %v", c[0], got.rec)
		}
	}
	if got.rec["version"] != json.Number("3").String() && got.rec["version"] != float64(3) {
		t.Errorf("version after create, PUT and PATCH: %v, want 3", got.rec["version"])
	}

	call(ann, "DELETE", path, "")
	back := call(dee, "POST", path+"/restore", "")
	if back.code != 200 || back.rec["updated_by"] != "dee" || back.rec["created_by"] != "ann" || back.rec["deleted_at"] != nil || back.rec["deleted_by"] != nil {
		t.Fatalf("restore: %d %v", back.code, back.rec)
	}
	if none := call(h, "POST", "/orders", `{"number":"C"}`); none.rec["created_by"] != nil {
		t.Errorf("without an actor there is no created_by: %v", none.rec)
	}
}

func apiIfMatch(t *testing.T, h http.Handler) {
	r := mustCreate(t, h, "orders", `{"number":"A"}`)
	path := "/orders/" + r.rec["id"].(string)
	if r.hdr.Get("ETag") != `"1"` {
		t.Fatalf("create ETag %q", r.hdr.Get("ETag"))
	}
	if u := call(h, "PUT", path, `{"number":"B"}`, "If-Match", `"1"`); u.code != 200 || u.hdr.Get("ETag") != `"2"` {
		t.Fatalf("PUT with the current ETag: %d %q", u.code, u.hdr.Get("ETag"))
	}
	for _, tag := range []string{"", "*"} { // a write names the version it changes
		for _, m := range []string{"PUT", "PATCH", "DELETE", "POST"} {
			p := path
			if m == "POST" {
				p += "/restore"
			}
			if s := call(h, m, p, `{"number":"X"}`, "If-Match", tag); s.code != 428 || !strings.Contains(s.body, `"precondition_required"`) {
				t.Errorf("%s with If-Match %q: %d %s", m, tag, s.code, s.body)
			}
		}
	}
	for _, m := range []string{"PUT", "PATCH", "DELETE"} {
		if s := call(h, m, path, `{"number":"X"}`, "If-Match", `"1"`); s.code != 412 {
			t.Errorf("%s with a stale ETag: %d %s", m, s.code, s.body)
		}
	}
	if g := call(h, "GET", path, ""); g.rec["number"] != "B" || g.hdr.Get("ETag") != `"2"` {
		t.Fatalf("a refused write changed the record: %v", g.rec)
	}

	// of writers that all hold version 2, exactly one gets through
	var wg sync.WaitGroup
	var mu sync.Mutex
	codes := map[int]int{}
	for i := range 8 {
		wg.Go(func() {
			c := call(h, "PUT", path, `{"number":"w`+string(rune('a'+i))+`"}`, "If-Match", `"2"`).code // #nosec G115 -- i is below 8
			mu.Lock()
			codes[c]++
			mu.Unlock()
		})
	}
	wg.Wait()
	if codes[200] != 1 || codes[412] != 7 {
		t.Errorf("8 writers with version 2: %v, want one 200 and seven 412", codes)
	}
	if g := call(h, "GET", path, ""); g.hdr.Get("ETag") != `"3"` {
		t.Errorf("the version after the race: %q, want \"3\"", g.hdr.Get("ETag"))
	}
}

func apiSoftDelete(t *testing.T, h http.Handler) {
	r := mustCreate(t, h, "orders", `{"number":"A"}`)
	id := r.rec["id"].(string)
	path := "/orders/" + id
	if d := call(h, "DELETE", path, ""); d.code != 204 {
		t.Fatalf("delete: %d", d.code)
	}
	for _, m := range []string{"GET", "DELETE"} {
		if c := call(h, m, path, ""); c.code != 404 {
			t.Errorf("%s of a deleted record: %d", m, c.code)
		}
	}
	for _, m := range []string{"PUT", "PATCH"} {
		if c := call(h, m, path, `{"number":"x"}`); c.code != 404 {
			t.Errorf("%s of a deleted record: %d", m, c.code)
		}
	}
	// in z0 Hypermedia the address of a deleted record answers it, with restore
	if c := call(h, "GET", path, "", "Accept", "application/vnd.z0+json"); c.code != 200 || c.rec["deleted_at"] == nil ||
		!strings.Contains(c.body, `"restore"`) || strings.Contains(c.body, `"patch"`) {
		t.Errorf("a deleted record as a document: %d %s", c.code, c.body)
	}
	if l := call(h, "GET", "/orders", ""); strings.Contains(l.body, id) {
		t.Errorf("a deleted record is listed: %s", l.body)
	}
	if l := call(h, "GET", "/orders?include_deleted=true", ""); !strings.Contains(l.body, id) {
		t.Errorf("include_deleted does not list it: %s", l.body)
	}
	if c := call(h, "POST", path+"/restore", "", "If-Match", `"1"`); c.code != 412 { // the deleted record is version 2
		t.Errorf("restore with a stale ETag: %d %s", c.code, c.body)
	}
	back := call(h, "POST", path+"/restore", "", "If-Match", `"2"`)
	if back.code != 200 || back.hdr.Get("ETag") != `"3"` {
		t.Fatalf("restore: %d %q", back.code, back.hdr.Get("ETag"))
	}
	again := call(h, "POST", path+"/restore", "") // restoring what is not deleted changes nothing
	if again.code != 200 || again.body != back.body || again.hdr.Get("ETag") != `"3"` {
		t.Errorf("restore of a live record: %d %q", again.code, again.hdr.Get("ETag"))
	}
	if c := call(h, "POST", "/orders/"+unknown+"/restore", ""); c.code != 404 {
		t.Errorf("restore of a record that was never there: %d", c.code)
	}
}

func apiUnique(t *testing.T, h http.Handler) {
	post := func(sku string) reply {
		body := `{"name":"x","price":1,"listed_at":"2026-11-01T08:00:00Z"`
		if sku != "" {
			body += `,"sku":"` + sku + `"`
		}
		return call(h, "POST", "/products", body+`}`)
	}
	a := post("A")
	if a.code != 201 {
		t.Fatalf("A: %d %s", a.code, a.body)
	}
	if d := post("A"); d.code != 409 || !strings.Contains(d.body, "sku") {
		t.Fatalf("a second A: %d %s", d.code, d.body)
	}
	for range 2 { // a Unique field may be empty any number of times
		if n := post(""); n.code != 201 {
			t.Errorf("no sku: %d %s", n.code, n.body)
		}
	}
	idA := a.rec["id"].(string)
	call(h, "DELETE", "/products/"+idA, "")
	if post("A").code != 201 {
		t.Fatal("A is not free after A was deleted")
	}
	if r := call(h, "POST", "/products/"+idA+"/restore", ""); r.code != 409 {
		t.Errorf("restore while A is taken: %d %s", r.code, r.body)
	}

	var wg sync.WaitGroup
	var mu sync.Mutex
	codes := map[int]int{}
	for range 8 {
		wg.Go(func() {
			c := post("Z").code
			mu.Lock()
			codes[c]++
			mu.Unlock()
		})
	}
	wg.Wait()
	if codes[201] != 1 || codes[409] != 7 {
		t.Errorf("8 creates of one sku: %v, want one 201 and seven 409", codes)
	}
}

// apiConcurrentPatch: 64 patches of one record at the same version, each setting
// a field of its own: one is taken, the other 63 are refused with 412, and the
// record is that of the one that won, whole.
func apiConcurrentPatch(t *testing.T, h http.Handler) {
	r := mustCreate(t, h, "orders", `{"number":"A"}`)
	path := "/orders/" + r.rec["id"].(string)
	const n = 64
	var wg sync.WaitGroup
	var mu sync.Mutex
	codes := map[int]int{}
	for i := range n {
		wg.Go(func() {
			c := call(h, "PATCH", path, `{"total":`+strconv.Itoa(i)+`,"phone":"+8490123`+fmt.Sprintf("%04d", i)+`"}`, "If-Match", `"1"`).code
			mu.Lock()
			codes[c]++
			mu.Unlock()
		})
	}
	wg.Wait()
	if codes[200] != 1 || codes[412] != n-1 {
		t.Errorf("%d patches at version 1: %v, want one 200 and %d 412", n, codes, n-1)
	}
	g := call(h, "GET", path, "")
	total, _ := g.rec["total"].(float64)
	if g.hdr.Get("ETag") != `"2"` || g.rec["phone"] != fmt.Sprintf("+8490123%04d", int(total)) {
		t.Errorf("after the race: ETag %q, %s; want version 2 holding the fields of one patch", g.hdr.Get("ETag"), g.body)
	}
}

// apiSameAnswers: what a client gets back is the same on every Store.
func apiSameAnswers(t *testing.T, h http.Handler) {
	r := mustCreate(t, h, "orders", `{"number":"A","placed_at":"2026-11-27T15:04:05.123456789+07:00"}`)
	if r.rec["placed_at"] != "2026-11-27T08:04:05.123456Z" {
		t.Errorf("a time as answered to the POST: %v", r.rec["placed_at"])
	}
	id := r.rec["id"].(string)
	if g := call(h, "GET", "/orders/"+id, ""); g.body != r.body {
		t.Errorf("the answer to a GET differs from the answer to the POST:\n%s\n%s", g.body, r.body)
	}
	if g := call(h, "GET", "/orders/"+strings.ToUpper(id), ""); g.code != 200 {
		t.Errorf("an upper-case id: %d", g.code)
	}
	for _, c := range []string{`{"number":"a\u0000b"}`, `{"number":"A","placed_at":"9999-12-31T23:00:00-05:00"}`} {
		if p := call(h, "POST", "/orders", c); p.code != 400 {
			t.Errorf("%s: want 400, got %d %s", c, p.code, p.body)
		}
	}
	for _, q := range []string{"number=%00", "number=%ff", "number=a%zz"} {
		if g := call(h, "GET", "/orders?"+q, ""); g.code != 400 {
			t.Errorf("?%s: want 400, got %d", q, g.code)
		}
	}
	if g := call(h, "GET", "/orders", ""); g.code != 200 || !strings.Contains(g.body, id) {
		t.Errorf("list: %d", g.code)
	}
}

// apiContendedPatch: many patches of one field at once, each made again on the
// new version after a 412, all go through. On
// PostgreSQL this leans on the pause between runs of a transaction that could not
// be serialized; without it a share of them used up their runs and answered 409.
func apiContendedPatch(t *testing.T, h http.Handler) {
	r := mustCreate(t, h, "orders", `{"number":"A"}`)
	path := "/orders/" + r.rec["id"].(string)
	const n = 24
	var wg sync.WaitGroup
	var mu sync.Mutex
	codes := map[int]int{}
	for i := range n {
		wg.Go(func() {
			var c int
			for range 1000 { // a client that read the record, and reads it again when it was refused with 412
				c = call(h, "PATCH", path, `{"total":`+strconv.Itoa(i)+`}`, "If-Match", call(h, "GET", path, "").hdr.Get("ETag")).code
				if c != 412 {
					break
				}
			}
			mu.Lock()
			codes[c]++
			mu.Unlock()
		})
	}
	wg.Wait()
	if codes[200] != n {
		t.Errorf("%d patches of one record at once: %v, want all 200", n, codes)
	}
	if g := call(h, "GET", path, ""); g.hdr.Get("ETag") != `"`+strconv.Itoa(n+1)+`"` {
		t.Errorf("ETag %q, want one version per patch", g.hdr.Get("ETag"))
	}
}

// apiIdempotency: a key makes one write however often, and however many at once,
// it is sent.
func apiIdempotency(t *testing.T, h http.Handler) {
	n := func() int {
		var p struct {
			Items []model.Record `json:"items"`
		}
		if err := jsonv2.Unmarshal([]byte(call(h, "GET", "/orders?limit=200", "").body), &p); err != nil {
			t.Fatal(err)
		}
		return len(p.Items)
	}
	first := call(h, "POST", "/orders", `{"number":"A","total":5}`, "Idempotency-Key", "k1")
	again := call(h, "POST", "/orders", `{"total":5, "number":"A"}`, "Idempotency-Key", "k1")
	if first.code != 201 || again.code != 201 || again.body != first.body || again.hdr.Get("Idempotent-Replayed") != "true" ||
		first.hdr.Get("Idempotent-Replayed") != "" || again.hdr.Get("Location") != first.hdr.Get("Location") {
		t.Fatalf("a replay: %d %q / %d %q", first.code, first.body, again.code, again.body)
	}
	// the answer kept is made in the representation the replay asks for
	if hy := call(h, "POST", "/orders", `{"number":"A","total":5}`, "Idempotency-Key", "k1", "Accept", "application/vnd.z0+json"); hy.code != 201 ||
		hy.hdr.Get("Content-Type") != "application/vnd.z0+json" || hy.hdr.Get("Idempotent-Replayed") != "true" || hy.rec["_links"] == nil ||
		hy.rec["total"] != first.rec["total"] || hy.hdr.Get("ETag") != `"1.z0"` {
		t.Errorf("a replay as a document: %d %q %s", hy.code, hy.hdr.Get("Content-Type"), hy.body)
	}
	if other := call(h, "POST", "/orders", `{"number":"B"}`, "Idempotency-Key", "k1"); other.code != 422 {
		t.Errorf("the key with another request: %d %s", other.code, other.body)
	}
	if n() != 1 {
		t.Fatalf("%d records after a replay and a refusal, want 1", n())
	}

	// a failed write keeps no key: the same key works once the request does
	if w := call(h, "POST", "/products", `{"name":"x","price":1,"listed_at":"2026-11-01T08:00:00Z","sku":"A"}`); w.code != 201 {
		t.Fatal(w.body)
	}
	dup := `{"name":"x","price":1,"listed_at":"2026-11-01T08:00:00Z","sku":"A"}`
	if w := call(h, "POST", "/products", dup, "Idempotency-Key", "k2"); w.code != 409 {
		t.Fatalf("a clash: %d", w.code)
	}
	if w := call(h, "POST", "/products", strings.Replace(dup, `"A"`, `"B"`, 1), "Idempotency-Key", "k2"); w.code != 201 || w.hdr.Get("Idempotent-Replayed") != "" {
		t.Errorf("the key of a failed request, used again: %d %q", w.code, w.hdr.Get("Idempotent-Replayed"))
	}

	// many at once: one record, one answer
	var wg sync.WaitGroup
	var mu sync.Mutex
	bodies := map[string]int{}
	replays, failures := 0, 0
	for range 8 {
		wg.Go(func() {
			w := call(h, "POST", "/orders", `{"number":"C"}`, "Idempotency-Key", "k3")
			mu.Lock()
			defer mu.Unlock()
			bodies[w.body]++
			if w.code != 201 {
				failures++
			}
			if w.hdr.Get("Idempotent-Replayed") == "true" {
				replays++
			}
		})
	}
	wg.Wait()
	if failures != 0 || len(bodies) != 1 || replays != 7 || n() != 2 {
		t.Errorf("8 requests with one key: %d failures, %d different answers, %d replays, %d records; want 0, 1, 7, 2",
			failures, len(bodies), replays, n())
	}
}

// apiBatch: a batch is one transaction. What it wrote is all there or none of it
// is, whatever its operations were, and batches made at the same time lose nothing.
func apiBatch(t *testing.T, h http.Handler) {
	batch := func(ops string, hdr ...string) reply {
		return call(h, "POST", "/batch", `{"operations":[`+strings.ReplaceAll(ops, `{"op":`, `{"resource":"orders","op":`)+`]}`, hdr...)
	}
	numbers := func() string {
		var p struct {
			Items []model.Record `json:"items"`
		}
		if err := jsonv2.Unmarshal([]byte(call(h, "GET", "/orders?limit=200", "").body), &p); err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, r := range p.Items {
			out = append(out, r["number"].(string))
		}
		return strings.Join(out, " ")
	}
	id := mustCreate(t, h, "orders", `{"number":"A"}`).rec["id"].(string)

	ok := batch(`{"op":"create","body":{"number":"B"}},{"op":"create","body":{"number":"C"}},{"op":"patch","id":"` + id + `","if_match":1,"body":{"total":1}}`)
	if ok.code != 200 || numbers() != "A B C" {
		t.Fatalf("a batch: %d %s -> %s", ok.code, ok.body, numbers())
	}

	// the last operation fails: the creates before it are rolled back
	bad := batch(`{"op":"create","body":{"number":"D"}},{"op":"create","body":{"number":"E"}},{"op":"delete","id":"` + unknown + `","if_match":1}`)
	if bad.code != 404 || !strings.Contains(bad.body, `"index":2`) || numbers() != "A B C" {
		t.Errorf("a batch with a missing record: %d %s -> %s", bad.code, bad.body, numbers())
	}
	stale := batch(`{"op":"create","body":{"number":"F"}},{"op":"update","id":"` + id + `","if_match":9,"body":{"number":"A2"}}`)
	if stale.code != 412 || numbers() != "A B C" {
		t.Errorf("a batch with a stale version: %d -> %s", stale.code, numbers())
	}

	// a clash between two operations of one batch
	p := func(sku string) string {
		return `{"resource":"products","op":"create","body":{"name":"x","price":1,"listed_at":"2026-11-01T08:00:00Z","sku":"` + sku + `"}}`
	}
	if r := call(h, "POST", "/batch", `{"operations":[`+p("S")+`,`+p("S")+`]}`); r.code != 409 {
		t.Errorf("two creates of one sku: %d %s", r.code, r.body)
	}
	if r := call(h, "GET", "/products", ""); strings.Contains(r.body, `"sku":"S"`) {
		t.Errorf("the first of the two stayed: %s", r.body)
	}

	// one key, one batch
	k1 := batch(`{"op":"create","body":{"number":"K"}}`, "Idempotency-Key", "bk")
	k2 := batch(`{"op":"create","body":{"number":"K"}}`, "Idempotency-Key", "bk")
	if k1.code != 200 || k2.body != k1.body || k2.hdr.Get("Idempotent-Replayed") != "true" || numbers() != "A B C K" {
		t.Errorf("a batch with a key: %d %d -> %s", k1.code, k2.code, numbers())
	}

	// batches at the same time on version 2: one lands whole, the others are refused whole
	var wg sync.WaitGroup
	var mu sync.Mutex
	codes := map[int]int{}
	for i := range 8 {
		wg.Go(func() {
			r := batch(`{"op":"patch","id":"` + id + `","if_match":2,"body":{"total":` + strconv.Itoa(i) + `}},{"op":"create","body":{"number":"N` + strconv.Itoa(i) + `"}}`)
			mu.Lock()
			codes[r.code]++
			mu.Unlock()
		})
	}
	wg.Wait()
	if codes[200] != 1 || codes[412] != 7 {
		t.Errorf("8 batches at version 2: %v, want one 200 and seven 412", codes)
	}
	if g := call(h, "GET", "/orders/"+id, ""); g.hdr.Get("ETag") != `"3"` { // create, the batch of three, the one that won
		t.Errorf("ETag %q after 8 batches, want \"3\"", g.hdr.Get("ETag"))
	}
	if n := len(strings.Fields(numbers())); n != 5 {
		t.Errorf("%d records, want 5 (the creates of the refused batches are not made)", n)
	}
	if r := batch(`{"op":"patch","id":"` + id + `","body":{"total":1}}`); r.code != 400 || !strings.Contains(r.body, `"precondition_required"`) {
		t.Errorf("a batch operation without if_match: %d %s", r.code, r.body)
	}
}

// apiHypermedia: z0 Hypermedia over the Store: the entry, a record with the tag of its representation, a write
// made on that tag, a deleted record that is a document, its restore, and a page with its Link header.
func apiHypermedia(t *testing.T, h http.Handler) {
	hy := func(method, path, body string, hdr ...string) reply {
		return call(h, method, path, body, append([]string{"Accept", "application/vnd.z0+json"}, hdr...)...)
	}
	names := func(r reply, member string) []string {
		var out []string
		m, _ := r.rec[member].(map[string]any)
		for k := range m {
			out = append(out, k)
		}
		sort.Strings(out)
		return out
	}
	if e := hy("GET", "/", ""); e.code != 200 || !strings.Contains(e.body, `"name":"order"`) || !strings.Contains(e.body, `"name":"product"`) {
		t.Fatalf("the entry: %d %s", e.code, e.body)
	}
	r := mustCreate(t, h, "orders", `{"number":"H1","total":5}`)
	path := "/orders/" + r.rec["id"].(string)
	d := hy("GET", path, "")
	self, _ := d.rec["_links"].(map[string]any)["self"].(map[string]any)
	if d.code != 200 || d.hdr.Get("ETag") != `"1.z0"` || d.hdr.Get("Content-Type") != "application/vnd.z0+json" || self["href"] != path ||
		d.rec["_fields"] == nil || strings.Join(names(d, "_controls"), " ") != "delete patch update" {
		t.Fatalf("a record as a document: %d %s", d.code, d.body)
	}
	if p := hy("PATCH", path, `{"total":6}`, "If-Match", `"1.z0"`); p.code != 200 || p.hdr.Get("ETag") != `"2.z0"` || p.rec["total"] != float64(6) {
		t.Fatalf("a patch on the tag of the document: %d %s", p.code, p.body)
	}
	if s := hy("PATCH", path, `{"total":7}`, "If-Match", `"1.z0"`); s.code != 412 {
		t.Errorf("a stale tag: %d %s", s.code, s.body)
	}
	if del := hy("DELETE", path, "", "If-Match", `"2.z0"`); del.code != 200 || strings.Join(names(del, "_controls"), " ") != "restore" || del.rec["deleted_at"] == nil {
		t.Fatalf("delete as a document: %d %s", del.code, del.body)
	}
	if g := hy("GET", path, ""); g.code != 200 || g.rec["deleted_at"] == nil || g.hdr.Get("ETag") != `"3.z0"` || strings.Join(names(g, "_controls"), " ") != "restore" {
		t.Errorf("a deleted record at its address: %d %s", g.code, g.body)
	}
	if p := call(h, "GET", path, ""); p.code != 404 {
		t.Errorf("plain JSON of a deleted record: %d", p.code)
	}
	if b := hy("POST", path+"/restore", "", "If-Match", `"3.z0"`); b.code != 200 || b.rec["deleted_at"] != nil || len(names(b, "_controls")) != 3 {
		t.Errorf("restore: %d %s", b.code, b.body)
	}
	mustCreate(t, h, "orders", `{"number":"H2","total":1}`)
	mustCreate(t, h, "orders", `{"number":"H3","total":2}`)
	page := hy("GET", "/orders?limit=2", "")
	items, _ := page.rec["_items"].([]any)
	next, _ := page.rec["_links"].(map[string]any)["next"].(map[string]any)
	if page.code != 200 || len(items) != 2 || next == nil || !strings.Contains(page.hdr.Get("Link"), `rel="next"`) {
		t.Fatalf("a page: %d %d items, next %v, Link %q", page.code, len(items), next, page.hdr.Get("Link"))
	}
	if after := call(h, "GET", next["href"].(string), ""); after.code != 200 || len(after.rec["items"].([]any)) != 1 { // the next of a document, read as plain JSON
		t.Errorf("the page after: %d %s", after.code, after.body)
	}
}

// apiReferences: a record names live targets only (400 unknown_reference), and a target that a live record names is not
// deleted (409 referenced); a record may name itself, and two records that name each other are deletable once one lets go.
func apiReferences(t *testing.T, h http.Handler) {
	id := func(r reply) string { return r.rec["id"].(string) }
	want := func(what string, r reply, code int, text string) {
		t.Helper()
		if r.code != code || !strings.Contains(r.body, text) {
			t.Errorf("%s: %d %s, want %d %s", what, r.code, r.body, code, text)
		}
	}
	c := id(mustCreate(t, h, "customers", `{"name":"c"}`))
	want("create naming a ghost", call(h, "POST", "/parcels", `{"customer_id":"`+unknown+`"}`), 400, "unknown_reference")
	want("create naming nothing", call(h, "POST", "/parcels", `{}`), 400, "customer_id")
	gone := id(mustCreate(t, h, "customers", `{"name":"gone"}`))
	if d := call(h, "DELETE", "/customers/"+gone, ""); d.code != 204 {
		t.Fatalf("delete of an unreferenced customer: %d %s", d.code, d.body)
	}
	want("create naming a deleted record", call(h, "POST", "/parcels", `{"customer_id":"`+gone+`"}`), 400, "unknown_reference")
	p := id(mustCreate(t, h, "parcels", `{"customer_id":"`+c+`"}`))
	for _, m := range []string{"PUT", "PATCH"} {
		want(m+" naming a ghost", call(h, m, "/parcels/"+p, `{"customer_id":"`+unknown+`"}`), 400, "unknown_reference")
		want(m+" naming a deleted record", call(h, m, "/parcels/"+p, `{"customer_id":"`+gone+`"}`), 400, "unknown_reference")
	}
	want("delete of a referenced customer", call(h, "DELETE", "/customers/"+c, ""), 409, "referenced")
	if l := call(h, "GET", "/parcels?customer_id="+c, ""); l.code != 200 || !strings.Contains(l.body, p) {
		t.Errorf("the parcels of the customer: %d %s", l.code, l.body)
	}
	if d := call(h, "DELETE", "/parcels/"+p, ""); d.code != 204 {
		t.Fatalf("delete of the parcel: %d", d.code)
	}
	if d := call(h, "DELETE", "/customers/"+c, ""); d.code != 204 {
		t.Fatalf("delete of the customer once its parcel is deleted: %d %s", d.code, d.body)
	}
	want("restore of a parcel whose customer was deleted", call(h, "POST", "/parcels/"+p+"/restore", ""), 400, "unknown_reference")
	if r := call(h, "POST", "/customers/"+c+"/restore", ""); r.code != 200 {
		t.Fatalf("restore of the customer: %d %s", r.code, r.body)
	}
	if r := call(h, "POST", "/parcels/"+p+"/restore", ""); r.code != 200 {
		t.Errorf("restore of the parcel once its customer is back: %d %s", r.code, r.body)
	}

	// a record that names itself counts itself as live, and is not its own referrer
	n := id(mustCreate(t, h, "nodes", `{}`))
	if r := call(h, "PATCH", "/nodes/"+n, `{"parent_id":"`+n+`"}`); r.code != 200 {
		t.Fatalf("a node names itself: %d %s", r.code, r.body)
	}
	if d := call(h, "DELETE", "/nodes/"+n, ""); d.code != 204 {
		t.Errorf("delete of a node that names itself: %d %s", d.code, d.body)
	}
	if r := call(h, "POST", "/nodes/"+n+"/restore", ""); r.code != 200 {
		t.Errorf("restore of a node that names itself: %d %s", r.code, r.body)
	}
	// two that name each other: neither goes while the other is live and names it
	a, b := id(mustCreate(t, h, "nodes", `{}`)), id(mustCreate(t, h, "nodes", `{}`))
	for _, e := range [][2]string{{a, b}, {b, a}} {
		if r := call(h, "PATCH", "/nodes/"+e[0], `{"parent_id":"`+e[1]+`"}`); r.code != 200 {
			t.Fatalf("a node names another: %d %s", r.code, r.body)
		}
	}
	want("delete of one of a mutual pair", call(h, "DELETE", "/nodes/"+a, ""), 409, "referenced")
	if r := call(h, "PATCH", "/nodes/"+b, `{"parent_id":null}`); r.code != 200 {
		t.Fatalf("a node lets go: %d %s", r.code, r.body)
	}
	for _, x := range []string{a, b} {
		if d := call(h, "DELETE", "/nodes/"+x, ""); d.code != 204 {
			t.Errorf("delete of %s once the pair is broken: %d %s", x, d.code, d.body)
		}
	}
}

// apiClientID: a create may carry its own id, a UUID version 4 in lower case; the primary key
// counts the deleted records, and the same answers come from both stores.
func apiClientID(t *testing.T, h http.Handler) {
	const id = "3f2b8c1e-5d4a-4b7e-9a60-1c2d3e4f5a6b"
	r := call(h, "POST", "/orders", `{"number":"A","id":"`+id+`"}`)
	if r.code != 201 || r.rec["id"] != id || r.hdr.Get("Location") != "/orders/"+id {
		t.Fatalf("a create with a v4 id: %d %s %q", r.code, r.body, r.hdr.Get("Location"))
	}
	if g := call(h, "GET", "/orders/"+id, ""); g.code != 200 || g.rec["number"] != "A" {
		t.Errorf("read by the chosen id: %d %s", g.code, g.body)
	}

	for _, bad := range []string{
		`"018f3b9e-7c1a-7a2b-8c3d-4e5f6a7b8c9d"`, // version 7
		`"6ba7b810-9dad-11d1-80b4-00c04fd430c8"`, // version 1
		`"00000000-0000-0000-0000-000000000000"`, // nil
		`"3F2B8C1E-5D4A-4B7E-9A60-1C2D3E4F5A6B"`, // upper case
		`"3f2b8c1e-5d4a-4b7e-1a60-1c2d3e4f5a6b"`, // variant 0
		`"x"`, `""`, `7`, `null`, `{}`,
	} {
		w := call(h, "POST", "/orders", `{"number":"B","id":`+bad+`}`)
		if w.code != 400 || !strings.Contains(w.body, `"code":"invalid_id"`) || !strings.Contains(w.body, `"field":"/id"`) {
			t.Errorf("id %s: %d %s", bad, w.code, w.body)
		}
	}

	// a taken id, a deleted record's too
	if w := call(h, "POST", "/orders", `{"number":"C","id":"`+id+`"}`); w.code != 409 || !strings.Contains(w.body, `"field":"/id"`) {
		t.Errorf("a taken id: %d %s", w.code, w.body)
	}
	if d := call(h, "DELETE", "/orders/"+id, ""); d.code != 204 {
		t.Fatalf("delete: %d", d.code)
	}
	if w := call(h, "POST", "/orders", `{"number":"C","id":"`+id+`"}`); w.code != 409 {
		t.Errorf("the id of a deleted record: %d %s", w.code, w.body)
	}

	// a replay with the key gets the first answer, not a 409
	const id2 = "9b1deb4d-3b7d-4bad-8bdd-2b0d7b3dcb6d"
	first := call(h, "POST", "/orders", `{"number":"D","id":"`+id2+`"}`, "Idempotency-Key", "ck")
	again := call(h, "POST", "/orders", `{"number":"D","id":"`+id2+`"}`, "Idempotency-Key", "ck")
	if first.code != 201 || again.code != 201 || again.body != first.body || again.hdr.Get("Idempotent-Replayed") != "true" {
		t.Errorf("a replay of a create with an id: %d %q / %d %q", first.code, first.body, again.code, again.body)
	}

	// two creates of one id at once: one 201, one 409, never a 500
	const id3 = "1b4e28ba-2fa1-4d11-883f-0eebc5d1a6f2"
	var wg sync.WaitGroup
	codes := make(chan int, 8)
	for range 8 {
		wg.Go(func() { codes <- call(h, "POST", "/orders", `{"number":"E","id":"`+id3+`"}`).code })
	}
	wg.Wait()
	close(codes)
	got := map[int]int{}
	for c := range codes {
		got[c]++
	}
	if got[201] != 1 || got[409] != 7 {
		t.Errorf("8 creates of one id: %v, want one 201 and seven 409", got)
	}

	// the same id twice in one batch: 409 at the second, nothing created
	const id4 = "2c7f0e5a-8b1d-4e6f-a3c9-5d4b7e1f0a82"
	op := `{"resource":"orders","op":"create","body":{"number":"F","id":"` + id4 + `"}}`
	if w := call(h, "POST", "/batch", `{"operations":[`+op+`,`+op+`]}`); w.code != 409 || !strings.Contains(w.body, `"index":1`) {
		t.Errorf("the same id twice in a batch: %d %s", w.code, w.body)
	}
	if g := call(h, "GET", "/orders/"+id4, ""); g.code != 404 {
		t.Errorf("a record of a batch that failed: %d", g.code)
	}
}
