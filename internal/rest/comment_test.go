// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package rest

import (
	"encoding/json"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/testdb"
)

// noted has a Comment on a text and on an email (a type that describes itself too), and a field with none.
var noted = model.Resource{
	Name:   "note",
	Plural: "notes",
	Fields: []model.Field{
		{Name: "title", Type: model.String, MaxLength: 20, Comment: "What the note is about."},
		{Name: "author", Type: model.Email, Optional: true, Comment: "Who wrote it."},
		{Name: "body", Type: model.String, Optional: true},
	},
}

func TestACommentIsTheDescriptionInOpenAPIAndTheForms(t *testing.T) {
	t.Parallel()
	raw, err := OpenAPI([]model.Resource{noted})
	if err != nil {
		t.Fatal(err)
	}
	var api struct {
		Components struct {
			Schemas map[string]struct {
				Properties map[string]map[string]any
			}
		}
	}
	if err := json.Unmarshal(raw, &api); err != nil {
		t.Fatal(err)
	}
	for _, schema := range []string{"note", "note_create", "note_patch"} {
		p := api.Components.Schemas[schema].Properties
		if p["title"]["description"] != "What the note is about." {
			t.Errorf("%s.title: %v", schema, p["title"])
		}
		if p["author"]["description"] != "Who wrote it. (kept in lower case)" { // the type's own words are kept after the author's
			t.Errorf("%s.author: %v", schema, p["author"])
		}
		if _, has := p["body"]["description"]; has {
			t.Errorf("%s.body has a description it was not given: %v", schema, p["body"])
		}
	}

	h, err := Handler([]model.Resource{noted}, testdb.NewStore(t, noted))
	if err != nil {
		t.Fatal(err)
	}
	h = versioned(h)
	w := call(h, "POST", "/notes", `{"title":"Hello"}`, nil)
	var rec model.Record
	unmarshal(t, w.Body.Bytes(), &rec)
	d := doc(t, call(h, "GET", "/notes/"+rec["id"].(string), "", asHyper))
	want := map[string]any{"title": "What the note is about.", "author": "Who wrote it.", "body": nil}
	for _, f := range d["_fields"].([]any) {
		m := f.(map[string]any)
		if m["description"] != want[m["name"].(string)] {
			t.Errorf("_fields %v: description %v", m["name"], m["description"])
		}
	}
}
