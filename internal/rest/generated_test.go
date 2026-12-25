// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package rest

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/testdb"
)

// numbered has a Generated field with a Comment and a field that is not Generated.
var numbered = model.Resource{
	Name:   "invoice",
	Plural: "invoices",
	Fields: []model.Field{
		{Name: "number", Type: model.String, MaxLength: 20, Optional: true, Generated: true, Comment: "The number."},
		{Name: "note", Type: model.String, Optional: true},
	},
}

func TestAGeneratedFieldIsSaidInOpenAPIAndTheForms(t *testing.T) {
	t.Parallel()
	raw, err := OpenAPI([]model.Resource{numbered})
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
	for _, schema := range []string{"invoice", "invoice_create", "invoice_patch"} {
		p := api.Components.Schemas[schema].Properties
		if p["number"]["readOnly"] != true || p["number"]["description"] != "The number. "+model.GeneratedText {
			t.Errorf("%s.number: %v, want readOnly and the sentence", schema, p["number"])
		}
		if _, has := p["note"]["readOnly"]; has {
			t.Errorf("%s.note is readOnly: %v", schema, p["note"])
		}
	}
	if !strings.Contains(string(raw), `"generated"`) {
		t.Error("the problem enum has no generated code for an app with a Generated field")
	}
	plain, _ := OpenAPI([]model.Resource{noted})
	if strings.Contains(string(plain), "enerated") {
		t.Error("an app with no Generated field says something about it in OpenAPI")
	}

	h, err := Handler([]model.Resource{numbered}, testdb.NewStore(t, numbered))
	if err != nil {
		t.Fatal(err)
	}
	h = versioned(h)
	w := call(h, "POST", "/invoices", `{}`, nil)
	var rec model.Record
	unmarshal(t, w.Body.Bytes(), &rec)
	d := doc(t, call(h, "GET", "/invoices/"+rec["id"].(string), "", asHyper))
	want := map[string]any{"number": true, "note": nil}
	for _, f := range d["_fields"].([]any) {
		m := f.(map[string]any)
		if m["readOnly"] != want[m["name"].(string)] {
			t.Errorf("_fields %v: readOnly %v", m["name"], m["readOnly"])
		}
	}
}

// A resource with a hook documents the 422 of its delete and its restore, which the hook may refuse; one with none does not.
func TestADeleteAndARestoreOfAHookedResourceDocumentTheRefusal(t *testing.T) {
	t.Parallel()
	hooked := numbered
	hooked.Hook = func(context.Context, model.Request, map[string]any) error { return nil }
	for _, c := range []struct {
		r    model.Resource
		want bool
	}{{hooked, true}, {numbered, false}} {
		raw, err := OpenAPI([]model.Resource{c.r})
		if err != nil {
			t.Fatal(err)
		}
		var api struct {
			Paths map[string]map[string]json.RawMessage
		}
		if err := json.Unmarshal(raw, &api); err != nil {
			t.Fatal(err)
		}
		for path, method := range map[string]string{"/invoices/{id}": "delete", "/invoices/{id}/restore": "post"} {
			var op struct {
				Responses map[string]struct{ Description string }
			}
			if err := json.Unmarshal(api.Paths[path][method], &op); err != nil {
				t.Fatal(err)
			}
			if has := strings.Contains(op.Responses["422"].Description, "hook"); has != c.want { // a restore has a 422 of its Idempotency-Key anyway
				t.Errorf("%s %s, hook %v: the 422 says %q", method, path, c.r.Hook != nil, op.Responses["422"].Description)
			}
		}
	}
}
