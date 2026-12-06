// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// A Doc belongs to a team; a Member puts a user in a team. The rule of Doc reads the memberships through the Reader.
type Doc struct{ Schema }

func (Doc) Fields() []Field {
	return []Field{String("title").MaxLen(50), Enum("team").Values("a", "b").Filter()}
}

func (Doc) Policy() Rule {
	return func(ctx context.Context, r Reader, req Request) (Decision, error) {
		if req.Actor == "" || req.Op == OpDelete {
			return Deny(), nil
		}
		ms, err := r.List("member", 10, Eq("user", req.Actor))
		if err != nil || len(ms) == 0 {
			return Deny(), err
		}
		return Allow(Eq("team", ms[0]["team"])), nil
	}
}

type Member struct{ Schema }

func (Member) Fields() []Field {
	return []Field{String("user").MaxLen(20), Enum("team").Values("a", "b")}
}
func (Member) Policy() Rule {
	return func(context.Context, Reader, Request) (Decision, error) { return Allow(), nil }
}

type Label struct{ Schema } // no rule: closed once Doc has one

func (Label) Fields() []Field { return []Field{String("name").MaxLen(20)} }

func asUser(a *App, user, method, path, body string, hdr ...string) (int, string) {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Host = "localhost"
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	w := httptest.NewRecorder()
	a.ServeHTTP(w, req.WithContext(WithActor(req.Context(), user)))
	return w.Code, w.Body.String()
}

func TestAPolicyScopesByTheActorAndClosesTheRest(t *testing.T) {
	a, err := New([]Interface{Doc{}, Member{}, Label{}}, append(allowAllSeed([]Interface{Doc{}, Member{}, Label{}}), InMemory())...)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	for _, m := range []string{`{"user":"alice","team":"a"}`, `{"user":"bob","team":"b"}`} {
		if c, b := asUser(a, "x", "POST", "/members", m); c != http.StatusCreated {
			t.Fatalf("member: %d %s", c, b)
		}
	}
	if c, b := asUser(a, "alice", "POST", "/docs", `{"title":"t","team":"a"}`); c != 201 {
		t.Fatalf("alice creates in her team: %d %s", c, b)
	}
	if c, b := asUser(a, "alice", "POST", "/docs", `{"title":"t","team":"b"}`); c != 403 || !strings.Contains(b, `"forbidden"`) {
		t.Errorf("alice creates in another team: %d %s", c, b)
	}
	if c, b := asUser(a, "bob", "GET", "/docs", ""); c != 200 || strings.Contains(b, `"t"`) {
		t.Errorf("bob lists: %d %s", c, b)
	}
	if c, _ := asUser(a, "alice", "GET", "/labels", ""); c != 403 {
		t.Errorf("a resource with no rule: %d", c)
	}
	if c, _ := asUser(a, "", "GET", "/docs", ""); c != 403 {
		t.Errorf("anonymous: %d", c)
	}
}

type Note2 struct{ Schema }

func (Note2) Fields() []Field { return []Field{String("title").MaxLen(50)} }

// The delete a rule refuses is refused the same way on every surface: the resource path, POST /batch and the MCP run tool.
func TestAPolicyIsNotBypassedByBatchOrMCP(t *testing.T) {
	a, err := New([]Interface{Note2{}}, append(allowAllSeed([]Interface{Note2{}}), InMemory())...)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(a)
	t.Cleanup(func() { ts.Close(); a.Close() })
	post := func(method, path, body string, hdr ...string) (int, string) {
		req, _ := http.NewRequest(method, ts.URL+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		for i := 0; i+1 < len(hdr); i += 2 {
			req.Header.Set(hdr[i], hdr[i+1])
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = res.Body.Close() }()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(b)
	}
	_, b := post("POST", "/note2s", `{"title":"keep"}`)
	var rec struct{ ID string }
	if err := json.Unmarshal([]byte(b), &rec); err != nil || rec.ID == "" {
		t.Fatalf("create: %s", b)
	}
	if c, b := post("DELETE", "/note2s/"+rec.ID, "", "If-Match", `"1.z0"`); c != 403 {
		t.Errorf("direct delete: %d %s", c, b)
	}
	ops := `{"operations":[{"resource":"note2s","op":"delete","id":"` + rec.ID + `","if_match":1}]}`
	if c, b := post("POST", "/batch", ops); c != 403 || !strings.Contains(b, `"forbidden"`) {
		t.Errorf("batch delete: %d %s", c, b)
	}
	cs := mcpSession(t, ts.URL+"/mcp")
	text, _ := tool(t, cs, "run", map[string]any{"href": "", "control": "batch", "input": map[string]any{"operations": []any{
		map[string]any{"resource": "note2s", "op": "delete", "id": rec.ID, "if_match": 1}}}})
	if !strings.Contains(text, `"status":403`) || !strings.Contains(text, "forbidden") {
		t.Errorf("mcp batch delete: %s", text)
	}
	href := hrefOf(t, cs, "/note2s") + "/" + rec.ID
	text, _ = tool(t, cs, "run", map[string]any{"href": href, "control": "delete", "version": 1})
	if !strings.Contains(text, "not offered now") { // the document of the record no longer offers a delete the rule denies
		t.Errorf("mcp delete: %s", text)
	}
	if text, isErr := tool(t, cs, "open", map[string]any{"href": href}); isErr || strings.Contains(text, `"delete"`) || !strings.Contains(text, `"patch"`) {
		t.Errorf("mcp open lists the control the rule denies: %v %s", isErr, text)
	}
	if text, isErr := tool(t, cs, "run", map[string]any{"href": href, "control": "patch", "version": 1, "input": map[string]any{"title": "kept"}}); isErr || !strings.Contains(text, `"title":"kept"`) {
		t.Errorf("mcp patch of a record whose delete is denied: %v %s", isErr, text)
	}
	if c, b := post("GET", "/note2s/"+rec.ID, ""); c != 200 {
		t.Errorf("the record is gone: %d %s", c, b)
	}
}

// A Page belongs to its owner, who reads and writes it; the "auditor" sees every page, deleted ones too. A rule that does not
// let a request include deleted pages refuses it.
type Page struct{ Schema }

func (Page) Fields() []Field {
	return []Field{String("title").MaxLen(50), String("owner").MaxLen(20).Filter()}
}

// pageRows: the auditor may do anything, an actor what is their own.
const pageRows = `[{"key":"auditor","when":{"field":"$actor.id","eq":"auditor"},"then":{"effect":"allow"}},` +
	`{"key":"own","when":{"field":"owner","eq":{"ref":"$actor.id"}},"then":{"effect":"allow"}}]`

// onPageRule serves Page and Remark by their Go rules, for the test of Request.IncludeDeleted (no row field says it), which S32 deletes
// with the Go Rule API.
var onPageRule = WithRules(func(resource string) Rule {
	if resource == "remark" {
		return func(_ context.Context, _ Reader, req Request) (Decision, error) {
			return Allow(Eq("author", req.Actor)), nil
		}
	}
	return func(_ context.Context, _ Reader, req Request) (Decision, error) {
		switch {
		case req.Actor == "auditor":
			return Allow(), nil
		case req.IncludeDeleted || req.Actor == "":
			return Deny(), nil
		}
		return Allow(Eq("owner", req.Actor)), nil
	}
})

// A Remark names a page and is its author's alone (ownRows("author")), whatever page it names.
type Remark struct{ Schema }

func (Remark) Fields() []Field { return []Field{String("author").MaxLen(20).Filter()} }
func (Remark) Edges() []Edge   { return []Edge{To("page", Page{})} }

func idOf(t *testing.T, body string) string {
	t.Helper()
	var rec struct{ ID string }
	if err := json.Unmarshal([]byte(body), &rec); err != nil || rec.ID == "" {
		t.Fatalf("no record in %s", body)
	}
	return rec.ID
}

func newPageApp(t *testing.T) *App {
	t.Helper()
	a, err := New([]Interface{Page{}, Remark{}}, append(allowAllSeed([]Interface{Page{}, Remark{}}), InMemory())...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	return a
}

// Check A: a write that names a record names one its actor can get under the rule of that record's own resource, else the
// record is as if absent (400 unknown_reference) whatever the write's own rule says. Check B: a delete counts every live
// record that names the one deleted, the ones the actor cannot see too (409 referenced).
func TestAReferenceNamesOnlyWhatTheActorCanGet(t *testing.T) {
	a := newPageApp(t)
	_, b := asUser(a, "alice", "POST", "/pages", `{"title":"t","owner":"alice"}`)
	alices := idOf(t, b)
	_, b = asUser(a, "bob", "POST", "/pages", `{"title":"t","owner":"bob"}`)
	bobs := idOf(t, b)

	if c, b := asUser(a, "alice", "POST", "/remarks", `{"author":"alice","page_id":"`+alices+`"}`); c != 201 {
		t.Fatalf("a remark that names alice's own page: %d %s", c, b)
	}
	if c, b := asUser(a, "alice", "POST", "/remarks", `{"author":"alice","page_id":"`+bobs+`"}`); c != 400 || !strings.Contains(b, `"unknown_reference"`) {
		t.Errorf("a remark that names bob's page: %d %s", c, b)
	}
	if c, b := asUser(a, "alice", "POST", "/remarks", `{"author":"alice","page_id":"00000000-0000-4000-8000-000000000000"}`); c != 400 || !strings.Contains(b, `"unknown_reference"`) {
		t.Errorf("a page that is not there: %d %s", c, b) // the same answer as bob's page: nothing tells them apart
	}
	_, b = asUser(a, "auditor", "POST", "/remarks", `{"author":"auditor","page_id":"`+bobs+`"}`)
	remark := idOf(t, b) // the auditor can get bob's page, and its own scope for a remark has nothing to do with it

	// bob cannot see the auditor's remark, and still cannot delete his page while it names it.
	if c, b := asUser(a, "bob", "GET", "/remarks/"+remark, ""); c != 404 {
		t.Errorf("bob reads the auditor's remark: %d %s", c, b)
	}
	if c, b := asUser(a, "bob", "DELETE", "/pages/"+bobs, "", "If-Match", `"1.z0"`); c != 409 || !strings.Contains(b, `"referenced"`) {
		t.Errorf("bob deletes a page that a remark he cannot see names: %d %s", c, b)
	}
	if c, _ := asUser(a, "bob", "GET", "/pages/"+bobs, ""); c != 200 {
		t.Errorf("the page is gone: %d", c)
	}
}

// include_deleted reaches the rule: a rule that refuses it answers 403, one that allows it lists the deleted records under the
// same scope that a get uses.
func TestIncludeDeletedReachesTheRule(t *testing.T) {
	a, err := New([]Interface{Page{}, Remark{}}, InMemory(), onPageRule)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	_, b := asUser(a, "alice", "POST", "/pages", `{"title":"gone","owner":"alice"}`)
	id := idOf(t, b)
	if c, b := asUser(a, "alice", "DELETE", "/pages/"+id, "", "If-Match", `"1.z0"`); c != 204 && c != 200 {
		t.Fatalf("delete: %d %s", c, b)
	}
	_, b = asUser(a, "bob", "POST", "/pages", `{"title":"other","owner":"bob"}`)
	idOf(t, b)
	if c, b := asUser(a, "alice", "GET", "/pages", ""); c != 200 || strings.Contains(b, `"gone"`) {
		t.Errorf("alice lists: %d %s", c, b)
	}
	if c, b := asUser(a, "alice", "GET", "/pages?include_deleted=true", ""); c != 403 || !strings.Contains(b, `"forbidden"`) {
		t.Errorf("alice lists with deleted, her rule refuses it: %d %s", c, b)
	}
	c, b := asUser(a, "auditor", "GET", "/pages?include_deleted=true", "")
	if c != 200 || !strings.Contains(b, `"gone"`) || !strings.Contains(b, `"other"`) {
		t.Errorf("the auditor lists with deleted: %d %s", c, b)
	}
	if c, b := asUser(a, "auditor", "GET", "/pages", ""); c != 200 || strings.Contains(b, `"gone"`) {
		t.Errorf("the auditor lists without deleted: %d %s", c, b)
	}
	for user, want := range map[string]int{"auditor": 200, "alice": 404, "bob": 404} { // a rule that refuses deleted records: not found, as for plain JSON
		if c, b := asUser(a, user, "GET", "/pages/"+id, "", "Accept", "application/vnd.z0+json"); c != want {
			t.Errorf("%s gets the deleted page where deleted records are seen: %d %s, want %d", user, c, b, want)
		}
	}
	if c, _ := asUser(a, "alice", "GET", "/pages/"+id, ""); c != 404 {
		t.Errorf("alice gets the deleted page as plain JSON: %d, want 404", c)
	}
}

// A list under a rule with a filter goes from the first page to the last, and the cursor of one actor is none for another.
func TestAListUnderAPolicyFilterGoesPastThePageOne(t *testing.T) {
	a := newPageApp(t)
	for range 5 {
		asUser(a, "alice", "POST", "/pages", `{"title":"t","owner":"alice"}`)
	}
	asUser(a, "bob", "POST", "/pages", `{"title":"t","owner":"bob"}`)
	var first string
	seen, pages := map[string]bool{}, 0
	for path := "/pages?limit=2"; path != "" && pages < 5; pages++ {
		c, b := asUser(a, "alice", "GET", path, "")
		var p struct {
			Items []struct{ ID, Owner string }
			Next  string
		}
		if err := json.Unmarshal([]byte(b), &p); err != nil || c != 200 {
			t.Fatalf("GET %s: %d %s", path, c, b)
		}
		for _, it := range p.Items {
			if it.Owner != "alice" || seen[it.ID] {
				t.Errorf("a page outside the scope or seen twice: %v", it)
			}
			seen[it.ID] = true
		}
		if first == "" {
			first = p.Next
		}
		path = ""
		if p.Next != "" {
			path = "/pages?limit=2&cursor=" + url.QueryEscape(p.Next)
		}
	}
	if len(seen) != 5 || pages != 3 {
		t.Errorf("alice has 5 pages: %d seen in %d requests, want 5 in 3", len(seen), pages)
	}
	if c, b := asUser(a, "bob", "GET", "/pages?limit=2&cursor="+url.QueryEscape(first), ""); c != 400 {
		t.Errorf("the cursor of alice used by bob: %d %s, want 400", c, b)
	}
}

// hdrRT sets the actor of a request, which the server below turns into the actor of its context.
type hdrRT struct{ user string }

func (h hdrRT) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("X-User", h.user)
	return http.DefaultTransport.RoundTrip(r)
}

// A hypermedia read (the explorer and the MCP open tool send it) of a live record asks the rule about a live record: a rule that
// refuses deleted records does not refuse the owner of the page.
func TestAHypermediaGetOfAnOwnLiveRecordIsNotRefused(t *testing.T) {
	a := newPageApp(t)
	_, b := asUser(a, "alice", "POST", "/pages", `{"title":"mine","owner":"alice"}`)
	id := idOf(t, b)
	if c, b := asUser(a, "alice", "GET", "/pages/"+id, "", "Accept", "application/vnd.z0+json"); c != 200 {
		t.Errorf("hypermedia get of her own live page: %d %s", c, b)
	}
	if c, b := asUser(a, "bob", "GET", "/pages/"+id, "", "Accept", "application/vnd.z0+json"); c != 404 {
		t.Errorf("hypermedia get of alice's page by bob: %d %s, want 404", c, b)
	}

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a.ServeHTTP(w, r.WithContext(WithActor(r.Context(), r.Header.Get("X-User"))))
	}))
	t.Cleanup(ts.Close)
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "t", Version: "0"}, nil).Connect(t.Context(),
		&mcp.StreamableClientTransport{Endpoint: ts.URL + "/mcp", HTTPClient: &http.Client{Transport: hdrRT{"alice"}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	text, isErr := tool(t, cs, "open", map[string]any{"href": hrefOf(t, cs, "/pages") + "/" + id})
	if isErr || !strings.Contains(text, `"mine"`) {
		t.Errorf("open of her own live page: %v %s", isErr, text)
	}
}

// A write to a record the actor cannot see is as one to a record that is not there: 404, and the record is as it was.
func TestAWriteToARecordTheActorCannotSeeIsNotFound(t *testing.T) {
	a := newPageApp(t)
	_, b := asUser(a, "alice", "POST", "/pages", `{"title":"keep","owner":"alice"}`)
	id := idOf(t, b)
	for _, w := range []struct{ method, path, body string }{
		{"PUT", "/pages/" + id, `{"title":"x","owner":"bob"}`},
		{"PATCH", "/pages/" + id, `{"title":"x"}`},
		{"DELETE", "/pages/" + id, ""},
		{"POST", "/pages/" + id + "/restore", ""},
	} {
		hdr := []string{"If-Match", `"1.z0"`}
		if w.method == "PATCH" {
			hdr = append(hdr, "Content-Type", "application/merge-patch+json")
		}
		if c, b := asUser(a, "bob", w.method, w.path, w.body, hdr...); c != 404 {
			t.Errorf("bob %s: %d %s, want 404", w.method, c, b)
		}
	}
	if c, b := asUser(a, "alice", "GET", "/pages/"+id, ""); c != 200 || !strings.Contains(b, `"keep"`) || !strings.Contains(b, `"version":1`) {
		t.Errorf("alice's page after bob's writes: %d %s", c, b)
	}
}
