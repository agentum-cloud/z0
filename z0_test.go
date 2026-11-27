// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"bytes"
	"context"
	"flag"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/memstore"
	"github.com/agentum-cloud/z0/internal/migrate"
)

var update = flag.Bool("update", false, "rewrite testdata golden files")

// Order is the schema of the tests; its DDL is testdata/order.sql.
type Order struct{ Schema }

func (Order) Fields() []Field {
	return []Field{
		String("number").MaxLen(100).Filter(),
		Int("total").Optional().Filter(),
		Bool("paid").Optional().Filter(),
		Time("placed_at").Optional().Filter(),
		Email("contact").Optional().Filter(),
		Phone("phone").Optional(),
		URL("website").Optional(),
		Domain("domain").Optional(),
	}
}

func handlerFor(t *testing.T, schemas []any, opts ...Option) http.Handler {
	t.Helper()
	rs, err := resources(schemas)
	if err != nil {
		t.Fatal(err)
	}
	h, err := newHandler(rs, memstore.New(rs...), newConfig(opts))
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func call(h http.Handler, method, path, body string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	h.ServeHTTP(w, req)
	return w
}

func TestPostThenGet(t *testing.T) {
	h := handlerFor(t, []any{Order{}})
	w := call(h, "POST", "/orders", `{"number":"A1"}`)
	if w.Code != 201 {
		t.Fatalf("POST: %d %s", w.Code, w.Body)
	}
	loc := w.Header().Get("Location")
	if g := call(h, "GET", loc, ""); g.Code != 200 || !strings.Contains(g.Body.String(), `"A1"`) {
		t.Fatalf("GET %s: %d %s", loc, g.Code, g.Body)
	}
	if w := call(h, "POST", "/orders", `{}`); w.Code != 422 && w.Code != 400 {
		t.Errorf("a required field left out: %d", w.Code)
	}
}

func TestOpenAPIIsServed(t *testing.T) {
	w := call(handlerFor(t, []any{Order{}}), "GET", "/openapi.json", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), "/orders") {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}

func TestTheExplorerIsOnUnlessRemoved(t *testing.T) {
	on := call(handlerFor(t, []any{Order{}}), "GET", "/_explorer", "")
	if on.Code != 200 || !strings.HasPrefix(on.Header().Get("Content-Type"), "text/html") {
		t.Fatalf("%d %q", on.Code, on.Header().Get("Content-Type"))
	}
	if w := call(handlerFor(t, []any{Order{}}, WithoutExplorer()), "GET", "/_explorer", ""); w.Code != 404 {
		t.Errorf("without the explorer: %d", w.Code)
	}
}

func TestWithBasePath(t *testing.T) {
	h := handlerFor(t, []any{Order{}}, WithBasePath("/api"))
	w := call(h, "GET", "/", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), "/api/orders") {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}

// What the DDL of the tests' schema is.
func TestDDLGolden(t *testing.T) {
	rs, err := resources([]any{Order{}})
	if err != nil {
		t.Fatal(err)
	}
	got, err := migrate.DDL(rs)
	if err != nil {
		t.Fatal(err)
	}
	const golden = "testdata/order.sql"
	if *update {
		if err := os.WriteFile(golden, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}
	if got != string(want) {
		t.Fatalf("DDL differs from %s; rerun with -update and review the diff", golden)
	}
}

type noEmbed struct{}
type noFields struct{ Schema }
type nilField struct{ Schema }

func (nilField) Fields() []Field { return []Field{nil} }

type badValues struct{ Schema }

func (badValues) Fields() []Field { return []Field{String("a").Values("x")} }

type bareEnum struct{ Schema }

func (bareEnum) Fields() []Field { return []Field{Enum("a")} }

func TestABadSchemaIsRefusedByName(t *testing.T) {
	for _, tc := range []struct {
		schema any
		want   string
	}{
		{noEmbed{}, "noEmbed"}, {noFields{}, "noFields"}, {nilField{}, `"nil_field"`},
		{badValues{}, `"bad_values"`}, {bareEnum{}, `"bare_enum"`}, {42, "int"},
	} {
		if _, err := resources([]any{tc.schema}); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%T: %v", tc.schema, err)
		}
	}
	if _, err := resources(nil); err == nil || !strings.Contains(err.Error(), "z0.Run(schema.All)") {
		t.Errorf("an empty list: %v", err)
	}
}

type (
	APIKey         struct{ Schema }
	HTTPServer     struct{ Schema }
	UserID         struct{ Schema }
	XMLHTTPRequest struct{ Schema }
	PDFs           struct{ Schema }
	OAuth2Token    struct{ Schema }
	V2Order        struct{ Schema }
	Category       struct{ Schema }
	Address        struct{ Schema }
	Status         struct{ Schema }
	Box            struct{ Schema }
	Analysis       struct{ Schema }
	Quiz           struct{ Schema }
	Person         struct{ Schema }
	Child          struct{ Schema }
	Index          struct{ Schema }
	News           struct{ Schema }
)

func (APIKey) Fields() []Field         { return []Field{String("a")} }
func (HTTPServer) Fields() []Field     { return []Field{String("a")} }
func (UserID) Fields() []Field         { return []Field{String("a")} }
func (XMLHTTPRequest) Fields() []Field { return []Field{String("a")} }
func (PDFs) Fields() []Field           { return []Field{String("a")} }
func (OAuth2Token) Fields() []Field    { return []Field{String("a")} }
func (V2Order) Fields() []Field        { return []Field{String("a")} }
func (Category) Fields() []Field       { return []Field{String("a")} }
func (Address) Fields() []Field        { return []Field{String("a")} }
func (Status) Fields() []Field         { return []Field{String("a")} }
func (Box) Fields() []Field            { return []Field{String("a")} }
func (Analysis) Fields() []Field       { return []Field{String("a")} }
func (Quiz) Fields() []Field           { return []Field{String("a")} }
func (Person) Fields() []Field         { return []Field{String("a")} }
func (Child) Fields() []Field          { return []Field{String("a")} }
func (Index) Fields() []Field          { return []Field{String("a")} }
func (News) Fields() []Field           { return []Field{String("a")} }

// A name or a plural is a table: a library upgrade must not rename one.
func TestNamesAndPluralsAreFixed(t *testing.T) {
	for _, tc := range []struct {
		schema       any
		name, plural string
	}{
		{APIKey{}, "api_key", "api_keys"}, {HTTPServer{}, "http_server", "http_servers"}, {UserID{}, "user_id", "user_ids"},
		{XMLHTTPRequest{}, "xmlhttp_request", "xmlhttp_requests"}, {PDFs{}, "pd_fs", "pd_fs"}, {OAuth2Token{}, "oauth2token", "oauth2tokens"},
		{V2Order{}, "v2order", "v2orders"}, {Category{}, "category", "categories"}, {Address{}, "address", "addresses"},
		{Status{}, "status", "statuses"}, {Box{}, "box", "boxes"}, {Analysis{}, "analysis", "analyses"}, {Quiz{}, "quiz", "quizzes"},
		{Person{}, "person", "people"}, {Child{}, "child", "children"}, {Index{}, "index", "indices"}, {News{}, "news", "news"},
	} {
		r, _, err := resourceOf(tc.schema)
		if err != nil || r.Name != tc.name || r.Plural != tc.plural {
			t.Errorf("%T: %q %q %v, want %q %q", tc.schema, r.Name, r.Plural, err, tc.name, tc.plural)
		}
	}
}

type Octopus struct{ Schema }

func (Octopus) Fields() []Field { return []Field{String("a")} }
func (Octopus) Plural() string  { return "octopodes" }

func TestPluralCanBeOverridden(t *testing.T) {
	if r, _, err := resourceOf(Octopus{}); err != nil || r.Plural != "octopodes" {
		t.Errorf("%q %v", r.Plural, err)
	}
}

// safeBuffer is read by a test while run writes it.
type safeBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *safeBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}
func (s *safeBuffer) String() string { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

func env(kv map[string]string) func(string) string { return func(k string) string { return kv[k] } }

func TestRunExitCodes(t *testing.T) {
	var out, errb bytes.Buffer
	ctx := context.Background()
	if c := run(ctx, []string{"migrate"}, env(nil), nil, &out, &errb, []any{Order{}}); c != 2 {
		t.Errorf("an unknown command: %d", c)
	}
	if c := run(ctx, nil, env(map[string]string{"Z0_STORE": "memory"}), nil, &out, &errb, nil); c != 1 {
		t.Errorf("an empty list: %d", c)
	}
	if c := run(ctx, nil, env(map[string]string{"Z0_STORE": "memory"}), nil, &out, &errb, []any{noEmbed{}}); c != 1 {
		t.Errorf("a bad schema: %d", c)
	}
	errb.Reset()
	if c := run(ctx, nil, env(nil), nil, &out, &errb, []any{Order{}}); c != 1 || !strings.Contains(errb.String(), "Z0_STORE=memory") {
		t.Errorf("no store: %d %q", c, errb.String())
	}
}

func TestRunServesAndStopsCleanly(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	var out, errb safeBuffer
	code := make(chan int, 1)
	go func() {
		code <- run(ctx, []string{"serve"}, env(map[string]string{"Z0_STORE": "memory", "PORT": "0"}), nil, &out, &errb, []any{Order{}})
	}()
	for !strings.Contains(out.String(), "serving on") {
		select {
		case c := <-code:
			t.Fatalf("exit %d: %s", c, errb.String())
		case <-time.After(10 * time.Millisecond):
		}
	}
	cancel()
	if c := <-code; c != 0 {
		t.Errorf("a clean shutdown: %d %s", c, errb.String())
	}
}

type kindSchema struct{ Schema }

func (kindSchema) Fields() []Field {
	nfd := "cafe" + string(rune(0x301))
	return []Field{Enum("kind").Values(nfd, "plain").Default(nfd).Optional()}
}

// A Default and the Values of an Enum written as e and an accent are held and shown as one letter.
func TestEnumAndDefaultAreNFC(t *testing.T) {
	rs, err := resources([]any{kindSchema{}})
	if err != nil {
		t.Fatal(err)
	}
	h, err := newHandler(rs, memstore.New(rs...), newConfig(nil))
	if err != nil {
		t.Fatal(err)
	}
	nfc := "caf" + string(rune(0xe9))
	for _, body := range []string{`{}`, `{"kind":"` + nfc + `"}`, `{"kind":"cafe` + string(rune(0x301)) + `"}`} {
		w := httptest.NewRecorder()
		req := httptest.NewRequest("POST", "/kind_schemas", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		h.ServeHTTP(w, req)
		if w.Code != 201 || !strings.Contains(w.Body.String(), `"kind":"`+nfc+`"`) {
			t.Errorf("%s: %d %s", body, w.Code, w.Body)
		}
	}
}

type Bounded struct{ Schema }

func (Bounded) Fields() []Field {
	return []Field{
		String("code").MinLen(2).MaxLen(4),
		Int("qty").Min(1).Max(10),
	}
}

// The limits a field declares are the limits of a write: a value on the bound passes, one past it answers 400 and names the field.
func TestMinLenMaxLenMinAndMaxBoundAWrite(t *testing.T) {
	h := handlerFor(t, []any{Bounded{}})
	for name, c := range map[string]struct {
		body  string
		code  int
		field string
	}{
		"on the lower bounds": {`{"code":"ab","qty":1}`, 201, ""},
		"on the upper bounds": {`{"code":"abcd","qty":10}`, 201, ""},
		"code too short":      {`{"code":"a","qty":5}`, 400, "/code"},
		"code too long":       {`{"code":"abcde","qty":5}`, 400, "/code"},
		"qty below Min":       {`{"code":"ab","qty":0}`, 400, "/qty"},
		"qty above Max":       {`{"code":"ab","qty":11}`, 400, "/qty"},
	} {
		w := call(h, "POST", "/boundeds", c.body)
		if w.Code != c.code || (c.field != "" && !strings.Contains(w.Body.String(), `"field":"`+c.field+`"`)) {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
	}
}
