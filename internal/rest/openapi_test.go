// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package rest

import (
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"runtime/debug"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/pgtest"
)

var update = flag.Bool("update", false, "rewrite testdata golden files")

// fixedBuildInfo makes the goldens independent of the test binary's own module.
func fixedBuildInfo() (*debug.BuildInfo, bool) {
	return &debug.BuildInfo{Main: debug.Module{Path: "example.com/shop", Version: "v1.2.3"}}, true
}

func TestMain(m *testing.M) {
	readBuildInfo.Set(fixedBuildInfo)
	os.Exit(pgtest.Run(m)) // the databases of pgtest's pool are dropped at the end
}

//testhygiene:serial writes readBuildInfo, package state other tests share
func TestInfoComesFromTheBuild(t *testing.T) {
	defer readBuildInfo.Set(fixedBuildInfo)
	for _, c := range []struct {
		bi          *debug.BuildInfo
		ok          bool
		title, vers string
	}{
		{&debug.BuildInfo{Main: debug.Module{Path: "example.com/shop", Version: "v1.2.3"}}, true, "shop", "v1.2.3"},
		{&debug.BuildInfo{Main: debug.Module{Path: "example.com/shop", Version: "(devel)"}}, true, "shop", "0.0.0-dev"},
		{&debug.BuildInfo{Main: debug.Module{Path: "example.com/shop/v2", Version: "v2.0.0"}}, true, "shop", "v2.0.0"},
		{&debug.BuildInfo{Main: debug.Module{Path: "v2"}}, true, "v2", "0.0.0-dev"},
		{&debug.BuildInfo{Main: debug.Module{Path: "example.com/v2x"}}, true, "v2x", "0.0.0-dev"},
		{&debug.BuildInfo{}, true, "API", "0.0.0-dev"},
		{nil, false, "API", "0.0.0-dev"},
	} {
		readBuildInfo.Set(func() (*debug.BuildInfo, bool) { return c.bi, c.ok })
		if got := info(); got["title"] != c.title || got["version"] != c.vers {
			t.Errorf("%+v: info %v", c.bi, got)
		}
	}
}

var order = model.Resource{
	Name:   "order",
	Plural: "orders",
	Fields: []model.Field{
		{Name: "number", Type: model.String, MaxLength: 100, Filter: true},
		{Name: "total", Type: model.Int, Optional: true, Filter: true},
		{Name: "paid", Type: model.Bool, Optional: true, Filter: true},
		{Name: "placed_at", Type: model.Time, Optional: true, Filter: true},
		{Name: "contact", Type: model.Email, Optional: true, Filter: true},
		{Name: "phone", Type: model.Phone, Optional: true},
		{Name: "website", Type: model.URL, Optional: true},
		{Name: "domain", Type: model.Domain, Optional: true},
	},
}

func TestOpenAPIGolden(t *testing.T) {
	t.Parallel()
	got, err := OpenAPI([]model.Resource{order})
	if err != nil {
		t.Fatal(err)
	}
	const golden = "testdata/order.openapi.json"
	if *update {
		if err := os.WriteFile(golden, append(got, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(append(got, '\n'), want) {
		t.Fatalf("OpenAPI output differs from %s; rerun with -update and review the diff", golden)
	}
}

// TestAnActionWithNoInputDocumentsNoBodyAnswers: an action that declares no Input takes no body (Body none), so its operation lists
// no 413 or 415, says nothing of a body's media type and has no requestBody; the same action with an Input has all of them.
func TestAnActionWithNoInputDocumentsNoBodyAnswers(t *testing.T) {
	t.Parallel()
	fields := []model.Field{{Name: "carrier", Type: model.String, MaxLength: 5, Optional: true}, {Name: "state", Type: model.String, Enum: []string{"new", "done"}, Default: "new", Strict: true}}
	for name, c := range map[string]struct {
		input []string
		body  bool
	}{"no Input": {nil, false}, "an Input": {[]string{"carrier"}, true}} {
		r := model.Resource{Name: "job", Plural: "jobs", Fields: fields, Actions: []model.Action{{Name: "go", Field: "state", To: "done", From: []string{"new"}, Input: c.input}}}
		got, err := OpenAPI(model.Link([]model.Resource{r}))
		if err != nil {
			t.Fatal(err)
		}
		var doc struct {
			Paths map[string]map[string]json.RawMessage `json:"paths"` // a path item also has a `parameters` array: each member stays raw
		}
		if err := json.Unmarshal(got, &doc); err != nil {
			t.Fatal(err)
		}
		var op struct {
			Responses   map[string]json.RawMessage `json:"responses"`
			RequestBody json.RawMessage            `json:"requestBody"`
		}
		raw, ok := doc.Paths["/jobs/{id}/go"]["post"]
		if !ok || json.Unmarshal(raw, &op) != nil {
			t.Fatalf("%s: the document has no POST /jobs/{id}/go", name)
		}
		_, has413 := op.Responses["413"]
		_, has415 := op.Responses["415"]
		if has413 != c.body || has415 != c.body || (len(op.RequestBody) > 0) != c.body {
			t.Errorf("%s: 413 %v, 415 %v, requestBody %v, want all %v", name, has413, has415, len(op.RequestBody) > 0, c.body)
		}
		for _, word := range []string{"invalid_body", "unsupported_media"} {
			if bytes.Contains(raw, []byte(word)) {
				t.Errorf("%s: the operation says %q", name, word)
			}
		}
		if says := bytes.Contains(raw, []byte("the Content-Type is not JSON")); says != c.body {
			t.Errorf("%s: the operation says the Content-Type is not JSON: %v, want %v", name, says, c.body)
		}
	}
}

func TestReplacementIsDocumentedOnlyOnReads(t *testing.T) {
	t.Parallel()
	doc, err := OpenAPI([]model.Resource{{Name: model.ResDecisionVersion, Plural: "decision_versions"}})
	if err != nil {
		t.Fatal(err)
	}
	var answer struct {
		Components struct {
			Schemas map[string]struct{ Properties map[string]json.RawMessage }
		}
	}
	if err := json.Unmarshal(doc, &answer); err != nil {
		t.Fatal(err)
	}
	for _, suffix := range []string{"", "_create", "_patch", "_replace"} {
		prop := answer.Components.Schemas["decision_version"+suffix].Properties["_replacement"]
		if bytes.Contains(prop, []byte(`"visible"`)) != (suffix == "") {
			t.Errorf("replacement on %q: %s", suffix, prop)
		}
		if suffix == "" {
			var replacement struct{ ReadOnly bool }
			if err := json.Unmarshal(prop, &replacement); err != nil || !replacement.ReadOnly {
				t.Errorf("_replacement must be read only: %s (%v)", prop, err)
			}
		}
	}
}

func TestOpenAPIRejects(t *testing.T) {
	t.Parallel()
	other := model.Resource{Name: "invoice", Plural: "orders"} // plural collides with order
	cases := map[string][]model.Resource{
		"invalid resource": {{Name: "Bad"}},
		"duplicate name":   {order, order},
		"duplicate plural": {order, other},
	}
	for name, rs := range cases {
		if _, err := OpenAPI(rs); err == nil {
			t.Errorf("%s: want error, got nil", name)
		}
	}
}
