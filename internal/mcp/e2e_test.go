// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The end-to-end test of the MCP server against a real z0 application, started as a process (testdata/app). It
// replays the scenario of the library's walker test through the two tools alone: a model that knows the entry
// of the service and the name of a resource, and nothing else.
package mcp_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strings"
	"testing"

	z0mcp "github.com/agentum-cloud/z0/internal/mcp"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// reply is what the tools return.
type reply struct {
	Status   int
	ETag     string
	URL      string
	Document map[string]any
}

// agent is a model's side of a session: it calls the tools and may use only an href that a document gave.
type agent struct {
	t    *testing.T
	cs   *mcp.ClientSession
	seen map[string]bool
}

func start(t *testing.T, url, prefix string) *agent {
	t.Helper()
	srv, err := z0mcp.New(url + prefix + "/")
	if err != nil {
		t.Fatal(err)
	}
	ct, sc := mcp.NewInMemoryTransports()
	if _, err := srv.Connect(context.Background(), sc, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "t", Version: "0"}, nil).Connect(context.Background(), ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return &agent{t: t, cs: cs, seen: map[string]bool{"": true}}
}

func (a *agent) harvest(v any) {
	switch x := v.(type) {
	case map[string]any:
		for k, e := range x {
			if s, ok := e.(string); ok && k == "href" {
				a.seen[s] = true
			}
			a.harvest(e)
		}
	case []any:
		for _, e := range x {
			a.harvest(e)
		}
	}
}

func (a *agent) call(tool string, args map[string]any) (reply, bool) {
	a.t.Helper()
	if h, ok := args["href"].(string); ok && !a.seen[h] {
		a.t.Fatalf("%s: the agent was never given the address %q", tool, h)
	}
	res, err := a.cs.CallTool(context.Background(), &mcp.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		a.t.Fatal(err)
	}
	text := res.Content[0].(*mcp.TextContent).Text
	var r reply
	if err := json.Unmarshal([]byte(text), &r); err != nil {
		a.t.Fatalf("%s %v: %v: %s", tool, args, err, text)
	}
	a.harvest(r.Document)
	return r, res.IsError
}

func (a *agent) open(href string) reply {
	a.t.Helper()
	args := map[string]any{}
	if href != "" {
		args["href"] = href
	}
	r, isErr := a.call("open", args)
	if isErr || r.Status != 200 {
		a.t.Fatalf("open %q: %d %v", href, r.Status, r.Document)
	}
	return r
}

func (a *agent) run(href, control string, input map[string]any, version any) (reply, bool) {
	a.t.Helper()
	args := map[string]any{"href": href, "control": control}
	if input != nil {
		args["input"] = input
	}
	if version != nil {
		args["version"] = version
	}
	return a.call("run", args)
}

func hrefOf(d map[string]any, rel string) string {
	l, _ := d["_links"].(map[string]any)[rel].(map[string]any)
	s, _ := l["href"].(string)
	return s
}

// valueFor makes a valid value for a field from its description (the wire form of each type is the
// text's section 5.1, the limits are in the field).
func valueFor(f map[string]any, salt string) any {
	if opts, ok := f["options"].([]any); ok {
		return opts[0]
	}
	num := func(k string, def float64) float64 {
		if v, ok := f[k].(float64); ok {
			return v
		}
		return def
	}
	switch f["type"] {
	case "int":
		return min(max(num("minimum", 0), 1), num("maximum", 1e6))
	case "bool":
		return true
	case "email":
		return "a@example.com"
	}
	s := salt
	for float64(len(s)) < num("minLength", 1) {
		s += "x"
	}
	return s
}

func bodyFor(fields []any, salt string) map[string]any {
	m := map[string]any{}
	for _, f := range fields {
		if fm := f.(map[string]any); fm["required"] == true || fm["default"] != nil {
			m[fm["name"].(string)] = valueFor(fm, salt)
		}
	}
	return m
}

func controls(d map[string]any) map[string]any {
	c, _ := d["_controls"].(map[string]any)
	return c
}

// stores are what the scenario runs on: a memory store, and PostgreSQL when one answers. Each returns the
// DATABASE_URL of the application, empty for memory.
var stores = []struct {
	name string
	make func(t *testing.T) string
}{
	{"memory", func(*testing.T) string { return "" }},
	{"postgres", newPostgres},
}

func TestAModelThatKnowsOnlyTheEntry(t *testing.T) {
	for _, s := range stores {
		t.Run(s.name, func(t *testing.T) { knowsOnlyTheEntry(t, s.make(t)) })
	}
}

// TestARunSentAgainWithItsKeyWritesOnce: the second patch under one key, with the version the first one was made on, answers what
// the first answered and writes nothing.
func TestARunSentAgainWithItsKeyWritesOnce(t *testing.T) {
	a := start(t, startApp(t, "", ""), "")
	var tickets string
	for _, it := range a.open("").Document["_links"].(map[string]any)["item"].([]any) {
		if m := it.(map[string]any); m["name"] == "ticket" {
			tickets = m["href"].(string)
		}
	}
	made, isErr := a.run(tickets, "create", bodyFor(a.open(tickets).Document["_fields"].([]any), "once"), nil)
	if isErr {
		t.Fatalf("create: %d %v", made.Status, made.Document)
	}
	self := hrefOf(made.Document, "self")
	args := map[string]any{"href": self, "control": "patch", "version": made.ETag, "key": "p1", "input": map[string]any{"title": "once"}}
	first, firstErr := a.call("run", args)
	again, againErr := a.call("run", args)
	if firstErr || againErr || again.Status != 200 || again.ETag != first.ETag {
		t.Errorf("a patch sent twice with one key: %d %s, then %d %s %v", first.Status, first.ETag, again.Status, again.ETag, again.Document)
	}
	if now := a.open(self); now.ETag != first.ETag {
		t.Errorf("the record was written again: %s, want %s", now.ETag, first.ETag)
	}
}

func knowsOnlyTheEntry(t *testing.T, dbURL string) {
	a := start(t, startApp(t, "", dbURL), "")

	// the entry, and the resource by its name
	var tickets string
	for _, it := range a.open("").Document["_links"].(map[string]any)["item"].([]any) {
		if m := it.(map[string]any); m["name"] == "ticket" {
			tickets = m["href"].(string)
		}
	}
	if tickets == "" {
		t.Fatal("no item named ticket")
	}
	col := a.open(tickets)
	fields := col.Document["_fields"].([]any)
	create := func(salt string) reply {
		r, isErr := a.run(tickets, "create", bodyFor(fields, salt), nil)
		if isErr || r.Status != 201 || r.ETag != `"1.z0"` {
			t.Fatalf("create: %d %v", r.Status, r.Document)
		}
		return r
	}
	first := create("first")
	create("second")
	create("third")

	// patch with the version the agent saw; the same version again is stale, and reading gives a new one
	self := hrefOf(first.Document, "self")
	patched, isErr := a.run(self, "patch", map[string]any{"title": "changed title"}, first.ETag)
	if isErr || patched.Status != 200 || patched.Document["title"] != "changed title" || patched.ETag != `"2.z0"` {
		t.Fatalf("patch: %d %v", patched.Status, patched.Document)
	}
	stale, isErr := a.run(self, "patch", map[string]any{"title": "stale write"}, first.ETag)
	if !isErr || stale.Status != 412 || stale.Document["code"] != "precondition_failed" {
		t.Fatalf("a stale version: %v %d %v", isErr, stale.Status, stale.Document)
	}
	again := a.open(self)
	if _, isErr := a.run(self, "patch", map[string]any{"title": "after reading"}, again.ETag); isErr {
		t.Error("a version taken from the record read again")
	}
	// a write with no version is refused by the program, and the service never sees it
	if r, isErr := a.run(self, "patch", map[string]any{"title": "no version"}, nil); !isErr || r.Status != 0 {
		t.Errorf("a write without a version: %v %+v", isErr, r)
	}
	if got := a.open(self).Document["title"]; got != "after reading" {
		t.Errorf("the title is %v", got)
	}

	// a value the field forbids: the problem names the field
	cur := a.open(self)
	bad, isErr := a.run(self, "patch", map[string]any{"title": "x"}, cur.ETag)
	errs, _ := bad.Document["errors"].([]any)
	if !isErr || bad.Status != 400 || len(errs) != 1 || errs[0].(map[string]any)["field"] != "/title" || errs[0].(map[string]any)["code"] != "too_short" {
		t.Errorf("a short title: %v %d %v", isErr, bad.Status, bad.Document)
	}

	// delete answers the record, which offers restore only; its own address answers it too
	gone, isErr := a.run(self, "delete", nil, cur.ETag)
	if isErr || gone.Status != 200 || gone.Document["deleted_at"] == nil || hrefOf(gone.Document, "self") != self {
		t.Fatalf("delete: %d %v", gone.Status, gone.Document)
	}
	if c := controls(gone.Document); len(c) != 1 || c["restore"] == nil {
		t.Errorf("a deleted record offers %v", c)
	}
	deleted := a.open(self)
	if deleted.Document["deleted_at"] == nil || controls(deleted.Document)["restore"] == nil || deleted.ETag != gone.ETag {
		t.Errorf("reading a deleted record: %v", deleted.Document)
	}
	back, isErr := a.run(self, "restore", nil, deleted.ETag)
	if isErr || back.Document["deleted_at"] != nil || controls(back.Document)["update"] == nil {
		t.Fatalf("restore: %d %v", back.Status, back.Document)
	}

	// an update, from the fields
	if r, isErr := a.run(self, "update", bodyFor(fields, "replaced"), back.ETag); isErr || !strings.HasPrefix(r.Document["title"].(string), "replaced") {
		t.Fatalf("update: %d %v", r.Status, r.Document)
	}

	// search, with the fields it lists; a page, and the next
	page, isErr := a.run(tickets, "search", map[string]any{"status": "open", "limit": 2}, nil)
	items, _ := page.Document["_items"].([]any)
	if isErr || len(items) != 2 || hrefOf(page.Document, "next") == "" {
		t.Fatalf("search: %v %d items, next %q", isErr, len(items), hrefOf(page.Document, "next"))
	}
	last := a.open(hrefOf(page.Document, "next"))
	if len(last.Document["_items"].([]any)) != 1 || hrefOf(last.Document, "next") != "" {
		t.Errorf("the last page: %v", last.Document["_links"])
	}
	// the records of a page can be acted on, by their own href
	item := items[0].(map[string]any)
	if r, isErr := a.run(hrefOf(item, "self"), "patch", map[string]any{"done": true}, item["version"]); isErr || r.Document["done"] != true {
		t.Errorf("patch from an item of a page: %d %v", r.Status, r.Document)
	}
}

// TestBehindAPrefix: the service is mounted under /api, as the library's handler is behind
// http.StripPrefix, and the program's address rule keeps to it.
func TestBehindAPrefix(t *testing.T) {
	for _, s := range stores {
		t.Run(s.name, func(t *testing.T) { behindAPrefix(t, s.make(t)) })
	}
}

func behindAPrefix(t *testing.T, dbURL string) {
	u, err := url.Parse(startApp(t, "/api", dbURL))
	if err != nil {
		t.Fatal(err)
	}
	proxy := httptest.NewServer(http.StripPrefix("/api", httputil.NewSingleHostReverseProxy(u)))
	t.Cleanup(proxy.Close)
	a := start(t, proxy.URL, "/api")
	entry := a.open("")
	item := entry.Document["_links"].(map[string]any)["item"].([]any)[0].(map[string]any)
	if item["href"] != "/api/tickets" || hrefOf(entry.Document, "self") != "/api/" {
		t.Fatalf("%v", entry.Document)
	}
	col := a.open("/api/tickets")
	r, isErr := a.run("/api/tickets", "create", bodyFor(col.Document["_fields"].([]any), "pre"), nil)
	if isErr || !strings.HasPrefix(hrefOf(r.Document, "self"), "/api/tickets/") {
		t.Fatalf("create: %v %v", isErr, r.Document)
	}
	// the root of the host is not the service
	res, err := a.cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "open", Arguments: map[string]any{"href": "/tickets"}})
	if err != nil || !res.IsError || !strings.Contains(res.Content[0].(*mcp.TextContent).Text, "refused") {
		t.Errorf("an address outside the prefix: %v %v", err, res)
	}
}
