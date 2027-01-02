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
	"strconv"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/examples/orders/z0/schema"
	"github.com/agentum-cloud/z0/internal/ownertest"
)

// fixtureDir is where the TypeScript client of contrib/ui keeps the documents this app answers: its OpenAPI document and the exchanges
// its tests replay.
const fixtureDir = "../../contrib/ui/web/packages/sdk/src/__fixtures__"

const vnd = "application/vnd.z0+json"

// uiRules is the rules of the app with what the browser tests and the fixtures need beside it. lan and ann do alone what takes two people: their orders are
// theirs to pay, and to edit once they are paid. Nobody else reads the orders of lan, so the lists the browser tests count stay as they were made. carol reads
// two fields of an order and does nothing with one, so there is a reader who meets a masked record.
func uiRules(t *testing.T) []byte {
	t.Helper()
	var tables []map[string]any
	if err := json.Unmarshal(rules, &tables); err != nil {
		t.Fatal(err)
	}
	const alone, notLans = `{"not":{"field":"$actor.id","in":["lan","ann","carol"]}}`, `{"field":"created_by","ne":"lan"}`
	more := map[string][]string{"not-by-who-wrote-it": {alone}, "paid-stays": {alone}, "persons-read-and-pay": {notLans, `{"field":"$actor.id","ne":"carol"}`}}
	for _, tb := range tables {
		if tb["resource"] != "order" {
			continue
		}
		table := tb["table"].(map[string]any)
		table["outputs"] = append(table["outputs"].([]any), map[string]any{"name": "fields", "type": "list"})
		for _, r := range table["rows"].([]any) {
			row := r.(map[string]any)
			for _, atom := range more[row["key"].(string)] {
				when := row["when"].(map[string]any)
				when["all"] = append(when["all"].([]any), json.RawMessage(atom))
			}
		}
		table["rows"] = append(table["rows"].([]any), json.RawMessage(`{"key":"peek","then":{"effect":"allow","fields":["number","status"]},"when":{"all":[`+
			`{"field":"$request.action","in":["get","list"]},{"field":"$actor.id","eq":"carol"},`+notLans+`]}}`))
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

// control is the If-Match a control of the document asks for.
func control(t *testing.T, doc []byte, name string) string {
	t.Helper()
	var d struct {
		Controls map[string]struct{ Headers map[string]string } `json:"_controls"`
	}
	if err := json.Unmarshal(doc, &d); err != nil {
		t.Fatal(err)
	}
	return d.Controls[name].Headers["If-Match"]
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
	timePattern   = regexp.MustCompile(`\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(\.\d+)?(Z|[+-]\d\d:\d\d)`)
	cursorPattern = regexp.MustCompile(`cursor=[^&"\\]*`)
)

// masked is one exchange as indented JSON, the keys of every object in order, with what changes from one recording to the next replaced:
// the cursors, then the ids (of a record, of a Location) and the times. Every other value is kept, so a status, a header value (the ETag is
// the version, which a recording repeats), a media type, a flag or a type that changes is a difference. The recorder keeps no Date header.
func masked(t *testing.T, ex exchange) string {
	t.Helper()
	raw, err := json.Marshal(ex)
	if err != nil {
		t.Fatal(err)
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil { // the bodies become values, so their escaping and key order are not compared
		t.Fatal(err)
	}
	if raw, err = json.MarshalIndent(v, "", " "); err != nil {
		t.Fatal(err)
	}
	s := cursorPattern.ReplaceAllString(string(raw), "cursor=<cursor>")
	return timePattern.ReplaceAllString(idPattern.ReplaceAllString(s, "<id>"), "<time>")
}

// firstDifference names the first line of two texts that differ.
func firstDifference(now, was string) string {
	a, b := strings.Split(now, "\n"), strings.Split(was, "\n")
	for i := range min(len(a), len(b)) {
		if a[i] != b[i] {
			return "line " + strconv.Itoa(i+1) + ": now " + strings.TrimSpace(a[i]) + ", file " + strings.TrimSpace(b[i])
		}
	}
	return "one is longer than the other"
}

// TestTheUIFixturesAreTheAnswersOfThisApp keeps contrib/ui/web/packages/sdk/src/__fixtures__ true. The app is run and every exchange
// recorded in memory on every run. The OpenAPI document there is the one this app answers now (the TypeScript types are generated from it), and each
// recorded exchange has the shape of the committed one: its status, the codes and the paths of keys of its body (ids, times and cursors
// change at every recording and are not compared). The test fails when one differs. Z0_UI_FIXTURES=1 writes the document and the exchanges.
func TestTheUIFixturesAreTheAnswersOfThisApp(t *testing.T) {
	t.Parallel()
	pool := database(t)
	app, err := z0.New(schema.All, z0.WithPool(pool), z0.WithAuth(aud, verify, "https://idp.test"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	if err := ownertest.PutInForce(app, ownertest.Bearer("alice"), uiRules(t)); err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(app)
	t.Cleanup(ts.Close)
	r := &recorder{t: t, base: ts.URL, out: map[string]exchange{}}

	rec := os.Getenv("Z0_UI_FIXTURES") != ""
	code, doc := r.do("", "ann", "GET", "/openapi.json", "", "Accept", "application/json")
	if code != 200 {
		t.Fatalf("/openapi.json: %d", code)
	}
	// Keep short arrays of names on one line so the SDK fixture fits in the tree.
	names := regexp.MustCompile(`\[\n +"[A-Za-z_0-9]+"(,\n +"[A-Za-z_0-9]+"){0,7}\n +\]`)
	doc = names.ReplaceAllFunc(indent(t, doc), func(list []byte) []byte {
		return []byte("[" + strings.Join(strings.Fields(string(list[1:len(list)-1])), " ") + "]")
	})
	// Keep simple type and constant schemas on one line too.
	simple := regexp.MustCompile(`\{\n +("(?:type|const)": "[A-Za-z_0-9]+")\n +\}`)
	doc = simple.ReplaceAll(doc, []byte(`{${1}}`))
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
	stale := control(t, got, "patch")
	r.do("patch-ok", "ann", "PATCH", "/orders/"+ids[0], `{"status":"paid","total":15}`, "If-Match", stale, "Idempotency-Key", "1d2c3b4a-5e6f-4a7b-8c9d-0e1f2a3b4c5d")
	r.do("patch-replay", "ann", "PATCH", "/orders/"+ids[0], `{"status":"paid","total":15}`, "If-Match", stale, "Idempotency-Key", "1d2c3b4a-5e6f-4a7b-8c9d-0e1f2a3b4c5d")
	r.do("patch-412", "ann", "PATCH", "/orders/"+ids[0], `{"total":16}`, "If-Match", stale, "Idempotency-Key", "2e3d4c5b-6f7a-4b8c-9d0e-1f2a3b4c5d6e")
	r.do("create-invalid", "ann", "POST", "/orders", `{"customer_id":"`+cust+`","total":-1,"contact":"nope","status":"lost"}`)
	r.do("masked-record", "carol", "GET", "/orders/"+ids[0], "")
	r.do("masked-list", "carol", "GET", "/orders?limit=2&sort=created_at", "")
	r.do("no-token", "", "GET", "/orders", "")

	// the same app under a prefix, as contrib/ui and a proxy that keeps the path serve it: every href it writes holds the prefix
	under := httptest.NewServer(http.StripPrefix("/app/api", app))
	t.Cleanup(under.Close)
	p := &recorder{t: t, base: under.URL, out: r.out}
	p.do("prefix-entry", "ann", "GET", "/app/api/", "")
	_, p1 = p.do("prefix-list-page-1", "ann", "GET", "/app/api/orders?limit=4&sort=created_at", "")
	p.do("prefix-list-page-2", "ann", "GET", next(p1), "")
	p.do("prefix-patch-ok", "ann", "PATCH", "/app/api/orders/"+ids[1], `{"status":"paid","total":25}`, "If-Match", stale, "Idempotency-Key", "3f4e5d6c-7a8b-4c9d-8e0f-2a3b4c5d6e7f")

	// what a screen runs with one press: an action with no body, a delete and its restore, an erase, and a delete that a reference refuses
	r.do("pay-ok", "ann", "POST", "/orders/"+ids[2]+"/pay", "", "If-Match", stale)
	_, gone := r.do("delete-ok", "ann", "DELETE", "/orders/"+ids[3], "", "If-Match", stale)
	r.do("restore-ok", "ann", "POST", "/orders/"+ids[3]+"/restore", "", "If-Match", control(t, gone, "restore"))
	_, gone = r.do("", "ann", "DELETE", "/orders/"+ids[4], "", "If-Match", stale)
	r.do("erase-ok", "ann", "POST", "/orders/"+ids[4]+"/erase", "", "If-Match", control(t, gone, "erase"))
	r.do("delete-referenced", "ann", "DELETE", "/customers/"+cust, "", "If-Match", stale)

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
		if now, was := masked(t, r.out[name]), masked(t, want); now != was {
			t.Errorf("exchange %s differs from exchanges.json (%s): run Z0_UI_FIXTURES=1 go test -run TestTheUIFixtures . here, then the web tests", name, firstDifference(now, was))
		}
	}
	for name := range committed {
		if _, ok := r.out[name]; !ok {
			t.Errorf("exchange %s is in exchanges.json and this test no longer makes it", name)
		}
	}
}
