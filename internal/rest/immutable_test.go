// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package rest

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/testdb"
)

// sealed has an Immutable field with a Comment, one without, and a field that is not Immutable.
var sealed = model.Resource{
	Name:   "seal",
	Plural: "seals",
	Fields: []model.Field{
		{Name: "number", Type: model.String, MaxLength: 20, Immutable: true, Comment: "The number."},
		{Name: "email", Type: model.Email, Immutable: true},
		{Name: "note", Type: model.String, Optional: true},
	},
}

func TestAnImmutableFieldIsSaidInOpenAPIAndTheForms(t *testing.T) {
	t.Parallel()
	raw, err := OpenAPI([]model.Resource{sealed})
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
	for _, schema := range []string{"seal", "seal_create", "seal_patch"} { // the client may repeat the value, so the field stays in all
		p := api.Components.Schemas[schema].Properties
		if p["number"]["description"] != "The number. "+model.ImmutableText || p["email"]["description"] != "kept in lower case "+model.ImmutableText {
			t.Errorf("%s: %v %v", schema, p["number"], p["email"])
		}
		if _, has := p["note"]["description"]; has {
			t.Errorf("%s.note has a description it was not given: %v", schema, p["note"])
		}
	}
	if !strings.Contains(string(raw), `"immutable"`) {
		t.Error("the problem enum has no immutable code for an app with an Immutable field")
	}
	plain, _ := OpenAPI([]model.Resource{noted})
	if strings.Contains(string(plain), "mmutable") {
		t.Error("an app with no Immutable field says something about it in OpenAPI")
	}

	h, err := Handler([]model.Resource{sealed}, testdb.NewStore(t, sealed))
	if err != nil {
		t.Fatal(err)
	}
	h = versioned(h)
	w := call(h, "POST", "/seals", `{"number":"1","email":"a@b.co"}`, nil)
	var rec model.Record
	unmarshal(t, w.Body.Bytes(), &rec)
	d := doc(t, call(h, "GET", "/seals/"+rec["id"].(string), "", asHyper))
	want := map[string]any{"number": true, "email": true, "note": nil}
	for _, f := range d["_fields"].([]any) {
		m := f.(map[string]any)
		if m["immutable"] != want[m["name"].(string)] {
			t.Errorf("_fields %v: immutable %v", m["name"], m["immutable"])
		}
	}
}
