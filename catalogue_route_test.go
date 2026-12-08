// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"encoding/json"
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
	schemas := []Interface{Purchase{}, Docket{}}
	ops, err := Operations(schemas)
	if err != nil {
		t.Fatal(err)
	}
	want, _ := json.Marshal(ops)
	_, ts := memoryApp(t, schemas)
	code, hdr, body := hdo(t, "GET", ts.URL+"/catalogue.json", "")
	if code != 200 || !strings.HasPrefix(hdr.Get("Content-Type"), "application/json") {
		t.Fatalf("/catalogue.json: %d %v", code, hdr)
	}
	d := readCatalogue(t, body)
	if string(d.Operations) != string(want) {
		t.Errorf("operations differ from json.Marshal(Operations):\n%.300s\n%.300s", d.Operations, want)
	}
	if len(d.Resources) != 2+3+5 || len(d.Problems) == 0 { // with core's three decision resources and five flow resources
		t.Errorf("resources %d, problems %d", len(d.Resources), len(d.Problems))
	}
	if strings.Contains(body, `"partitioning"`) { // an app with no partitioning has no such member
		t.Errorf("the catalogue of an app that does not partition has a partitioning member: %.300s", body)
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
	_, ts := memoryApp(t, []Interface{Docket{}})
	for _, q := range []string{"?resource=nothing", "?resource=", "?other=1", "?resource=docket&other=1", "?resource=docket&resource=docket", "?resource=docket&resource=nothing"} {
		code, _, body := hdo(t, "GET", ts.URL+"/catalogue.json"+q, "")
		if code != 400 || !strings.Contains(body, `"invalid_query"`) {
			t.Errorf("%s: %d %.120s", q, code, body)
		}
	}
	if code, _, _ := hdo(t, "GET", ts.URL+"/catalogue.json?resource=docket", ""); code != 200 {
		t.Errorf("a known resource: %d", code)
	}
}

// TestTheCatalogueRouteIsNotLinked: no entry link names it (the relations are Promised, adding one is not this change).
func TestTheCatalogueRouteIsNotLinked(t *testing.T) {
	_, ts := memoryApp(t, []Interface{Docket{}})
	_, _, root := hdo(t, "GET", ts.URL+"/", "", "Accept", "application/vnd.z0+json")
	if strings.Contains(root, "catalogue") {
		t.Errorf("the entry links the catalogue: %.300s", root)
	}
}

// TestTheCatalogueRouteHasTheAccessRuleOfTheOpenAPIDocument: for each of the cases /openapi.json has, the two answer the same status.
func TestTheCatalogueRouteHasTheAccessRuleOfTheOpenAPIDocument(t *testing.T) {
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

	_, ts := memoryApp(t, []Interface{Order{}})
	both("no WithAuth", func(p string) int { c, _, _ := hdo(t, "GET", ts.URL+p, ""); return c }, 200)

	v := anonBlog(t)
	both("visitor", func(p string) int { return v.do("GET", p).Code }, 401)
	both("visitor with a token", func(p string) int { return v.do("GET", p, bearerOf("rest")...).Code }, 200)
}
