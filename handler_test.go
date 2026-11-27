package z0

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

func newServer(t *testing.T) http.Handler {
	t.Helper()
	h, err := Handler([]Resource{order}, NewMemoryStore())
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func do(h http.Handler, method, path, body string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
	return w
}

func TestCRUD(t *testing.T) {
	h := newServer(t)

	w := do(h, "POST", "/orders", `{"number":"A-1","total":10}`)
	if w.Code != 201 {
		t.Fatalf("create: %d %s", w.Code, w.Body)
	}
	var created Record
	json.Unmarshal(w.Body.Bytes(), &created)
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
		"too large":       `{"number":"` + strings.Repeat("x", maxBody) + `"}`,
	} {
		if w := do(h, "POST", "/orders", body); w.Code != 400 {
			t.Errorf("%s: want 400, got %d", name, w.Code)
		}
	}
	if w := do(h, "POST", "/orders", `{"number":"a","placed_at":"2026-11-27T08:00:00Z","paid":true}`); w.Code != 201 {
		t.Errorf("good time and bool: %d %s", w.Code, w.Body)
	}
}

func TestProblemShape(t *testing.T) {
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
	h := newServer(t)
	long := strings.Repeat("a", 63)
	for domain, want := range map[string]int{
		"example.com":                       201,
		"mail.example.co.uk":                201,
		"xn--bcher-kva.de":                  201, // punycode of bücher.de
		"a-b.example.com":                   201,
		long + ".com":                       201,
		"localhost":                         400, // one label
		"Example.com":                       400, // uppercase
		"bücher.de":                         400, // not punycode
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

func TestMoney(t *testing.T) {
	h := newServer(t)
	for price, want := range map[string]int{
		`{"amount":1050,"currency":"USD"}`:                201,
		`{"amount":0,"currency":"VND"}`:                   201,
		`{"amount":-500,"currency":"EUR"}`:                201, // refund
		`{"amount":10.5,"currency":"USD"}`:                400, // minor units are whole
		`{"amount":"1050","currency":"USD"}`:              400,
		`{"amount":1050}`:                                 400,
		`{"currency":"USD"}`:                              400,
		`{"amount":1050,"currency":"usd"}`:                400,
		`{"amount":1050,"currency":"US"}`:                 400,
		`{"amount":1050,"currency":"USD","x":1}`:          400,
		`{"amount":9223372036854775808,"currency":"USD"}`: 400, // over int64
		`"10 USD"`: 400,
		`1050`:     400,
	} {
		body := `{"number":"A","price":` + price + `}`
		if w := do(h, "POST", "/orders", body); w.Code != want {
			t.Errorf("%s: want %d, got %d", price, want, w.Code)
		}
	}
	// the stored value comes back as sent
	w := do(h, "POST", "/orders", `{"number":"A","price":{"amount":1050,"currency":"USD"}}`)
	if !strings.Contains(w.Body.String(), `"price":{"amount":1050,"currency":"USD"}`) {
		t.Errorf("price not echoed: %s", w.Body)
	}
}

func TestHandlerRejectsBadResources(t *testing.T) {
	if _, err := Handler([]Resource{order, order}, NewMemoryStore()); err == nil {
		t.Fatal("want error for duplicate resources")
	}
}

// TestHandlerMatchesSpec sends a request for every operation in the spec and
// requires the answer to be a status the spec documents for that operation.
func TestHandlerMatchesSpec(t *testing.T) {
	raw, err := OpenAPI([]Resource{order})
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
			json.Unmarshal(rawOp, &op)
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
	if ops != 7 {
		t.Errorf("spec has %d operations, want 7", ops)
	}
}

func TestPagination(t *testing.T) {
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
			Items []Record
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
	var first struct{ Next string }
	json.Unmarshal(w.Body.Bytes(), &first)
	do(h, "DELETE", "/orders/"+first.Next, "")
	w = do(h, "GET", "/orders?limit=1&cursor="+first.Next, "")
	if !strings.Contains(w.Body.String(), `"n2"`) {
		t.Fatalf("after deleting the cursor record: %s", w.Body)
	}

	for _, q := range []string{"limit=0", "limit=201", "limit=abc", "limit=-1", "cursor=zzz", "cursor=0", "cursor=-3"} {
		if w := do(h, "GET", "/orders?"+q, ""); w.Code != 400 {
			t.Errorf("%s: want 400, got %d", q, w.Code)
		}
	}
	if w := do(h, "GET", "/orders?limit=200", ""); w.Code != 200 {
		t.Errorf("limit=200: %d", w.Code)
	}
}

// TestEveryTypeAcceptsASample catches a Type constant that has no entry in
// types, and an entry whose check rejects a valid value.
func TestEveryTypeAcceptsASample(t *testing.T) {
	samples := map[Type]any{
		String: "a",
		Int:    json.Number("1"),
		Bool:   true,
		Time:   "2026-11-27T08:00:00Z",
		Email:  "a@example.com",
		Phone:  "+84901234567",
		URL:    "https://example.com",
		Domain: "example.com",
		Money:  map[string]any{"amount": json.Number("1"), "currency": "USD"},
	}
	if len(types) != int(typeCount) {
		t.Errorf("%d entries in types for %d constants", len(types), typeCount)
	}
	for ty := Type(0); ty < typeCount; ty++ {
		info, ok := types[ty]
		v, hasSample := samples[ty]
		switch {
		case !ok:
			t.Errorf("type %d has no entry in types", ty)
		case info.schema == nil || info.check == nil:
			t.Errorf("type %d has an incomplete entry", ty)
		case !hasSample:
			t.Errorf("type %d has no sample here", ty)
		case !info.check(v):
			t.Errorf("type %d rejects its own sample", ty)
		}
	}
}

func TestPatch(t *testing.T) {
	h := newServer(t)
	w := do(h, "POST", "/orders", `{"number":"A","total":10,"paid":true}`)
	var c Record
	json.Unmarshal(w.Body.Bytes(), &c)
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

func TestSoftDeleteAndRestore(t *testing.T) {
	h := newServer(t)
	for _, n := range []string{"n1", "n2", "n3"} {
		do(h, "POST", "/orders", `{"number":"`+n+`"}`)
	}
	if w := do(h, "DELETE", "/orders/2", ""); w.Code != 204 {
		t.Fatalf("delete: %d", w.Code)
	}
	if w := do(h, "GET", "/orders", ""); strings.Contains(w.Body.String(), "n2") {
		t.Fatalf("deleted record in list: %s", w.Body)
	}
	for _, m := range []string{"GET", "DELETE"} {
		if w := do(h, m, "/orders/2", ""); w.Code != 404 {
			t.Errorf("%s deleted: %d", m, w.Code)
		}
	}
	for _, m := range []string{"PUT", "PATCH"} {
		if w := do(h, m, "/orders/2", `{"number":"x"}`); w.Code != 404 {
			t.Errorf("%s deleted: %d", m, w.Code)
		}
	}
	// pagination skips the deleted record
	if w := do(h, "GET", "/orders?limit=1&cursor=1", ""); !strings.Contains(w.Body.String(), `"n3"`) {
		t.Errorf("page after 1 should skip the deleted 2: %s", w.Body)
	}

	if w := do(h, "POST", "/orders/2/restore", ""); w.Code != 200 || !strings.Contains(w.Body.String(), `"n2"`) {
		t.Fatalf("restore: %d %s", w.Code, w.Body)
	}
	if w := do(h, "GET", "/orders/2", ""); w.Code != 200 {
		t.Errorf("get after restore: %d", w.Code)
	}
	w := do(h, "GET", "/orders", "")
	if b := w.Body.String(); !(strings.Index(b, "n1") < strings.Index(b, "n2") && strings.Index(b, "n2") < strings.Index(b, "n3")) {
		t.Errorf("restored record lost its place: %s", b)
	}
	for _, id := range []string{"2", "99"} { // live, and never existed
		if w := do(h, "POST", "/orders/"+id+"/restore", ""); w.Code != 404 {
			t.Errorf("restore %s: want 404, got %d", id, w.Code)
		}
	}
}
