// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

// existsOf is the filter that a live record of resource, whose ref field holds the id of the record judged, satisfies every fs: the
// count of them is at least 1.
func existsOf(resource, ref string, fs ...Filter) Filter {
	where := append([]model.Cond{model.CondExpr(ref, nil, model.Eq, &model.Expr{Op: model.ExprOuter, Field: "id"})}, fs...)
	n := &model.Expr{Op: model.ExprAgg, Agg: model.AggCount, Resource: resource, Conds: where}
	return model.CondExpr("", n, model.Gte, &model.Expr{Op: model.ExprLit, Type: model.Decimal, Value: "1"})
}

// A Folder is read by its owner, by anyone when it is public, and by whoever holds a Share of it; a Share with write also changes it.
type Folder struct{ Schema }

func (Folder) Fields() []Field {
	return []Field{String("name").MaxLen(30), String("owner").MaxLen(20).Filter(), Bool("public").Default(false).Filter()}
}

func (Folder) Policy() Rule {
	return func(_ context.Context, _ Reader, req Request) (Decision, error) {
		me := req.Actor
		switch {
		case me == "":
			return Deny(), nil
		case req.Op == OpCreate:
			return Allow(Eq("owner", me)), nil
		case req.Op == OpUpdate || req.Op == OpPatch || req.Op == OpDelete:
			return Allow(Any(Eq("owner", me), existsOf("share", "folder_id", Eq("user", me), Eq("write", true)))), nil
		}
		return Allow(Any(Eq("owner", me), Eq("public", true), existsOf("share", "folder_id", Eq("user", me)))), nil
	}
}

type Share struct{ Schema }

func (Share) Fields() []Field {
	return []Field{String("user").MaxLen(20).Filter(), Bool("write").Default(false).Filter()}
}
func (Share) Edges() []Edge { return []Edge{To("folder", Folder{})} }
func (Share) Policy() Rule {
	return func(_ context.Context, _ Reader, req Request) (Decision, error) {
		if req.Actor == "" || req.Op == OpGet || req.Op == OpList { // written and never read: an Exists reads it raw
			return Deny(), nil
		}
		return Allow(), nil
	}
}

func treeServer(t *testing.T) (do func(user, method, path, body string, hdr ...string) (int, string), url string) {
	t.Helper()
	a, err := New([]Interface{Folder{}, Share{}}, append(allowAllSeed([]Interface{Folder{}, Share{}}), InMemory(), WithMiddleware(stampUser(&trail{}, "auth")))...)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(a)
	t.Cleanup(func() { ts.Close(); a.Close() })
	return func(user, method, path, body string, hdr ...string) (int, string) {
		req, _ := http.NewRequest(method, ts.URL+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-User", user)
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
	}, ts.URL
}

// The scope of a rule that says "mine, or public, or shared with me" is the same on the resource path, in POST /batch and in the
// MCP tools: a read-shared folder is seen and not changed, a write-shared one is changed, a private one is not found.
func TestAnyAndExistsScopeEverySurface(t *testing.T) {
	do, url := treeServer(t)
	id := func(body string) string {
		c, b := do("bob", "POST", "/folders", body)
		if c != 201 {
			t.Fatalf("create %s: %d %s", body, c, b)
		}
		return idOf(t, b)
	}
	pub, priv := id(`{"name":"pub","owner":"bob","public":true}`), id(`{"name":"priv","owner":"bob"}`)
	ro, rw := id(`{"name":"ro","owner":"bob"}`), id(`{"name":"rw","owner":"bob"}`)
	for _, s := range []string{`{"user":"alice","folder_id":"` + ro + `"}`, `{"user":"alice","folder_id":"` + rw + `","write":true}`} {
		if c, b := do("bob", "POST", "/shares", s); c != 201 {
			t.Fatalf("share %s: %d %s", s, c, b)
		}
	}
	_, list := do("alice", "GET", "/folders", "")
	for name, want := range map[string]bool{pub: true, ro: true, rw: true, priv: false} {
		if strings.Contains(list, name) != want {
			t.Errorf("alice lists %s: %v, want %v", name, !want, want)
		}
	}
	if c, _ := do("alice", "GET", "/folders/"+priv, ""); c != 404 {
		t.Errorf("a private folder: %d, want 404", c)
	}
	// /batch: the rule is asked of each item with its own Old and New
	batch := `{"operations":[{"resource":"folders","op":"patch","id":"` + rw + `","if_match":1,"body":{"name":"rw2"}}]}`
	if c, b := do("alice", "POST", "/batch", batch); c != 200 {
		t.Errorf("batch patch of a write-shared folder: %d %s", c, b)
	}
	batch = `{"operations":[{"resource":"folders","op":"patch","id":"` + ro + `","if_match":1,"body":{"name":"ro2"}}]}`
	if c, b := do("alice", "POST", "/batch", batch); c != 403 {
		t.Errorf("batch patch of a read-shared folder: %d %s, want 403", c, b)
	}
	// MCP: a document offers the controls the scope allows now
	cs := mcpSessionAs(t, url+"/mcp", "alice")
	folders := hrefOf(t, cs, "/folders")
	if text, isErr := tool(t, cs, "open", map[string]any{"href": folders + "/" + ro}); isErr || !strings.Contains(text, `"ro"`) || strings.Contains(text, `"patch"`) {
		t.Errorf("mcp open of a read-shared folder: %v %s", isErr, text)
	}
	if text, isErr := tool(t, cs, "open", map[string]any{"href": folders + "/" + rw}); isErr || !strings.Contains(text, `"patch"`) {
		t.Errorf("mcp open of a write-shared folder: %v %s", isErr, text)
	}
	if text, isErr := tool(t, cs, "open", map[string]any{"href": folders + "/" + priv}); !isErr && strings.Contains(text, `"priv"`) {
		t.Errorf("mcp open of a private folder: %s", text)
	}
}

// Bad is a resource whose rule returns a scope that does not fit: each case refuses the request, never a 500, and logs once.
type Bad struct{ Schema }

func (Bad) Fields() []Field { return []Field{String("name").MaxLen(30)} }
func (Bad) Policy() Rule {
	return func(_ context.Context, _ Reader, req Request) (Decision, error) {
		deep := Eq("name", "x")
		for range 5 {
			deep = Any(deep)
		}
		switch req.Actor {
		case "deep":
			return Allow(deep), nil
		case "nowhere":
			return Allow(existsOf("nope", "bad_id")), nil
		case "notaref":
			return Allow(existsOf("bad", "name")), nil
		}
		return Allow(Any(Eq("name", "x"), All())), nil
	}
}

func TestAScopeBeyondTheBoundOrOffTheAppIsADenialThatLogsOnce(t *testing.T) {
	sink := &logSink{}
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(sink, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	a, err := New([]Interface{Bad{}}, append(allowAllSeed([]Interface{Bad{}}), InMemory(), WithMiddleware(stampUser(&trail{}, "auth")))...)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(a)
	t.Cleanup(func() { ts.Close(); a.Close() })
	get := func(user string) int {
		req, _ := http.NewRequest("GET", ts.URL+"/bads", nil)
		req.Header.Set("X-User", user)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = res.Body.Close()
		return res.StatusCode
	}
	if c := get("fine"); c != 200 {
		t.Fatalf("a scope in the bound: %d", c)
	}
	for _, user := range []string{"deep", "nowhere", "notaref"} {
		before := strings.Count(sink.String(), "level=ERROR")
		if c := get(user); c != 403 {
			t.Errorf("%s: %d, want 403", user, c)
		}
		if n := strings.Count(sink.String(), "level=ERROR") - before; n != 1 {
			t.Errorf("%s: %d errors logged, want 1: %s", user, n, sink.String())
		}
	}
}

// Lister is a resource whose rule reads folders through the Reader with a scope that holds an Exists.
type Lister struct{ Schema }

func (Lister) Fields() []Field { return []Field{String("name").MaxLen(30)} }
func (Lister) Policy() Rule {
	return func(_ context.Context, rd Reader, req Request) (Decision, error) {
		fs, err := rd.List("folder", 5, Any(Eq("owner", "bob"), existsOf("share", "folder_id", Eq("user", req.Actor)), In("id")))
		if err != nil {
			return Deny(), err
		}
		return Allow(Eq("name", string(rune('a'+len(fs))))), nil
	}
}

func TestAnExistsInAReaderListWorks(t *testing.T) {
	a, err := New([]Interface{Folder{}, Share{}, Lister{}}, append(allowAllSeed([]Interface{Folder{}, Share{}, Lister{}}), InMemory(), WithMiddleware(stampUser(&trail{}, "auth")))...)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(a)
	t.Cleanup(func() { ts.Close(); a.Close() })
	post := func(user, path, body string) (int, string) {
		req, _ := http.NewRequest("POST", ts.URL+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-User", user)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = res.Body.Close() }()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(b)
	}
	c, b := post("bob", "/folders", `{"name":"f","owner":"bob"}`)
	if c != 201 {
		t.Fatalf("folder: %d %s", c, b)
	}
	// the rule counts bob's folders (one, an empty In inside the Any being false) and allows the name of that count: "b"
	if c, b := post("carol", "/listers", `{"name":"b"}`); c != 201 {
		t.Errorf("a rule that lists with an Exists: %d %s, want 201", c, b)
	}
	if c, b := post("carol", "/listers", `{"name":"a"}`); c != 403 {
		t.Errorf("the name of another count: %d %s, want 403", c, b)
	}
}
