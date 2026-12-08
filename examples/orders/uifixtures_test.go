package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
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

// TestTheUIFixturesAreTheAnswersOfThisApp keeps contrib/ui/web/src/sdk/__fixtures__ true. The OpenAPI document there is the one this app
// answers now (the TypeScript types are generated from it): the test fails when they differ. Z0_UI_FIXTURES=1 writes the document and records
// the exchanges again (ids and times change at every recording).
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
	name := func(n string) string {
		if rec {
			return n
		}
		return ""
	}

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
			t.Fatalf("%s differs from the OpenAPI document of this app: run Z0_UI_FIXTURES=1 go test -run TestTheUIFixtures . here, then `pnpm run types` in contrib/ui/web", file)
		}
		return
	}

	r.do(name("entry"), "ann", "GET", "/", "")
	_, out := r.do(name("customer-created"), "ann", "POST", "/customers", `{"name":"Ada","email":"ada@example.com"}`, "Idempotency-Key", "6f1c1e0a-3b0e-4a57-9d5c-0b1a2c3d4e50")
	cust := idOf(t, out)
	ids := make([]string, 5)
	for i, n := range []string{"SO-1", "SO-2", "SO-3", "SO-4", "SO-5"} {
		body := `{"number":"` + n + `","customer_id":"` + cust + `","total":` + string(rune('1'+i)) + `0,"contact":"ada@example.com","status":"new"}`
		nm := ""
		if i == 0 {
			nm = "order-created"
		}
		_, out := r.do(name(nm), "ann", "POST", "/orders", body, "Idempotency-Key", "9a3b0f1e-6c2d-4e8f-8a41-5d7e9c1b2a3"+string(rune('0'+i)))
		ids[i] = idOf(t, out)
	}
	r.do(name("order-created-replay"), "ann", "POST", "/orders",
		`{"number":"SO-1","customer_id":"`+cust+`","total":10,"contact":"ada@example.com","status":"new"}`, "Idempotency-Key", "9a3b0f1e-6c2d-4e8f-8a41-5d7e9c1b2a30")

	_, p1 := r.do(name("list-page-1"), "ann", "GET", "/orders?limit=2&sort=created_at", "")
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
	_, p2 := r.do(name("list-page-2"), "ann", "GET", n2, "")
	r.do(name("list-page-3"), "ann", "GET", next(p2), "")

	_, got := r.do(name("record"), "ann", "GET", "/orders/"+ids[0], "")
	var rcd struct {
		Controls map[string]struct{ Headers map[string]string } `json:"_controls"`
	}
	if err := json.Unmarshal(got, &rcd); err != nil {
		t.Fatal(err)
	}
	stale := rcd.Controls["patch"].Headers["If-Match"]
	r.do(name("patch-ok"), "ann", "PATCH", "/orders/"+ids[0], `{"status":"paid","total":15}`, "If-Match", stale, "Idempotency-Key", "1d2c3b4a-5e6f-4a7b-8c9d-0e1f2a3b4c5d")
	r.do(name("patch-replay"), "ann", "PATCH", "/orders/"+ids[0], `{"status":"paid","total":15}`, "If-Match", stale, "Idempotency-Key", "1d2c3b4a-5e6f-4a7b-8c9d-0e1f2a3b4c5d")
	r.do(name("patch-412"), "ann", "PATCH", "/orders/"+ids[0], `{"total":16}`, "If-Match", stale, "Idempotency-Key", "2e3d4c5b-6f7a-4b8c-9d0e-1f2a3b4c5d6e")
	r.do(name("create-invalid"), "ann", "POST", "/orders", `{"customer_id":"`+cust+`","total":-1,"contact":"nope","status":"lost"}`)
	r.do(name("masked-record"), "bob", "GET", "/orders/"+ids[0], "")
	r.do(name("masked-list"), "bob", "GET", "/orders?limit=2&sort=created_at", "")
	r.do(name("no-token"), "", "GET", "/orders", "")

	if err := os.MkdirAll(fixtureDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, doc, 0o644); err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(r.out)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fixtureDir, "exchanges.json"), indent(t, b), 0o644); err != nil {
		t.Fatal(err)
	}
}
