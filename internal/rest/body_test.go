// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package rest

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/engine"
	"github.com/agentum-cloud/z0/internal/model"
)

// rg3d-4: a body over its cap at a cross-origin route is a 413 that closes the connection, as at any other route: the CORS wrapper of the
// refusal does not hide the server's own requestTooLarge (net/http's Connection: close), so the rest of the body is never read.
func TestABodyOverItsCapAtACrossRouteClosesTheConnection(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		ReadBody(w, AsCross(req), 16, func(model.Record) error { return nil })
	}))
	t.Cleanup(srv.Close)
	resp, err := http.Post(srv.URL, "application/json", strings.NewReader(`{"a":"`+strings.Repeat("x", 56)+`"}`))
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusRequestEntityTooLarge || !resp.Close || resp.Header.Get("Access-Control-Allow-Origin") != "*" {
		t.Errorf("a 64-byte body over a cap of 16 at a cross route: %d, Close %v, origin %q; want 413, the connection closed, any origin", resp.StatusCode, resp.Close, resp.Header.Get("Access-Control-Allow-Origin"))
	}
}

// A fault of the check is the 400 invalid_record of a record, with the fault's pointer.
func TestABodyItsCheckRefusesIsAnInvalidRecord(t *testing.T) {
	t.Parallel()
	req := httptest.NewRequest("POST", "/x", strings.NewReader(`{"a":1}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	_, ok := ReadBody(w, req, 64, func(model.Record) error {
		return &engine.Invalid{Errs: []model.FieldError{{Field: "/a", Code: "bad_value", Detail: "no"}}}
	})
	if ok || w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), `"code":"invalid_record"`) || !strings.Contains(w.Body.String(), `"field":"/a"`) {
		t.Errorf("%v %d %s, want a 400 invalid_record at /a", ok, w.Code, w.Body)
	}
}

// The catalogue takes resource and view, each once, and view=templates with a resource alone; anything else is a 400 that says so.
func TestTheCataloguePageRefusesAnotherParameter(t *testing.T) {
	t.Parallel()
	page := CataloguePage(nil, []string{}, func(string) string { return "" }, func(string) map[string]any { return nil }, func(string) any { return nil }, func(string) any { return nil }, "")
	for _, q := range []string{"?x=1", "?view=full", "?view=compact&view=compact", "?view=templates", "?view=templates&view=templates&resource=x", "?view=rule", "?view=compact&view=compact&y=1"} {
		w := httptest.NewRecorder()
		page(w, httptest.NewRequest("GET", "/catalogue.json"+q, nil))
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), `"code":"invalid_query"`) {
			t.Errorf("%s: %d %s, want a 400 invalid_query", q, w.Code, w.Body)
		}
	}
}

// A resource that is named keeps its own rows, in the full page and in the compact one, and is what the other views answer of.
func TestTheCataloguePageKeepsTheRowsOfOneResource(t *testing.T) {
	t.Parallel()
	rs := []model.Resource{{Name: "note", Plural: "notes"}, {Name: "task", Plural: "tasks"}}
	page := CataloguePage(rs, []string{"note", "task"}, func(op string) string { return op }, func(op string) map[string]any { return map[string]any{"id": op} }, func(string) any { return nil }, func(string) any { return nil }, "")
	for query, want := range map[string]int{"": 2, "?resource=task": 1, "?view=compact": 2, "?view=compact&resource=task": 1} {
		w := httptest.NewRecorder()
		page(w, httptest.NewRequest("GET", "/catalogue.json"+query, nil))
		var doc struct {
			Operations []any
			Resources  []struct{ Name string }
		}
		if err := json.Unmarshal(w.Body.Bytes(), &doc); err != nil || w.Code != 200 || len(doc.Operations) != want || len(doc.Resources) != want || doc.Resources[want-1].Name != "task" {
			t.Errorf("%q: %d %v %s", query, w.Code, err, w.Body)
		}
	}
	said := func(view string) func(string) any { return func(of string) any { return view + " of " + of } }
	views := CataloguePage(rs, []string{}, nil, nil, said("templates"), said("rule"), "")
	for _, view := range []string{"templates", "rule"} {
		w := httptest.NewRecorder()
		if views(w, httptest.NewRequest("GET", "/catalogue.json?resource=task&view="+view, nil)); w.Body.String() != `"`+view+` of task"` {
			t.Errorf("view=%s: %d %s", view, w.Code, w.Body)
		}
	}
	for _, twice := range []string{"?resource=task&resource=task", "?resource=task&resource=task&x=1"} {
		w := httptest.NewRecorder()
		if page(w, httptest.NewRequest("GET", "/catalogue.json"+twice, nil)); w.Code != http.StatusBadRequest {
			t.Errorf("%s: %d", twice, w.Code)
		}
	}
}

// A download is an operation with a scope of its own: a token without it is refused before the record is read (there is no store here).
func TestADownloadAsksItsOwnScopeFirst(t *testing.T) {
	t.Parallel()
	h := resourceHandler{r: model.Resource{Name: "doc", Plural: "docs"}}
	req := httptest.NewRequest("GET", "/docs/x/scan/download", nil)
	req = req.WithContext(model.WithActor(req.Context(), model.Actor{ID: "a", Token: &model.Token{Scopes: []string{"docs:get"}, Check: true}}))
	w := httptest.NewRecorder()
	h.serveFile(w, req, "scan", false)
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), `"code":"insufficient_scope"`) {
		t.Errorf("%d %s, want a 403 insufficient_scope", w.Code, w.Body)
	}
}
