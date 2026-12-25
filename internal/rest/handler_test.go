// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package rest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/testdb"
)

func newServer(t *testing.T) http.Handler {
	t.Helper()
	h, err := Handler([]model.Resource{order}, testdb.NewStore(t, order))
	if err != nil {
		t.Fatal(err)
	}
	return versioned(h)
}

func do(h http.Handler, method, path, body string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	h.ServeHTTP(w, req)
	return w
}

func TestCRUD(t *testing.T) {
	t.Parallel()
	h := newServer(t)

	w := do(h, "POST", "/orders", `{"number":"A-1","total":10}`)
	if w.Code != 201 {
		t.Fatalf("create: %d %s", w.Code, w.Body)
	}
	var created model.Record
	unmarshal(t, w.Body.Bytes(), &created)
	id, _ := created["id"].(string)
	if id == "" {
		t.Fatalf("create returned no id: %s", w.Body)
	}

	if w := do(h, "GET", "/orders/"+id, ""); w.Code != 200 || !strings.Contains(w.Body.String(), `"A-1"`) {
		t.Fatalf("get: %d %s", w.Code, w.Body)
	}
	if w := do(h, "GET", "/orders", ""); w.Code != 200 || !strings.Contains(w.Body.String(), `"items":[`) {
		t.Fatalf("list: %d %s", w.Code, w.Body)
	}
	// PUT replaces the record and ignores a client-sent id.
	if w := do(h, "PUT", "/orders/"+id, `{"id":"zzz","number":"A-2"}`); w.Code != 200 ||
		!strings.Contains(w.Body.String(), `"A-2"`) || strings.Contains(w.Body.String(), "zzz") {
		t.Fatalf("update: %d %s", w.Code, w.Body)
	}
	if w := do(h, "DELETE", "/orders/"+id, ""); w.Code != 204 {
		t.Fatalf("delete: %d", w.Code)
	}
	for _, m := range []string{"GET", "DELETE"} {
		if w := do(h, m, "/orders/"+id, ""); w.Code != 404 {
			t.Fatalf("%s after delete: %d", m, w.Code)
		}
	}
	if w := do(h, "PUT", "/orders/nope", `{"number":"x"}`); w.Code != 404 {
		t.Fatalf("update missing: %d", w.Code)
	}
}

func TestBadBodies(t *testing.T) {
	t.Parallel()
	h := newServer(t)
	for name, body := range map[string]string{
		"not json":        `nope`,
		"not an object":   `[1]`,
		"missing field":   `{"total":1}`,
		"null required":   `{"number":null}`,
		"unknown field":   `{"number":"a","extra":1}`,
		"string for int":  `{"number":"a","total":"1"}`,
		"fraction as int": `{"number":"a","total":1.5}`,
		"int for string":  `{"number":1}`,
		"bad time":        `{"number":"a","placed_at":"yesterday"}`,
	} {
		if w := do(h, "POST", "/orders", body); w.Code != 400 {
			t.Errorf("%s: want 400, got %d", name, w.Code)
		}
	}
	if w := do(h, "POST", "/orders", `{"number":"`+strings.Repeat("x", maxBody)+`"}`); w.Code != 413 || codeOf(t, w) != model.CodeBodyTooLarge {
		t.Errorf("a body over the limit: %d %s", w.Code, w.Body)
	}
	if w := do(h, "POST", "/orders", `{"number":"a","placed_at":"2026-11-27T08:00:00Z","paid":true}`); w.Code != 201 {
		t.Errorf("good time and bool: %d %s", w.Code, w.Body)
	}
}

func TestProblemShape(t *testing.T) {
	t.Parallel()
	w := do(newServer(t), "GET", "/orders/nope", "")
	var p struct {
		Status int
		Title  string
		Detail string
	}
	if err := json.Unmarshal(w.Body.Bytes(), &p); err != nil || p.Status != 404 || p.Title != "Not Found" || p.Detail == "" {
		t.Fatalf("got %s (%v)", w.Body, err)
	}
}

func TestEmail(t *testing.T) {
	t.Parallel()
	h := newServer(t)
	for email, want := range map[string]int{
		"a@example.com":         201,
		"a.b+tag@example.co.uk": 201,
		"abc":                   400,
		"a@":                    400,
		"Ann <a@example.com>":   400,
		"a@example.com, b@c.de": 400,
		"":                      400,
	} {
		body, _ := json.Marshal(map[string]string{"number": "A", "contact": email})
		if w := do(h, "POST", "/orders", string(body)); w.Code != want {
			t.Errorf("%q: want %d, got %d", email, want, w.Code)
		}
	}
}

func TestPhoneAndURL(t *testing.T) {
	t.Parallel()
	h := newServer(t)
	cases := []struct {
		field, value string
		want         int
	}{
		{"phone", "+84901234567", 201},
		{"phone", "+14155550123", 201},
		{"phone", "0901234567", 400},        // no country code
		{"phone", "+84 90 123 4567", 400},   // spaces
		{"phone", "+0123456", 400},          // country code cannot start with 0
		{"phone", "+1234567890123456", 400}, // more than 15 digits
		{"phone", "", 400},
		{"website", "https://example.com/a?b=1", 201},
		{"website", "http://localhost:8080", 201},
		{"website", "example.com", 400},
		{"website", "javascript:alert(1)", 400},
		{"website", "ftp://example.com", 400},
		{"website", "https://", 400},
		{"website", "https://exa mple.com", 400},
	}
	for _, c := range cases {
		body, _ := json.Marshal(map[string]string{"number": "A", c.field: c.value})
		if w := do(h, "POST", "/orders", string(body)); w.Code != c.want {
			t.Errorf("%s %q: want %d, got %d", c.field, c.value, c.want, w.Code)
		}
	}
}

func TestDomain(t *testing.T) {
	t.Parallel()
	h := newServer(t)
	long := strings.Repeat("a", 63)
	for domain, want := range map[string]int{
		"example.com":                       201,
		"mail.example.co.uk":                201,
		"xn--bcher-kva.de":                  201, // punycode of bücher.de
		"a-b.example.com":                   201,
		long + ".com":                       201,
		"localhost":                         400, // one label
		"Example.com":                       201, // kept in lower case
		"bücher.de":                         201, // stored as punycode
		"example.com.":                      400, // trailing dot
		".example.com":                      400,
		"a..com":                            400,
		"-a.com":                            400,
		"a-.com":                            400,
		"1.2.3.4":                           400, // an IP, not a name
		"exa mple.com":                      400,
		long + "a.com":                      400, // label of 64
		strings.Repeat(long+".", 4) + "com": 400, // over 253 bytes
		"":                                  400,
	} {
		body, _ := json.Marshal(map[string]string{"number": "A", "domain": domain})
		if w := do(h, "POST", "/orders", string(body)); w.Code != want {
			t.Errorf("%q: want %d, got %d", domain, want, w.Code)
		}
	}
}

// unmarshal reads a JSON answer and fails the test when it is not JSON.
func unmarshal(t *testing.T, data []byte, v any) {
	t.Helper()
	if err := json.Unmarshal(data, v); err != nil {
		t.Fatalf("not JSON: %v: %s", err, data)
	}
}

// send is do with one more header.
func send(h http.Handler, method, path, body, key, value string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if key != "" {
		req.Header.Set(key, value)
	}
	h.ServeHTTP(w, req)
	return w
}

// Law: Actions.order_of_checks. A write that names another version than the record has is refused before anything of it is done.
func TestETagAndIfMatch(t *testing.T) {
	t.Parallel()
	h := newServer(t)
	w := do(h, "POST", "/orders", `{"number":"A","total":1}`)
	var c model.Record
	unmarshal(t, w.Body.Bytes(), &c)
	path := "/orders/" + c["id"].(string)
	if w.Header().Get("ETag") != `"1"` {
		t.Fatalf("create ETag %q", w.Header().Get("ETag"))
	}
	if w := do(h, "GET", path, ""); w.Header().Get("ETag") != `"1"` {
		t.Fatalf("get ETag %q", w.Header().Get("ETag"))
	}

	// a write with the current ETag works and moves it
	if w := send(h, "PUT", path, `{"number":"B"}`, "If-Match", `"1"`); w.Code != 200 || w.Header().Get("ETag") != `"2"` {
		t.Fatalf("put with the current ETag: %d %q %s", w.Code, w.Header().Get("ETag"), w.Body)
	}
	// the old ETag is refused by PUT, PATCH and DELETE, and the record stays
	for _, m := range []string{"PUT", "PATCH", "DELETE"} {
		w := send(h, m, path, `{"number":"X"}`, "If-Match", `"1"`)
		if w.Code != 412 || w.Header().Get("Content-Type") != "application/problem+json" {
			t.Errorf("%s with a stale ETag: %d %s", m, w.Code, w.Body)
		}
	}
	if w := do(h, "GET", path, ""); !strings.Contains(w.Body.String(), `"B"`) || w.Header().Get("ETag") != `"2"` {
		t.Fatalf("a refused write changed the record: %s", w.Body)
	}
	// * and no header are refused, and nothing is written; a weak or foreign tag never matches
	for _, tag := range []string{"*", ""} {
		for _, m := range []string{"PUT", "PATCH", "DELETE", "POST"} {
			p := path
			if m == "POST" {
				p += "/restore"
			}
			if w := send(h, m, p, `{"number":"X"}`, "If-Match", tag); w.Code != 428 || codeOf(t, w) != model.CodePreconditionRequired || !strings.Contains(w.Body.String(), "no option turns this off: read the record, send its ETag as If-Match") {
				t.Errorf("%s with If-Match %q: %d %s", m, tag, w.Code, w.Body)
			}
		}
	}
	if w := send(h, "PATCH", path, `{"total":5}`, "If-Match", `"2"`); w.Code != 200 || w.Header().Get("ETag") != `"3"` {
		t.Errorf("the current ETag: %d %q", w.Code, w.Header().Get("ETag"))
	}
	for _, tag := range []string{`W/"3"`, `"abc"`, `"0"`, `"-1"`} {
		if w := send(h, "PUT", path, `{"number":"X"}`, "If-Match", tag); w.Code != 412 {
			t.Errorf("If-Match %s: want 412, got %d", tag, w.Code)
		}
	}
	for _, tag := range []string{`abc`, `"3", "4"`, `"`} {
		if w := send(h, "PUT", path, `{"number":"X"}`, "If-Match", tag); w.Code != 400 {
			t.Errorf("If-Match %s: want 400, got %d", tag, w.Code)
		}
	}
	if w := send(h, "DELETE", path, "", "If-Match", `"3"`); w.Code != 204 {
		t.Errorf("delete with the current ETag: %d", w.Code)
	}
	if w := do(h, "POST", path+"/restore", ""); w.Code != 200 || w.Header().Get("ETag") != `"5"` {
		t.Errorf("restore: %d %q", w.Code, w.Header().Get("ETag"))
	}
}

// TestConcurrentPatches is the lost update: patches of different fields, made at
// the same time on the same version, are not all taken: one wins, the others are
// refused with 412 and none is half done.
func TestConcurrentPatches(t *testing.T) {
	t.Parallel()
	h := newServer(t)
	id := create(t, h, `{"number":"A"}`)
	patches := []string{`{"total":7}`, `{"paid":true}`, `{"contact":"a@example.com"}`, `{"phone":"+84901234567"}`,
		`{"website":"https://example.com"}`, `{"domain":"example.com"}`}
	var wg sync.WaitGroup
	var won, refused atomic.Int32
	for _, p := range patches {
		wg.Go(func() {
			switch w := send(h, "PATCH", "/orders/"+id, p, "If-Match", `"1"`); w.Code {
			case 200:
				won.Add(1)
			case 412:
				refused.Add(1)
			default:
				t.Errorf("PATCH %s: %d %s", p, w.Code, w.Body)
			}
		})
	}
	wg.Wait()
	if won.Load() != 1 || refused.Load() != int32(len(patches)-1) {
		t.Errorf("%d won, %d refused, want 1 and %d", won.Load(), refused.Load(), len(patches)-1)
	}
	if w := do(h, "GET", "/orders/"+id, ""); w.Header().Get("ETag") != `"2"` {
		t.Errorf("ETag %q, want one write", w.Header().Get("ETag"))
	}
}

func TestHandlerRejectsBadResources(t *testing.T) {
	t.Parallel()
	if _, err := Handler([]model.Resource{order, order}, testdb.NewStore(t, order)); err == nil {
		t.Fatal("want error for duplicate resources")
	}
}

// TestHandlerMatchesSpec sends a request for every operation in the spec and
// requires the answer to be a status the spec documents for that operation.
func TestHandlerMatchesSpec(t *testing.T) {
	t.Parallel()
	raw, err := OpenAPI([]model.Resource{order})
	if err != nil {
		t.Fatal(err)
	}
	var spec struct {
		Paths map[string]map[string]json.RawMessage `json:"paths"`
	}
	if err := json.Unmarshal(raw, &spec); err != nil {
		t.Fatal(err)
	}
	h := newServer(t)
	ops := 0
	for path, item := range spec.Paths {
		for method, rawOp := range item {
			if method == "parameters" {
				continue
			}
			var op struct {
				Responses map[string]json.RawMessage `json:"responses"`
			}
			unmarshal(t, rawOp, &op)
			ops++
			w := do(h, strings.ToUpper(method), strings.ReplaceAll(path, "{id}", "42"), `{}`)
			if _, ok := op.Responses[strconv.Itoa(w.Code)]; !ok {
				t.Errorf("%s %s: status %d is not documented in the spec", method, path, w.Code)
			}
			if w.Code >= 400 && w.Header().Get("Content-Type") != "application/problem+json" {
				t.Errorf("%s %s: error answer is %q, want application/problem+json", method, path, w.Header().Get("Content-Type"))
			}
		}
	}
	if ops != 10 { // the 9 of the table and the entry of the service
		t.Errorf("spec has %d operations, want 10", ops)
	}
}

func TestPagination(t *testing.T) {
	t.Parallel()
	h := newServer(t)
	if w := do(h, "GET", "/orders", ""); !strings.Contains(w.Body.String(), `"items":[]`) {
		t.Fatalf("empty list: %s", w.Body)
	}
	for i := 1; i <= 5; i++ {
		do(h, "POST", "/orders", fmt.Sprintf(`{"number":"n%d"}`, i))
	}
	var got []string
	cursor, pages := "", 0
	for ; pages < 10; pages++ {
		path := "/orders?limit=2"
		if cursor != "" {
			path += "&cursor=" + cursor
		}
		w := do(h, "GET", path, "")
		var page struct {
			Items []model.Record
			Next  string
		}
		if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil || w.Code != 200 {
			t.Fatalf("page %d: %d %s", pages, w.Code, w.Body)
		}
		for _, r := range page.Items {
			got = append(got, r["number"].(string))
		}
		if page.Next == "" {
			pages++
			break
		}
		cursor = page.Next
	}
	if strings.Join(got, ",") != "n1,n2,n3,n4,n5" || pages != 3 {
		t.Fatalf("got %v in %d pages, want n1..n5 in 3", got, pages)
	}

	// a cursor whose record was deleted still continues after it
	w := do(h, "GET", "/orders?limit=1", "")
	var first struct {
		Items []model.Record
		Next  string
	}
	unmarshal(t, w.Body.Bytes(), &first)
	do(h, "DELETE", "/orders/"+first.Items[0]["id"].(string), "")
	w = do(h, "GET", "/orders?limit=1&cursor="+first.Next, "")
	if !strings.Contains(w.Body.String(), `"n2"`) {
		t.Fatalf("after deleting the cursor record: %s", w.Body)
	}

	for _, q := range []string{"limit=0", "limit=201", "limit=abc", "limit=-1", "limit=", "cursor=zzz", "cursor=0", "cursor=-3", "sort=number"} {
		if w := do(h, "GET", "/orders?"+q, ""); w.Code != 400 {
			t.Errorf("%s: want 400, got %d", q, w.Code)
		}
	}
	if w := do(h, "GET", "/orders?limit=200", ""); w.Code != 200 {
		t.Errorf("limit=200: %d", w.Code)
	}
}

func TestPatch(t *testing.T) {
	t.Parallel()
	h := newServer(t)
	w := do(h, "POST", "/orders", `{"number":"A","total":10,"paid":true}`)
	var c model.Record
	unmarshal(t, w.Body.Bytes(), &c)
	path := "/orders/" + c["id"].(string)
	get := func() string { return do(h, "GET", path, "").Body.String() }

	if w := do(h, "PATCH", path, `{"total":20}`); w.Code != 200 ||
		!strings.Contains(w.Body.String(), `"total":20`) || !strings.Contains(w.Body.String(), `"number":"A"`) ||
		!strings.Contains(w.Body.String(), `"paid":true`) {
		t.Fatalf("set one field, keep the rest: %d %s", w.Code, w.Body)
	}
	if w := do(h, "PATCH", path, `{}`); w.Code != 200 || !strings.Contains(w.Body.String(), `"total":20`) {
		t.Fatalf("empty patch: %d %s", w.Code, w.Body)
	}
	if w := do(h, "PATCH", path, `{"id":"zzz","paid":null}`); w.Code != 200 ||
		strings.Contains(w.Body.String(), "paid") || strings.Contains(w.Body.String(), "zzz") {
		t.Fatalf("null removes, id ignored: %d %s", w.Code, w.Body)
	}
	before := get()
	for name, body := range map[string]string{
		"remove required": `{"number":null}`,
		"unknown field":   `{"extra":1}`,
		"unknown null":    `{"extra":null}`,
		"wrong type":      `{"total":"x"}`,
		"not an object":   `[1]`,
	} {
		if w := do(h, "PATCH", path, body); w.Code != 400 {
			t.Errorf("%s: want 400, got %d", name, w.Code)
		}
	}
	if get() != before {
		t.Errorf("a rejected patch changed the record: %s", get())
	}
	if w := do(h, "PATCH", "/orders/nope", `{"total":1}`); w.Code != 404 {
		t.Errorf("patch missing: %d", w.Code)
	}
}

// create posts a record and returns its id.
func create(t *testing.T, h http.Handler, body string) string {
	t.Helper()
	w := do(h, "POST", "/orders", body)
	var rec model.Record
	if err := json.Unmarshal(w.Body.Bytes(), &rec); err != nil || w.Code != 201 {
		t.Fatalf("create %s: %d %s", body, w.Code, w.Body)
	}
	return rec["id"].(string)
}

func TestSoftDeleteAndRestore(t *testing.T) {
	t.Parallel()
	h := newServer(t)
	create(t, h, `{"number":"n1"}`)
	id2 := create(t, h, `{"number":"n2"}`)
	id3 := create(t, h, `{"number":"n3"}`)
	if w := do(h, "DELETE", "/orders/"+id2, `{"number":"n2"}`); w.Code != 204 { // a delete is no action that could take a member: the body is not read
		t.Fatalf("delete: %d", w.Code)
	}
	if w := do(h, "GET", "/orders", ""); strings.Contains(w.Body.String(), "n2") {
		t.Fatalf("deleted record in list: %s", w.Body)
	}
	for _, m := range []string{"GET", "DELETE"} {
		if w := do(h, m, "/orders/"+id2, ""); w.Code != 404 {
			t.Errorf("%s deleted: %d", m, w.Code)
		}
	}
	for _, m := range []string{"PUT", "PATCH"} {
		if w := do(h, m, "/orders/"+id2, `{"number":"x"}`); w.Code != 404 {
			t.Errorf("%s deleted: %d", m, w.Code)
		}
	}
	// pagination skips the deleted record
	var first struct{ Next string }
	unmarshal(t, do(h, "GET", "/orders?limit=1", "").Body.Bytes(), &first)
	if w := do(h, "GET", "/orders?limit=1&cursor="+first.Next, ""); !strings.Contains(w.Body.String(), `"n3"`) {
		t.Errorf("page after n1 should skip the deleted n2: %s", w.Body)
	}

	if w := do(h, "POST", "/orders/"+id2+"/restore", ""); w.Code != 200 || !strings.Contains(w.Body.String(), `"n2"`) ||
		strings.Contains(w.Body.String(), "deleted_") {
		t.Fatalf("restore: %d %s", w.Code, w.Body)
	}
	if w := do(h, "GET", "/orders/"+id2, ""); w.Code != 200 {
		t.Errorf("get after restore: %d", w.Code)
	}
	w := do(h, "GET", "/orders", "")
	if b := w.Body.String(); strings.Index(b, "n1") >= strings.Index(b, "n2") || strings.Index(b, "n2") >= strings.Index(b, "n3") {
		t.Errorf("restored record lost its place: %s", b)
	}
	// restoring what is not deleted is not an error, and changes nothing
	before := do(h, "GET", "/orders/"+id3, "").Body.String()
	if w := do(h, "POST", "/orders/"+id3+"/restore", ""); w.Code != 200 || w.Body.String() != before {
		t.Errorf("restore of a live record: %d %s", w.Code, w.Body)
	}
	if w := do(h, "POST", "/orders/99/restore", ""); w.Code != 404 {
		t.Errorf("restore of an id that was never one: %d", w.Code)
	}
}

var uuidV4 = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

func asActor(h http.Handler, id string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.ServeHTTP(w, r.WithContext(model.WithActor(r.Context(), model.Actor{ID: id})))
	})
}

func TestSystemFields(t *testing.T) {
	t.Parallel()
	h := newServer(t)
	ann, bob := asActor(h, "ann"), asActor(h, "bob")
	get := func(id string) model.Record {
		var rec model.Record
		unmarshal(t, do(h, "GET", "/orders/"+id, "").Body.Bytes(), &rec)
		return rec
	}

	// a client cannot write system fields, and the id is a UUID v4
	id := create(t, ann, `{"number":"A","created_by":"mallory","deleted_at":"2020-01-01T00:00:00Z"}`)
	rec := get(id)
	if !uuidV4.MatchString(id) || rec["created_by"] != "ann" || rec["updated_by"] != "ann" || rec["deleted_at"] != nil {
		t.Fatalf("after create: %v", rec)
	}
	created, err := time.Parse(time.RFC3339Nano, rec["created_at"].(string))
	if err != nil || rec["updated_at"] != rec["created_at"] {
		t.Fatalf("created_at %v, updated_at %v (%v)", rec["created_at"], rec["updated_at"], err)
	}

	// PUT and PATCH by someone else move updated_*, never created_*; an id in the body is ignored
	for _, req := range [][2]string{{"PUT", `{"number":"B","id":"x"}`}, {"PATCH", `{"total":5,"id":"x"}`}} {
		if w := do(bob, req[0], "/orders/"+id, req[1]); w.Code != 200 {
			t.Fatalf("%s: %d %s", req[0], w.Code, w.Body)
		}
		rec = get(id)
		upd, _ := time.Parse(time.RFC3339Nano, rec["updated_at"].(string))
		if rec["id"] != id || rec["created_by"] != "ann" || rec["created_at"] != created.UTC().Format(time.RFC3339Nano) ||
			rec["updated_by"] != "bob" || upd.Before(created) {
			t.Fatalf("after %s: %v", req[0], rec)
		}
	}

	// delete and restore: the restorer is updated_by, deleted_* is gone
	do(ann, "DELETE", "/orders/"+id, "")
	if w := do(bob, "POST", "/orders/"+id+"/restore", ""); w.Code != 200 ||
		strings.Contains(w.Body.String(), "deleted_") || !strings.Contains(w.Body.String(), `"updated_by":"bob"`) {
		t.Fatalf("restore: %d %s", w.Code, w.Body)
	}

	// no actor: the _by fields are absent, not empty
	rec = get(create(t, h, `{"number":"C"}`))
	if _, ok := rec["created_by"]; ok || rec["created_at"] == nil {
		t.Fatalf("without an actor: %v", rec)
	}
}

// withType sends a body with the given Content-Type, or none when it is empty.
func withType(h http.Handler, method, path, body, contentType string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	h.ServeHTTP(w, req)
	return w
}

func TestContentTypeAndBodyShape(t *testing.T) {
	t.Parallel()
	h := newServer(t)
	const body = `{"number":"A"}`
	for ct, want := range map[string]int{
		"application/json":                  201,
		"application/json; charset=utf-8":   201,
		"APPLICATION/JSON":                  201,
		"":                                  415,
		"text/plain":                        415,
		"application/x-www-form-urlencoded": 415, // what curl -d sends by default
		"application/merge-patch+json":      415, // only PATCH takes it
		"not a media type":                  415,
	} {
		if w := withType(h, "POST", "/orders", body, ct); w.Code != want {
			t.Errorf("POST with Content-Type %q: want %d, got %d %s", ct, want, w.Code, w.Body)
		}
	}
	id := create(t, h, body)
	for ct, want := range map[string]int{"application/merge-patch+json": 200, "application/json": 200, "text/plain": 415, "": 415} {
		if w := withType(h, "PATCH", "/orders/"+id, `{"total":1}`, ct); w.Code != want {
			t.Errorf("PATCH with Content-Type %q: want %d, got %d", ct, want, w.Code)
		}
	}
	if w := withType(h, "PUT", "/orders/"+id, body, "application/merge-patch+json"); w.Code != 415 {
		t.Errorf("PUT with a merge patch type: %d", w.Code)
	}
	// requests without a body need no Content-Type
	if w := withType(h, "DELETE", "/orders/"+id, "", ""); w.Code != 204 {
		t.Errorf("DELETE: %d", w.Code)
	}
	if w := withType(h, "POST", "/orders/"+id+"/restore", "", ""); w.Code != 200 {
		t.Errorf("restore: %d", w.Code)
	}

	for name, b := range map[string]string{
		"two objects": `{"number":"A"}{"number":"B"}`,
		"text after":  `{"number":"A"} xyz`,
		"array after": `{"number":"A"} []`,
		"null":        `null`,
		"empty body":  ``,
		"a string":    `"x"`,
	} {
		if w := withType(h, "POST", "/orders", b, "application/json"); w.Code != 400 {
			t.Errorf("%s: want 400, got %d %s", name, w.Code, w.Body)
		}
	}
	if w := withType(h, "POST", "/orders", "{\"number\":\"A\"}\n  \n", "application/json"); w.Code != 201 {
		t.Errorf("trailing whitespace: %d %s", w.Code, w.Body)
	}
}

// failing is a Store whose reads fail.
type failing struct{ model.Store }

func (failing) View(context.Context, func(model.Tx) error) error { return errors.New("disk on fire") }

//testhygiene:serial slog.SetDefault: it reads the process log
func TestStoreErrorsAreLoggedNotShown(t *testing.T) {
	var logs bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	defer slog.SetDefault(old)

	h, err := Handler([]model.Resource{order}, failing{testdb.NewStore(t, order)})
	if err != nil {
		t.Fatal(err)
	}
	w := do(h, "GET", "/orders/00000000-0000-4000-8000-000000000000?contact=secret%40example.com", "")
	if w.Code != 500 || strings.Contains(w.Body.String(), "disk on fire") {
		t.Fatalf("the client sees: %d %s", w.Code, w.Body)
	}
	for _, want := range []string{"disk on fire", "resource=order", "method=GET", "path=/orders/00000000-0000-4000-8000-000000000000"} {
		if !strings.Contains(logs.String(), want) {
			t.Errorf("the log lacks %q: %s", want, logs.String())
		}
	}
	if strings.Contains(logs.String(), "secret") {
		t.Errorf("the query string reached the log: %s", logs.String())
	}
}

// TestAnIntKeepsToWhatJSONReadersKeep: RFC 7493 numbers, ±(2^53−1), in a body, a filter, a bound and the spec.
func TestAnIntKeepsToWhatJSONReadersKeep(t *testing.T) {
	t.Parallel()
	h := newServer(t)
	for body, want := range map[string]int{
		`{"number":"a","total":9007199254740991}`:    201,
		`{"number":"b","total":-9007199254740991}`:   201,
		`{"number":"c","total":9007199254740992}`:    400,
		`{"number":"d","total":-9007199254740992}`:   400,
		`{"number":"e","total":9223372036854775807}`: 400,
	} {
		if w := do(h, "POST", "/orders", body); w.Code != want {
			t.Errorf("%s: %d, want %d: %s", body, w.Code, want, w.Body)
		}
	}
	if w := do(h, "GET", "/orders?total_gte=9007199254740992", ""); w.Code != 400 {
		t.Errorf("a filter beyond the range: %d", w.Code)
	}
	if w := do(h, "GET", "/orders?total_gte=9007199254740991", ""); w.Code != 200 {
		t.Errorf("a filter at the range: %d", w.Code)
	}
	for name, f := range map[string]model.Field{"Min below": {Type: model.Int, Optional: true, Min: new(int64(-1 << 53))}, "Max above": {Type: model.Int, Optional: true, Max: new(int64(1 << 53))}} {
		f.Name = "a"
		if err := (model.Resource{Name: "t", Plural: "ts", Fields: []model.Field{f}}).Validate(); err == nil {
			t.Errorf("%s the range should be refused", name)
		}
	}
	if model.Types[model.Int].Schema["maximum"] != int64(model.MaxSafeInt) && model.Types[model.Int].Schema["maximum"] != model.MaxSafeInt {
		t.Errorf("the spec says %v", model.Types[model.Int].Schema["maximum"])
	}
}

func TestClientID(t *testing.T) {
	t.Parallel()
	h := newServer(t)
	const id = "3f2b8c1e-5d4a-4b7e-9a60-1c2d3e4f5a6b"
	if got := create(t, h, `{"number":"A","id":"`+id+`"}`); got != id {
		t.Fatalf("created %s, want the id sent", got)
	}
	for _, bad := range []string{
		"018f3b9e-7c1a-7a2b-8c3d-4e5f6a7b8c9d", // version 7
		"6ba7b810-9dad-11d1-80b4-00c04fd430c8", // version 1
		"00000000-0000-0000-0000-000000000000", // nil
		"3F2B8C1E-5D4A-4B7E-9A60-1C2D3E4F5A6B", // upper case
		"not-a-uuid",
	} {
		w := do(h, "POST", "/orders", `{"number":"B","id":"`+bad+`"}`)
		if w.Code != 400 || !strings.Contains(w.Body.String(), `"code":"invalid_id"`) || !strings.Contains(w.Body.String(), `"field":"/id"`) {
			t.Errorf("id %s: %d %s", bad, w.Code, w.Body)
		}
	}
	if w := do(h, "POST", "/orders", `{"number":"C","id":"`+id+`"}`); w.Code != 409 {
		t.Errorf("a taken id: %d %s", w.Code, w.Body)
	}
}
