package main

import (
	"bytes"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/examples/orders/z0/schema"
)

// fixtureDir is where the TypeScript client of contrib/ui keeps the documents this app answers: its OpenAPI document and the exchanges
// its tests replay.
const fixtureDir = "../../contrib/ui/web/src/sdk/__fixtures__"

const vnd = "application/vnd.z0+json"

// uiSeed is the policy of the app plus one row that lets any person read an order with two fields, so a second reader meets a masked record.
func uiSeed(t *testing.T) []byte {
	t.Helper()
	raw, err := os.ReadFile("policy/seed.json")
	if err != nil {
		t.Fatal(err)
	}
	var tables []map[string]any
	if err := json.Unmarshal(raw, &tables); err != nil {
		t.Fatal(err)
	}
	peek := `{"key":"peek","then":{"effect":"allow","fields":["number","status"]},"when":{"all":[` +
		`{"field":"$request.action","in":["get","list"]},{"field":"$request.kind","eq":"person"}]}}`
	for _, tb := range tables {
		if tb["resource"] != "order" {
			continue
		}
		table := tb["table"].(map[string]any)
		table["outputs"] = append(table["outputs"].([]any), map[string]any{"name": "fields", "type": "list"})
		var row map[string]any
		if err := json.Unmarshal([]byte(peek), &row); err != nil {
			t.Fatal(err)
		}
		table["rows"] = append(table["rows"].([]any), row)
	}
	out, err := json.Marshal(tables)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// exchange is one request and the answer to it, as the client of the TypeScript SDK sees them.
type exchange struct {
	Request  sent     `json:"request"`
	Response received `json:"response"`
}

type sent struct {
	Method  string            `json:"method"`
	Path    string            `json:"path"`
	Headers map[string]string `json:"headers,omitempty"`
	Body    json.RawMessage   `json:"body,omitempty"`
}

type received struct {
	Status  int               `json:"status"`
	Headers map[string]string `json:"headers"`
	Body    json.RawMessage   `json:"body,omitempty"`
}

// keep are the headers of an answer a client reads; the others are dropped (dates, lengths, security headers).
var keep = []string{"Content-Type", "ETag", "Link", "Location", "Idempotent-Replayed", "WWW-Authenticate", "Retry-After", "Cache-Control"}

type recorder struct {
	t    *testing.T
	base string
	out  map[string]exchange
}

// do sends one request as tok (no token when empty), records it under name when name is not empty, and returns the answer.
func (r *recorder) do(name, tok, method, path, body string, hdr ...string) (int, []byte) {
	r.t.Helper()
	req, err := http.NewRequest(method, r.base+path, strings.NewReader(body))
	if err != nil {
		r.t.Fatal(err)
	}
	sentHdr := map[string]string{"Accept": vnd}
	req.Header.Set("Accept", vnd)
	if body != "" {
		ct := "application/json"
		if method == "PATCH" {
			ct = "application/merge-patch+json"
		}
		req.Header.Set("Content-Type", ct)
		sentHdr["Content-Type"] = ct
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
		sentHdr[hdr[i]] = hdr[i+1]
	}
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok) // the token is not recorded: a client of the app has the session cookie, not this header
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		r.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	got, err := io.ReadAll(resp.Body)
	if err != nil {
		r.t.Fatal(err)
	}
	if name != "" {
		ex := exchange{Request: sent{Method: method, Path: path, Headers: sentHdr}, Response: received{Status: resp.StatusCode, Headers: map[string]string{}}}
		if body != "" {
			ex.Request.Body = json.RawMessage(body)
		}
		for _, h := range keep {
			if v := resp.Header.Get(h); v != "" {
				ex.Response.Headers[h] = v
			}
		}
		if len(got) > 0 {
			ex.Response.Body = json.RawMessage(got)
		}
		r.out[name] = ex
	}
	return resp.StatusCode, got
}

// indent is the form the fixture files are kept in.
func indent(t *testing.T, raw []byte) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := json.Indent(&b, raw, "", "  "); err != nil {
		t.Fatalf("not JSON: %v", err)
	}
	b.WriteByte('\n')
	return b.Bytes()
}

var (
	idPattern     = regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)
	cursorPattern = regexp.MustCompile(`cursor=[^&"]*`)
)

// shape is what an exchange keeps from one recording to the next: its request with ids and cursors masked, its status, the names of the
// headers it answers, the codes in its body and every path of keys of its body. Ids, times, cursors and versions are not in it.
type shape struct {
	Method  string   `json:"method"`
	Path    string   `json:"path"`
	Status  int      `json:"status"`
	Headers []string `json:"headers"`
	Codes   []string `json:"codes"`
	Keys    []string `json:"keys"`
}

func shapeOf(t *testing.T, ex exchange) shape {
	t.Helper()
	s := shape{Method: ex.Request.Method, Status: ex.Response.Status, Headers: []string{}, Codes: []string{}, Keys: []string{}}
	s.Path = cursorPattern.ReplaceAllString(idPattern.ReplaceAllString(ex.Request.Path, "<id>"), "cursor=<cursor>")
	for h := range ex.Response.Headers {
		s.Headers = append(s.Headers, h)
	}
	if len(ex.Response.Body) > 0 {
		var body any
		if err := json.Unmarshal(ex.Response.Body, &body); err != nil {
			t.Fatalf("an answer that is not JSON: %v: %s", err, ex.Response.Body)
		}
		keys, codes := map[string]bool{}, map[string]bool{}
		var walk func(v any, path string)
		walk = func(v any, path string) {
			switch x := v.(type) {
			case map[string]any:
				for k, y := range x {
					keys[path+"."+k] = true
					if c, ok := y.(string); ok && k == "code" {
						codes[c] = true
					}
					walk(y, path+"."+k)
				}
			case []any:
				for _, y := range x {
					walk(y, path+"[]")
				}
			}
		}
		walk(body, "")
		s.Keys, s.Codes = slices.Sorted(maps.Keys(keys)), slices.Sorted(maps.Keys(codes))
	}
	slices.Sort(s.Headers)
	return s
}

// TestTheUIFixturesAreTheAnswersOfThisApp keeps contrib/ui/web/src/sdk/__fixtures__ true. The app is run and every exchange recorded in
// memory on every run. The OpenAPI document there is the one this app answers now (the TypeScript types are generated from it), and each
// recorded exchange has the shape of the committed one: its status, the codes and the paths of keys of its body (ids, times and cursors
// change at every recording and are not compared). The test fails when one differs. Z0_UI_FIXTURES=1 writes the document and the exchanges.
func TestTheUIFixturesAreTheAnswersOfThisApp(t *testing.T) {
	pool := database(t)
	app, err := z0.New(schema.All, z0.WithDecisionTables([]string{"alice", "bob"}), z0.WithSeed(uiSeed(t)), z0.WithPool(pool), z0.WithAuth(aud, verify, "https://idp.test"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	ts := httptest.NewServer(app)
	t.Cleanup(ts.Close)
	r := &recorder{t: t, base: ts.URL, out: map[string]exchange{}}

	rec := os.Getenv("Z0_UI_FIXTURES") != ""
	code, doc := r.do("", "ann", "GET", "/openapi.json", "", "Accept", "application/json")
	if code != 200 {
		t.Fatalf("/openapi.json: %d", code)
	}
	doc = indent(t, doc)
	file := filepath.Join(fixtureDir, "openapi.json")
	if !rec {
		want, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(want, doc) {
			t.Errorf("%s differs from the OpenAPI document of this app: run Z0_UI_FIXTURES=1 go test -run TestTheUIFixtures . here, then `pnpm run types` in contrib/ui/web", file)
		}
	}

	r.do("entry", "ann", "GET", "/", "")
	_, out := r.do("customer-created", "ann", "POST", "/customers", `{"name":"Ada","email":"ada@example.com"}`, "Idempotency-Key", "6f1c1e0a-3b0e-4a57-9d5c-0b1a2c3d4e50")
	cust := idOf(t, out)
	ids := make([]string, 5)
	for i, n := range []string{"SO-1", "SO-2", "SO-3", "SO-4", "SO-5"} {
		body := `{"number":"` + n + `","customer_id":"` + cust + `","total":` + string(rune('1'+i)) + `0,"contact":"ada@example.com","status":"new"}`
		nm := ""
		if i == 0 {
			nm = "order-created"
		}
		_, out := r.do(nm, "ann", "POST", "/orders", body, "Idempotency-Key", "9a3b0f1e-6c2d-4e8f-8a41-5d7e9c1b2a3"+string(rune('0'+i)))
		ids[i] = idOf(t, out)
	}
	r.do("order-created-replay", "ann", "POST", "/orders",
		`{"number":"SO-1","customer_id":"`+cust+`","total":10,"contact":"ada@example.com","status":"new"}`, "Idempotency-Key", "9a3b0f1e-6c2d-4e8f-8a41-5d7e9c1b2a30")

	_, p1 := r.do("list-page-1", "ann", "GET", "/orders?limit=2&sort=created_at", "")
	next := func(page []byte) string {
		var d struct {
			Links struct {
				Next struct{ Href string } `json:"next"`
			} `json:"_links"`
		}
		if err := json.Unmarshal(page, &d); err != nil {
			t.Fatal(err)
		}
		return d.Links.Next.Href
	}
	n2 := next(p1)
	_, p2 := r.do("list-page-2", "ann", "GET", n2, "")
	r.do("list-page-3", "ann", "GET", next(p2), "")

	_, got := r.do("record", "ann", "GET", "/orders/"+ids[0], "")
	var rcd struct {
		Controls map[string]struct{ Headers map[string]string } `json:"_controls"`
	}
	if err := json.Unmarshal(got, &rcd); err != nil {
		t.Fatal(err)
	}
	stale := rcd.Controls["patch"].Headers["If-Match"]
	r.do("patch-ok", "ann", "PATCH", "/orders/"+ids[0], `{"status":"paid","total":15}`, "If-Match", stale, "Idempotency-Key", "1d2c3b4a-5e6f-4a7b-8c9d-0e1f2a3b4c5d")
	r.do("patch-replay", "ann", "PATCH", "/orders/"+ids[0], `{"status":"paid","total":15}`, "If-Match", stale, "Idempotency-Key", "1d2c3b4a-5e6f-4a7b-8c9d-0e1f2a3b4c5d")
	r.do("patch-412", "ann", "PATCH", "/orders/"+ids[0], `{"total":16}`, "If-Match", stale, "Idempotency-Key", "2e3d4c5b-6f7a-4b8c-9d0e-1f2a3b4c5d6e")
	r.do("create-invalid", "ann", "POST", "/orders", `{"customer_id":"`+cust+`","total":-1,"contact":"nope","status":"lost"}`)
	r.do("masked-record", "bob", "GET", "/orders/"+ids[0], "")
	r.do("masked-list", "bob", "GET", "/orders?limit=2&sort=created_at", "")
	r.do("no-token", "", "GET", "/orders", "")

	b, err := json.Marshal(r.out)
	if err != nil {
		t.Fatal(err)
	}
	if rec {
		if err := os.MkdirAll(fixtureDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, doc, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(fixtureDir, "exchanges.json"), indent(t, b), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	raw, err := os.ReadFile(filepath.Join(fixtureDir, "exchanges.json"))
	if err != nil {
		t.Fatal(err)
	}
	var committed map[string]exchange
	if err := json.Unmarshal(raw, &committed); err != nil {
		t.Fatal(err)
	}
	for _, name := range slices.Sorted(maps.Keys(r.out)) {
		want, ok := committed[name]
		if !ok {
			t.Errorf("exchange %s: this app answers it, exchanges.json has none: run Z0_UI_FIXTURES=1 go test -run TestTheUIFixtures . here", name)
			continue
		}
		got, was := shapeOf(t, r.out[name]), shapeOf(t, want)
		if g, w := mustJSON(t, got), mustJSON(t, was); g != w {
			t.Errorf("exchange %s: the app now answers\n%s\nexchanges.json holds\n%s\nrun Z0_UI_FIXTURES=1 go test -run TestTheUIFixtures . here, then the web tests", name, g, w)
		}
	}
	for name := range committed {
		if _, ok := r.out[name]; !ok {
			t.Errorf("exchange %s is in exchanges.json and this test no longer makes it", name)
		}
	}
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
