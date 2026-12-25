// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package rest

import (
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// The walker is a client that knows the entry URL and the name of a resource, and nothing
// else: no path, no status table of its own, no field of the resource. It reads what
// z0 Hypermedia gives (docs/hypermedia.md) and does what the documents say. It is the
// test of whether the specification is enough for a client written from it. Where it
// needs a fact, the fact is marked "from the text": it is in the specification, which is the
// media type, and not in a document; anything else is a gap in the documents.
type walker struct {
	t    *testing.T
	h    http.Handler
	seen map[string]bool // every href the server has given so far
}

func (w *walker) harvest(v any) {
	switch x := v.(type) {
	case map[string]any:
		for k, e := range x {
			if s, ok := e.(string); ok && k == "href" {
				w.seen[s] = true
				w.seen[strings.SplitN(s, "?", 2)[0]] = true
			}
			w.harvest(e)
		}
	case []any:
		for _, e := range x {
			w.harvest(e)
		}
	}
}

// do sends one request. It refuses a path the server did not give: the walker builds none.
func (w *walker) do(method, href, mediaType string, headers map[string]any, body string) (*httptest.ResponseRecorder, map[string]any) {
	w.t.Helper()
	if !w.seen[strings.SplitN(href, "?", 2)[0]] {
		w.t.Fatalf("%s %s: the client was never given this path", method, href)
	}
	hdr := map[string]string{"Accept": mediaHyper}
	if mediaType != "" {
		hdr["Content-Type"] = mediaType
	}
	for k, v := range headers { // every header the control gives, whatever its name
		hdr[k] = v.(string)
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(method, href, strings.NewReader(body))
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	w.h.ServeHTTP(rec, req)
	var d map[string]any
	if rec.Header().Get("Content-Type") == mediaHyper {
		if err := json.Unmarshal(rec.Body.Bytes(), &d); err != nil {
			w.t.Fatalf("%s %s: %v", method, href, err)
		}
		w.harvest(d)
	}
	return rec, d
}

// run does a control of a document with a body ("" for none).
func (w *walker) run(d map[string]any, name, body string) (*httptest.ResponseRecorder, map[string]any) {
	w.t.Helper()
	c, ok := d["_controls"].(map[string]any)[name].(map[string]any)
	if !ok {
		w.t.Fatalf("the document offers no %q", name)
	}
	mt, _ := c["type"].(string)
	hdrs, _ := c["headers"].(map[string]any)
	return w.do(c["method"].(string), c["href"].(string), mt, hdrs, body)
}

func (w *walker) get(href string) map[string]any {
	w.t.Helper()
	rec, d := w.do("GET", href, "", nil, "")
	if rec.Code != 200 || d == nil {
		w.t.Fatalf("GET %s: %d %s", href, rec.Code, rec.Body)
	}
	return d
}

func linkOf(d map[string]any, rel string) string {
	l, _ := d["_links"].(map[string]any)[rel].(map[string]any)
	s, _ := l["href"].(string)
	return s
}

// valueFor makes a valid value for a field from its description: the wire form of each
// type is from the text (section 5.1), the limits are in the field.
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
		lo, hi := num("minimum", 0), num("maximum", 1e6)
		return min(max(lo, 1), hi)
	case "bool":
		return true
	case "time":
		return "2026-11-27T08:00:00Z"
	case "email":
		return "a@example.com"
	case "phone":
		return "+84901234567"
	case "url":
		return "https://example.com"
	case "domain":
		return "example.com"
	}
	s := salt
	for float64(len(s)) < num("minLength", 1) {
		s += "x"
	}
	if hi := num("maxLength", 1e6); float64(len(s)) > hi {
		s = s[:int(hi)]
	}
	return s
}

func bodyFor(fields []any, salt string, only func(map[string]any) bool) string {
	m := map[string]any{}
	for _, f := range fields {
		fm := f.(map[string]any)
		if only(fm) {
			m[fm["name"].(string)] = valueFor(fm, salt)
		}
	}
	b, _ := json.Marshal(m)
	return string(b)
}

func TestAClientThatKnowsOnlyTheEntry(t *testing.T) {
	t.Parallel()
	w := &walker{t: t, h: twoResources(t), seen: map[string]bool{"/": true}}

	// the entry, and the resource by its name
	entry := w.get("/")
	var tickets string
	for _, it := range entry["_links"].(map[string]any)["item"].([]any) {
		if m := it.(map[string]any); m["name"] == "ticket" {
			tickets = m["href"].(string)
		}
	}
	if tickets == "" {
		t.Fatalf("no item named ticket: %v", entry)
	}

	// the collection says how to make a record, from its fields
	col := w.get(tickets)
	fields := col["_fields"].([]any)
	created := func(salt string) map[string]any {
		rec, d := w.run(col, "create", bodyFor(fields, salt, func(f map[string]any) bool { return f["required"] == true || f["default"] != nil }))
		if rec.Code != 201 { // from the text: a create answers 201
			t.Fatalf("create: %d %s", rec.Code, rec.Body)
		}
		if rec.Header().Get("Location") != linkOf(d, "self") {
			t.Errorf("Location %q, self %q", rec.Header().Get("Location"), linkOf(d, "self"))
		}
		return d
	}
	first := created("first")
	created("second")
	created("third")

	// a record: patch from the document, with the headers it gives
	rec, patched := w.run(first, "patch", `{"title":"changed title"}`)
	if rec.Code != 200 || patched["title"] != "changed title" || patched["version"] != 2.0 {
		t.Fatalf("patch: %d %s", rec.Code, rec.Body)
	}
	// the same control again is stale: 412 says read again, and reading gives a control that works
	if rec, _ := w.run(first, "patch", `{"title":"stale write"}`); rec.Code != 412 {
		t.Errorf("a stale control: %d, want 412", rec.Code)
	}
	reread := w.get(linkOf(patched, "self"))
	if rec, _ := w.run(reread, "patch", `{"title":"after reading"}`); rec.Code != 200 {
		t.Errorf("a control from the document read again: %d", rec.Code)
	}
	reread = w.get(linkOf(patched, "self"))

	// a value the field forbids is refused and the problem names the field
	rec, _ = w.run(reread, "patch", `{"title":"x"}`)
	var p struct {
		Code   string
		Errors []struct{ Field, Code string }
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil || rec.Code != 400 || len(p.Errors) != 1 || p.Errors[0].Field != "/title" || p.Errors[0].Code != "too_short" {
		t.Errorf("a short title: %d %s", rec.Code, rec.Body)
	}

	// delete answers the record, which offers restore and nothing the record cannot do now
	rec, gone := w.run(reread, "delete", "")
	if rec.Code != 200 || gone["deleted_at"] == nil || linkOf(gone, "self") == "" {
		t.Fatalf("delete: %d %s", rec.Code, rec.Body)
	}
	// the address of the deleted record answers it, with the same controls
	if again := w.get(linkOf(gone, "self")); again["deleted_at"] == nil || again["_controls"].(map[string]any)["restore"] == nil {
		t.Errorf("reading a deleted record: %v", again["_controls"])
	}
	if _, has := gone["_controls"].(map[string]any)["patch"]; has || gone["_controls"].(map[string]any)["restore"] == nil {
		t.Errorf("a deleted record offers %v", gone["_controls"])
	}
	rec, back := w.run(gone, "restore", "")
	if rec.Code != 200 || back["deleted_at"] != nil || back["_controls"].(map[string]any)["update"] == nil {
		t.Fatalf("restore: %d %s", rec.Code, rec.Body)
	}

	// an update from the record it got, as a form starts: the form's required fields get new values, the other writable fields keep theirs
	rf := back["_fields"].([]any)
	body := map[string]any{}
	for _, f := range rf {
		if name := f.(map[string]any)["name"].(string); f.(map[string]any)["readOnly"] != true && back[name] != nil {
			body[name] = back[name]
		}
	}
	var changed map[string]any
	if err := json.Unmarshal([]byte(bodyFor(rf, "replaced", func(f map[string]any) bool { return f["required"] == true })), &changed); err != nil {
		t.Fatal(err)
	}
	maps.Copy(body, changed)
	b, _ := json.Marshal(body)
	rec, replaced := w.run(back, "update", string(b))
	if rec.Code != 200 || replaced["title"] != "replaced" && !strings.HasPrefix(replaced["title"].(string), "replaced") {
		t.Fatalf("update: %d %s", rec.Code, rec.Body)
	}

	// search: the query string is made from the fields the control gives
	search := col["_controls"].(map[string]any)["search"].(map[string]any)
	q := url.Values{}
	for _, f := range search["fields"].([]any) {
		switch fm := f.(map[string]any); fm["name"] {
		case "status":
			q.Set("status", fm["options"].([]any)[0].(string))
		case "limit":
			q.Set("limit", "2")
		case "sort":
			q.Set("sort", "-"+"created_at")
		}
	}
	page := w.get(search["href"].(string) + "?" + q.Encode())
	if n := len(page["_items"].([]any)); n != 2 || linkOf(page, "next") == "" {
		t.Fatalf("search: %d items, next %q", n, linkOf(page, "next"))
	}
	if last := w.get(linkOf(page, "next")); len(last["_items"].([]any)) != 1 || linkOf(last, "next") != "" {
		t.Errorf("the last page: %v", last["_links"])
	}
	// an item of a page is a document that can be acted on
	item := page["_items"].([]any)[0].(map[string]any)
	if rec, _ := w.run(item, "patch", `{"done":true}`); rec.Code != 200 {
		t.Errorf("patch from an item of a page: %d %s", rec.Code, rec.Body)
	}
}
