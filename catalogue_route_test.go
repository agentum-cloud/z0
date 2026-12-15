// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

// catalogueDoc is the part of /catalogue.json the route tests read.
type catalogueDoc struct {
	Operations json.RawMessage `json:"operations"`
	Problems   []struct {
		Code   string `json:"code"`
		Status int    `json:"status"`
		Retry  string `json:"retry"`
		Fix    string `json:"fix"`
	} `json:"problems"`
	Resources []struct {
		Name    string   `json:"name"`
		Actions []string `json:"actions"`
		Fields  []struct {
			Name string `json:"name"`
		} `json:"fields"`
	} `json:"resources"`
}

func readCatalogue(t *testing.T, body string) catalogueDoc {
	t.Helper()
	var d catalogueDoc
	if err := json.Unmarshal([]byte(body), &d); err != nil {
		t.Fatalf("the catalogue is not JSON: %v: %.200s", err, body)
	}
	return d
}

// TestTheCatalogueRouteServesTheOperationsInOrder: the operations member is json.Marshal of z0.Operations of the same schemas, and the
// resource filter keeps one resource's rows, in the same order, with its vocabulary.
func TestTheCatalogueRouteServesTheOperationsInOrder(t *testing.T) {
	t.Parallel()
	schemas := []Interface{Purchase{}, Docket{}}
	ops, err := Operations(schemas)
	if err != nil {
		t.Fatal(err)
	}
	want, _ := json.Marshal(ops)
	_, ts := postgresApp(t, schemas)
	code, hdr, body := hdo(t, "GET", ts.URL+"/catalogue.json", "")
	if code != 200 || !strings.HasPrefix(hdr.Get("Content-Type"), "application/json") {
		t.Fatalf("/catalogue.json: %d %v", code, hdr)
	}
	d := readCatalogue(t, body)
	if string(d.Operations) != string(want) {
		t.Errorf("operations differ from json.Marshal(Operations):\n%.300s\n%.300s", d.Operations, want)
	}
	if len(d.Resources) != 2+2+7+2 || len(d.Problems) == 0 { // with core's two decision resources, seven flow resources and two approval resources
		t.Errorf("resources %d, problems %d", len(d.Resources), len(d.Problems))
	}
	if strings.Contains(body, `"implies"`) { // a scope gives only its exact name (round table 56 #7)
		t.Errorf("the catalogue lists implications: %.300s", body)
	}

	_, _, one := hdo(t, "GET", ts.URL+"/catalogue.json?resource=docket", "")
	d = readCatalogue(t, one)
	var rows []Operation
	if err := json.Unmarshal(d.Operations, &rows); err != nil {
		t.Fatal(err)
	}
	var wantRows []Operation
	for _, o := range ops {
		if o.Resource == "docket" {
			wantRows = append(wantRows, o)
		}
	}
	if len(rows) == 0 || len(rows) != len(wantRows) {
		t.Fatalf("filtered rows %d, want %d", len(rows), len(wantRows))
	}
	for i := range rows {
		if rows[i].ID != wantRows[i].ID {
			t.Errorf("row %d: %s, want %s", i, rows[i].ID, wantRows[i].ID)
		}
	}
	if len(d.Resources) != 1 || d.Resources[0].Name != "docket" || len(d.Resources[0].Fields) == 0 {
		t.Errorf("filtered resources: %+v", d.Resources)
	}
	for _, o := range rows {
		if o.Resource != "docket" {
			t.Errorf("the filter kept %s of %s", o.ID, o.Resource)
		}
	}
}

// TestTheCatalogueRouteRefusesWhatItDoesNotKnow: an unknown resource, another parameter and a repeated one are 400 invalid_query, not an
// empty list.
func TestTheCatalogueRouteRefusesWhatItDoesNotKnow(t *testing.T) {
	t.Parallel()
	_, ts := postgresApp(t, []Interface{Docket{}})
	for _, q := range []string{"?resource=nothing", "?resource=", "?other=1", "?resource=docket&other=1", "?resource=docket&resource=docket", "?resource=docket&resource=docket&other=1", "?resource=docket&resource=nothing"} {
		code, _, body := hdo(t, "GET", ts.URL+"/catalogue.json"+q, "")
		if code != 400 || !strings.Contains(body, `"invalid_query"`) {
			t.Errorf("%s: %d %.120s", q, code, body)
		}
	}
	if code, _, _ := hdo(t, "GET", ts.URL+"/catalogue.json?resource=docket", ""); code != 200 {
		t.Errorf("a known resource: %d", code)
	}
}

// compactCatalogue is ?view=compact, as the tests read it.
type compactCatalogue struct {
	Operations []struct {
		ID       string   `json:"id"`
		Resource string   `json:"resource"`
		Name     string   `json:"name"`
		Method   string   `json:"method"`
		Path     string   `json:"path"`
		Effect   string   `json:"effect"`
		Input    []string `json:"input"`
		Query    []string `json:"query"`
		From     []string `json:"from"`
		To       string   `json:"to"`
	} `json:"operations"`
	Resources []struct {
		Name string `json:"name"`
		Href string `json:"href"`
	} `json:"resources"`
}

func fieldNames(fs []FormField) (out []string) {
	for _, f := range fs {
		out = append(out, f.Name)
	}
	return out
}

// TestTheCompactCatalogueListsEveryOperationWithNoSchema: one row per operation in the order of the full page, its input names the names of
// the full row's fields, no schema and no problem table anywhere, and each resource's href opens the plain ?resource= page.
func TestTheCompactCatalogueListsEveryOperationWithNoSchema(t *testing.T) {
	t.Parallel()
	schemas := []Interface{Purchase{}, Docket{}}
	ops, err := Operations(schemas)
	if err != nil {
		t.Fatal(err)
	}
	_, ts := postgresApp(t, schemas)
	code, _, body := hdo(t, "GET", ts.URL+"/catalogue.json?view=compact", "")
	if code != 200 {
		t.Fatalf("view=compact: %d %.200s", code, body)
	}
	var d compactCatalogue
	if err := json.Unmarshal([]byte(body), &d); err != nil {
		t.Fatal(err)
	}
	if len(d.Operations) != len(ops) {
		t.Fatalf("%d rows, want %d", len(d.Operations), len(ops))
	}
	for i, o := range ops {
		r := d.Operations[i]
		if r.ID != o.ID || r.Resource != o.Resource || r.Name != o.Name || r.Method != o.Method || r.Path != o.Path || r.Effect != string(o.Effect) ||
			r.To != o.To || !slices.Equal(r.From, o.From) || !slices.Equal(r.Input, fieldNames(o.Fields)) || !slices.Equal(r.Query, fieldNames(o.Query)) {
			t.Errorf("row %d: %+v, want the row of %s", i, r, o.ID)
		}
	}
	for _, no := range []string{"input_schema", "output_schema", `"problems"`, `"fields"`, `"errors"`, `"input":null`, `"from":null`} { // an empty member is absent or [], never null
		if strings.Contains(body, no) {
			t.Errorf("the compact page has %s", no)
		}
	}
	if len(d.Resources) != 2+2+7+2 {
		t.Fatalf("resources: %+v", d.Resources)
	}
	for _, r := range d.Resources {
		if !strings.HasPrefix(r.Href, "/catalogue.json?resource="+r.Name) {
			t.Errorf("href of %s: %s", r.Name, r.Href)
		}
	}
	code, _, full := hdo(t, "GET", ts.URL+d.Resources[0].Href, "")
	_, _, plain := hdo(t, "GET", ts.URL+"/catalogue.json?resource="+d.Resources[0].Name, "")
	if code != 200 || full != plain || !strings.Contains(full, `"input_schema"`) {
		t.Errorf("the href of %s: %d, equal to the plain page %v", d.Resources[0].Name, code, full == plain)
	}
}

// TestTheCompactCatalogueFiltersAndRefuses: the two parameters combine; an unknown view, a repeated view and a third parameter are 400
// invalid_query; the access rule is the OpenAPI document's.
func TestTheCompactCatalogueFiltersAndRefuses(t *testing.T) {
	t.Parallel()
	_, ts := postgresApp(t, []Interface{Docket{}, Purchase{}})
	_, _, body := hdo(t, "GET", ts.URL+"/catalogue.json?view=compact&resource=docket", "")
	var d compactCatalogue
	if err := json.Unmarshal([]byte(body), &d); err != nil {
		t.Fatal(err)
	}
	if len(d.Operations) == 0 || len(d.Resources) != 1 || d.Resources[0].Name != "docket" {
		t.Fatalf("view=compact&resource=docket: %.300s", body)
	}
	for _, o := range d.Operations {
		if o.Resource != "docket" {
			t.Errorf("the filter kept %s of %s", o.ID, o.Resource)
		}
	}
	for _, q := range []string{"?view=other", "?view=", "?view=compact&view=compact", "?view=compact&view=compact&other=1", "?view=compact&other=1", "?view=compact&resource=nothing", "?resource=docket&view=compact&view=other"} {
		code, _, b := hdo(t, "GET", ts.URL+"/catalogue.json"+q, "")
		if code != 400 || !strings.Contains(b, `"invalid_query"`) {
			t.Errorf("%s: %d %.120s", q, code, b)
		}
	}
	f := newAuth(t, nil, []Interface{Order{}})
	if c := f.do("GET", "/catalogue.json?view=compact", bearerOf("rest")...).Code; c != 200 {
		t.Errorf("with a token: %d", c)
	}
	if c := f.do("GET", "/catalogue.json?view=compact").Code; c != 401 {
		t.Errorf("with no token: %d", c)
	}
}

// TestTheEntryLinksTheCompactCatalogue: the entry has _links.catalogue, with the root the other pages have, under a base path and under
// http.StripPrefix; the full page stays the same, with no relation of its own.
func TestTheEntryLinksTheCompactCatalogue(t *testing.T) {
	t.Parallel()
	hyper := []string{"Accept", "application/vnd.z0+json"}
	_, ts := postgresApp(t, []Interface{Docket{}})
	_, _, root := hdo(t, "GET", ts.URL+"/", "", hyper...)
	if !strings.Contains(root, `"catalogue":{"href":"/catalogue.json?view=compact"}`) || strings.Contains(root, `"href":"/catalogue.json"`) {
		t.Errorf("the entry: %.400s", root)
	}

	h := handlerFor(t, []Interface{Docket{}}, WithBasePath("/api"))
	r := httptest.NewRequest("GET", "/", nil)
	r.Header.Set("Accept", hyper[1])
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if !strings.Contains(w.Body.String(), `"catalogue":{"href":"/api/catalogue.json?view=compact"}`) {
		t.Errorf("under a base path: %.400s", w.Body)
	}
	r = httptest.NewRequest("GET", "/catalogue.json?view=compact", nil) // WithBasePath only prefixes the links; the routes are served at the root
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if !strings.Contains(w.Body.String(), `"href":"/api/catalogue.json?resource=docket"`) {
		t.Errorf("the resource href under a base path: %.300s", w.Body)
	}

	mux := http.NewServeMux()
	mux.Handle("/api/", http.StripPrefix("/api", handlerFor(t, []Interface{Docket{}})))
	ps := httptest.NewServer(mux)
	t.Cleanup(ps.Close)
	_, _, root = hdo(t, "GET", ps.URL+"/api/", "", hyper...)
	if !strings.Contains(root, `"catalogue":{"href":"/api/catalogue.json?view=compact"}`) || !strings.Contains(root, `"service-desc":{"href":"/api/openapi.json"}`) {
		t.Errorf("under StripPrefix: %.400s", root)
	}
	_, _, page := hdo(t, "GET", ps.URL+"/api/catalogue.json?view=compact", "")
	if !strings.Contains(page, `"href":"/api/catalogue.json?resource=docket"`) {
		t.Errorf("the resource href under StripPrefix: %.300s", page)
	}
}

// TestTheCatalogueOverMCPFitsTheAnswerLimit: open with no href, the catalogue link, then a resource's href: both answers are returned; the
// whole page is still refused as too long; the instructions and the description of open name the link.
func TestTheCatalogueOverMCPFitsTheAnswerLimit(t *testing.T) {
	t.Parallel()
	ts := httptest.NewServer(handlerFor(t, []Interface{Order{}, Purchase{}, Docket{}}))
	t.Cleanup(ts.Close)
	cs := mcpSession(t, ts.URL+"/mcp")
	var entry struct {
		Document struct {
			Links struct {
				Catalogue struct{ Href string } `json:"catalogue"`
			} `json:"_links"`
		}
	}
	text, isErr := tool(t, cs, "open", nil)
	if err := json.Unmarshal([]byte(text), &entry); isErr || err != nil || entry.Document.Links.Catalogue.Href == "" {
		t.Fatalf("the entry: %v %v %.300s", isErr, err, text)
	}
	text, isErr = tool(t, cs, "open", map[string]any{"href": entry.Document.Links.Catalogue.Href})
	if isErr || len(text) > 30000 {
		t.Fatalf("the compact catalogue: %v, %d characters: %.200s", isErr, len(text), text)
	}
	var page struct {
		Document compactCatalogue
	}
	if err := json.Unmarshal([]byte(text), &page); err != nil || len(page.Document.Resources) == 0 {
		t.Fatalf("the compact catalogue: %v %.300s", err, text)
	}
	for _, r := range page.Document.Resources {
		if r.Name != "docket" {
			continue
		}
		if text, isErr = tool(t, cs, "open", map[string]any{"href": r.Href}); isErr || !strings.Contains(text, `"input_schema"`) {
			t.Errorf("the href of docket: %v %.200s", isErr, text)
		}
	}
	if text, isErr = tool(t, cs, "open", map[string]any{"href": "/catalogue.json"}); !isErr || !strings.Contains(text, "too long") {
		t.Errorf("the whole page: %v %.200s", isErr, text)
	}
	tools, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tl := range tools.Tools {
		if tl.Name == "open" && !strings.Contains(tl.Description, "catalogue link") {
			t.Errorf("the description of open: %s", tl.Description)
		}
	}
}

// TestTheCatalogueRouteHasTheAccessRuleOfTheOpenAPIDocument: for each of the cases /openapi.json has, the two answer the same status.
func TestTheCatalogueRouteHasTheAccessRuleOfTheOpenAPIDocument(t *testing.T) {
	t.Parallel()
	both := func(name string, do func(path string) int, want int) {
		t.Helper()
		o, c := do("/openapi.json"), do("/catalogue.json")
		if o != want || c != o {
			t.Errorf("%s: openapi %d, catalogue %d, want %d", name, o, c, want)
		}
	}
	f := newAuth(t, nil, []Interface{Order{}})
	both("token", func(p string) int { return f.do("GET", p, bearerOf("rest")...).Code }, 200)
	both("no token", func(p string) int { return f.do("GET", p).Code }, 401)
	both("bad token", func(p string) int { return f.do("GET", p, bearerOf("nope")...).Code }, 401)

	_, ts := postgresApp(t, []Interface{Order{}})
	both("no WithAuth", func(p string) int { c, _, _ := hdo(t, "GET", ts.URL+p, ""); return c }, 200)

	v := anonBlog(t)
	both("visitor", func(p string) int { return v.do("GET", p).Code }, 401)
	both("visitor with a token", func(p string) int { return v.do("GET", p, bearerOf("rest")...).Code }, 200)
}
