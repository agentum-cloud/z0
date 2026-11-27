// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package storetest

import (
	"encoding/json"
	jsonv2 "encoding/json/v2"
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
	for name, fn := range map[string]func(*testing.T, http.Handler){
		"SystemFields":    apiSystemFields,
		"IfMatch":         apiIfMatch,
		"SoftDelete":      apiSoftDelete,
		"Unique":          apiUnique,
		"ConcurrentPatch": apiConcurrentPatch,
		"ContendedPatch":  apiContendedPatch,
		"Idempotency":     apiIdempotency,
		"Batch":           apiBatch,
		"SameAnswers":     apiSameAnswers,
		"Hypermedia":      apiHypermedia,
		"Text":            apiText,
	} {
		t.Run(name, func(t *testing.T) {
			rs := Resources()
			h, err := rest.Handler(rs, mk(t, rs))
			if err != nil {
				t.Fatal(err)
			}
			fn(t, h)
		})
	}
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
	created := mustCreate(t, ann, "orders", `{"number":"A","id":"x","created_by":"mallory","deleted_at":"2020-01-01T00:00:00Z"}`)
	id := created.rec["id"].(string)
	path := "/orders/" + id
	got := call(h, "GET", path, "")
	if got.rec["created_by"] != "ann" || got.rec["updated_by"] != "ann" || got.rec["deleted_at"] != nil || got.rec["id"] == "x" {
		t.Fatalf("after create: %v", got.rec)
	}
	if got.rec["created_at"] != got.rec["updated_at"] {
		t.Errorf("created_at %v, updated_at %v", got.rec["created_at"], got.rec["updated_at"])
	}
	createdAt := got.rec["created_at"]

	for _, c := range [][2]string{{"PUT", `{"number":"B"}`}, {"PATCH", `{"total":5}`}} {
		if r := call(bob, c[0], path, c[1]); r.code != 200 {
			t.Fatalf("%s: %d %s", c[0], r.code, r.body)
		}
		got = call(h, "GET", path, "")
		if got.rec["created_by"] != "ann" || got.rec["created_at"] != createdAt || got.rec["updated_by"] != "bob" {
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
			c := call(h, "PUT", path, `{"number":"w`+string(rune('a'+i))+`"}`, "If-Match", `"2"`).code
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

// apiConcurrentPatch: patches of different fields made at the same time all
// land, because each is read, merged and written in one transaction.
func apiConcurrentPatch(t *testing.T, h http.Handler) {
	r := mustCreate(t, h, "orders", `{"number":"A"}`)
	path := "/orders/" + r.rec["id"].(string)
	patches := []string{`{"total":7}`, `{"paid":true}`, `{"contact":"a@example.com"}`, `{"phone":"+84901234567"}`,
		`{"website":"https://example.com"}`, `{"domain":"example.com"}`, `{"placed_at":"2026-01-01T00:00:00Z"}`}
	var wg sync.WaitGroup
	for _, p := range patches {
		wg.Go(func() {
			if c := call(h, "PATCH", path, p); c.code != 200 {
				t.Errorf("PATCH %s: %d %s", p, c.code, c.body)
			}
		})
	}
	wg.Wait()
	g := call(h, "GET", path, "")
	for _, k := range []string{"total", "paid", "contact", "phone", "website", "domain", "placed_at"} {
		if g.rec[k] == nil {
			t.Errorf("a patch was lost: %s is missing in %s", k, g.body)
		}
	}
	if g.hdr.Get("ETag") != `"8"` {
		t.Errorf("ETag %q, want one version per patch (\"8\")", g.hdr.Get("ETag"))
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

// apiContendedPatch: many patches of one field at once all go through. On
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
			c := call(h, "PATCH", path, `{"total":`+strconv.Itoa(i)+`}`).code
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
		return call(h, "POST", "/orders/batch", `{"operations":[`+ops+`]}`, hdr...)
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

	ok := batch(`{"op":"create","body":{"number":"B"}},{"op":"create","body":{"number":"C"}},{"op":"patch","id":"` + id + `","body":{"total":1}}`)
	if ok.code != 200 || numbers() != "A B C" {
		t.Fatalf("a batch: %d %s -> %s", ok.code, ok.body, numbers())
	}

	// the last operation fails: the creates before it are rolled back
	bad := batch(`{"op":"create","body":{"number":"D"}},{"op":"create","body":{"number":"E"}},{"op":"delete","id":"` + unknown + `"}`)
	if bad.code != 404 || !strings.Contains(bad.body, `"index":2`) || numbers() != "A B C" {
		t.Errorf("a batch with a missing record: %d %s -> %s", bad.code, bad.body, numbers())
	}
	stale := batch(`{"op":"create","body":{"number":"F"}},{"op":"update","id":"` + id + `","if_match":9,"body":{"number":"A2"}}`)
	if stale.code != 412 || numbers() != "A B C" {
		t.Errorf("a batch with a stale version: %d -> %s", stale.code, numbers())
	}

	// a clash between two operations of one batch
	p := func(sku string) string {
		return `{"op":"create","body":{"name":"x","price":1,"listed_at":"2026-11-01T08:00:00Z","sku":"` + sku + `"}}`
	}
	if r := call(h, "POST", "/products/batch", `{"operations":[`+p("S")+`,`+p("S")+`]}`); r.code != 409 {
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

	// batches at the same time: every one lands, and none loses a write of another
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			r := batch(`{"op":"patch","id":"` + id + `","body":{"total":` + strconv.Itoa(i) + `}},{"op":"create","body":{"number":"N` + strconv.Itoa(i) + `"}}`)
			if r.code != 200 {
				t.Errorf("a batch among batches: %d %s", r.code, r.body)
			}
		})
	}
	wg.Wait()
	if g := call(h, "GET", "/orders/"+id, ""); g.hdr.Get("ETag") != `"10"` { // create, the batch of three, eight more
		t.Errorf("ETag %q after 8 batches, want one version each (\"10\")", g.hdr.Get("ETag"))
	}
	if n := len(strings.Fields(numbers())); n != 12 {
		t.Errorf("%d records, want 12", n)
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
