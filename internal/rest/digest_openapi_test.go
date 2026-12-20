// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package rest

import (
	"bytes"
	jsonv2 "encoding/json/v2"
	"slices"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

// Go-must (18.27a G3): the OpenAPI lists the code generated for a service whose only special field is a Digest or a hint (a body naming
// either answers it), and not for one with neither.
func TestOpenAPIListsGeneratedForADigestOrHint(t *testing.T) {
	t.Parallel()
	plain := model.Resource{Name: "note", Plural: "notes", Fields: []model.Field{{Name: "text", Type: model.String}}}
	token := model.Field{Name: "token", Type: model.String, Digest: true, DigestPrefix: "p_", Secret: true, Unique: true, Optional: true, MaxLength: model.DigestLen}
	hint := model.Field{Name: "hint", Type: model.String, Hint: "token", Optional: true, MaxLength: 6}
	for name, c := range map[string]struct {
		r    model.Resource
		want bool
	}{
		"no special field": {plain, false},
		"a Digest":         {model.Resource{Name: "key", Plural: "keys", Fields: []model.Field{token}}, true},
		"a hint":           {model.Resource{Name: "key", Plural: "keys", Fields: []model.Field{token, hint}}, true},
	} {
		got, err := OpenAPI(model.Link([]model.Resource{c.r}))
		if err != nil {
			t.Fatal(err)
		}
		if has := bytes.Contains(got, []byte(`"generated"`)); has != c.want {
			t.Errorf("%s: the document lists generated: %v, want %v", name, has, c.want)
		}
	}
}

// Go-must (18.27a F7): the OpenAPI lists the code immutable for a service whose only such field is the Input of an action r.Only gives (a
// body of another handler naming it answers immutable), and not for one whose action is no Only.
func TestOpenAPIListsImmutableForAnOnlyInput(t *testing.T) {
	t.Parallel()
	r := model.Resource{Name: "note", Plural: "notes", Fields: []model.Field{{Name: "text", Type: model.String}, {Name: "memo", Type: model.String}},
		Actions: []model.Action{{Name: "remark", Input: []string{"memo"}}}}
	only := r
	only.Only = map[string]string{"remark": "h"}
	patch := r
	patch.Only = map[string]string{string(model.OpPatch): "h"} // {res, patch} takes every action of the resource (Resource.ActionOwner)
	for name, c := range map[string]struct {
		r    model.Resource
		want bool
	}{"an action of no handler": {r, false}, "an Only action's Input": {only, true}, "the patch claim takes every action": {patch, true}} {
		got, err := OpenAPI(model.Link([]model.Resource{c.r}))
		if err != nil {
			t.Fatal(err)
		}
		if has := bytes.Contains(got, []byte(`"immutable"`)); has != c.want {
			t.Errorf("%s: the document lists immutable: %v, want %v", name, has, c.want)
		}
	}
}

// Go-must: the OpenAPI of a resource with a Digest field names the value in the answers that carry it and in no other schema: the record,
// the create body and the patch body hold no member for it; the 201 of the create and the 200 of the activate answer a schema that adds it,
// read-only, and say the answer is not cached.
func TestTheOpenAPIOfADigestResource(t *testing.T) {
	t.Parallel()
	key := model.Resource{Name: "key", Plural: "keys", Fields: []model.Field{
		{Name: "name", Type: model.String},
		{Name: "token", Type: model.String, Digest: true, DigestPrefix: "p_", Secret: true, Unique: true, Optional: true, MaxLength: model.DigestLen},
		{Name: "hint", Type: model.String, Hint: "token", Optional: true, MaxLength: 6},
	}}
	note := model.Resource{Name: "note", Plural: "notes", Fields: []model.Field{{Name: "text", Type: model.String}}}
	got, err := OpenAPI(model.Link([]model.Resource{key, note}))
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := jsonv2.Unmarshal(got, &doc); err != nil {
		t.Fatal(err)
	}
	at := func(v any, keys ...string) any {
		for _, k := range keys {
			m, _ := v.(map[string]any)
			v = m[k]
		}
		return v
	}
	var holders []string // the component schemas that have a member named token
	for name, s := range at(doc, "components", "schemas").(map[string]any) {
		if at(s, "properties", "token") != nil {
			holders = append(holders, name)
		}
	}
	if !slices.Equal(holders, []string{"key_issued"}) {
		t.Fatalf("the schemas with a token member: %v, want key_issued alone", holders)
	}
	if at(doc, "components", "schemas", "note_issued") != nil {
		t.Error("a resource with no Digest field has an issued schema")
	}
	token := at(doc, "components", "schemas", "key_issued", "properties", "token")
	if at(token, "readOnly") != true || at(token, "type") != "string" || at(token, "pattern") != "^p_[A-Za-z0-9_-]{43}$" {
		t.Errorf("the token member: %v, want read-only text of the shape of the value", token)
	}
	if req, _ := at(doc, "components", "schemas", "key_issued", "required").([]any); slices.Contains(req, any("token")) {
		t.Error("the token is required in the answer: an answer to an agent has none")
	}
	if at(doc, "components", "schemas", "key_issued", "properties", "hint") == nil || at(doc, "components", "schemas", "key", "properties", "hint") == nil {
		t.Error("the hint is a plain field of the record and of the issued answer")
	}
	for name, route := range map[string][]string{
		"the 201 of the create":   {"paths", "/keys", "post", "responses", "201"},
		"the 200 of the activate": {"paths", "/keys/{id}/activate", "post", "responses", "200"},
	} {
		resp := at(doc, route...)
		if ref := at(resp, "content", "application/json", "schema", "$ref"); ref != "#/components/schemas/key_issued" {
			t.Errorf("%s answers %v, want key_issued", name, ref)
		}
		if at(resp, "headers", "Cache-Control") == nil {
			t.Errorf("%s does not say the answer is not cached", name)
		}
	}
	for name, route := range map[string][]string{
		"the get":  {"paths", "/keys/{id}", "get", "responses", "200"},
		"the put":  {"paths", "/keys/{id}", "put", "responses", "200"},
		"the note": {"paths", "/notes", "post", "responses", "201"},
	} {
		if ref := at(doc, append(route, "content", "application/json", "schema", "$ref")...); ref == "#/components/schemas/key_issued" {
			t.Errorf("%s answers the issued schema", name)
		}
	}
}
