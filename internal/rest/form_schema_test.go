// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package rest

import (
	"context"
	"encoding/json"
	"slices"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/testdb"
	"github.com/google/jsonschema-go/jsonschema"
)

// formFixture has one field of each kind whose `required` the body schemas and the forms once derived twice: a Default, a HookSet, a
// non-Optional Secret, a Strict enum whose move takes an Input field, and an Immutable field.
func formFixture() []model.Resource {
	hook := func(_ context.Context, req model.Request, rec map[string]any) error {
		if req.Op == model.OpCreate {
			rec["serial"] = "S-1"
		}
		return nil
	}
	return []model.Resource{{Name: "gadget", Plural: "gadgets", Hook: hook,
		Fields: []model.Field{
			{Name: "name", Type: model.String},
			{Name: "tier", Type: model.String, Default: "basic"},
			{Name: "serial", Type: model.String, HookSet: true},
			{Name: "pin", Type: model.String, Secret: true},
			{Name: "state", Type: model.String, Enum: []string{"new", "shipped"}, Default: "new", Strict: true},
			{Name: "carrier", Type: model.String},
			{Name: "code", Type: model.String, Immutable: true},
		},
		Actions: []model.Action{{Name: "ship", Field: "state", To: "shipped", From: []string{"new"}, Input: []string{"carrier"}}}}}
}

// formNames is the names of the entries of a _fields that are required, and fails on an entry that is required and readOnly.
func formNames(t *testing.T, where string, fields any) []string {
	t.Helper()
	b, _ := json.Marshal(fields)
	var fs []map[string]any
	unmarshal(t, b, &fs)
	var out []string
	for _, f := range fs {
		if f["required"] == true {
			out = append(out, f["name"].(string))
			if f["readOnly"] == true {
				t.Errorf("%s: %v is required and readOnly", where, f["name"])
			}
		}
	}
	slices.Sort(out)
	return out
}

// TestTheFormOfEachControlIsItsOperationsSchema: the `required` names of the _fields of a list, of a record and of a move control, and of
// every catalogue node, are the `required` of the input schema of the operation they belong to.
func TestTheFormOfEachControlIsItsOperationsSchema(t *testing.T) {
	t.Parallel()
	rs := model.Link(formFixture())
	nodes, err := Nodes(rs)
	if err != nil {
		t.Fatal(err)
	}
	schemaNames := func(op model.Operation) []string {
		var s struct{ Required []string }
		unmarshal(t, nodes[op.ID].Input, &s)
		slices.Sort(s.Required)
		return s.Required
	}
	want := map[string][]string{}
	for _, op := range model.Catalogue(rs[0]) {
		n := nodes[op.ID]
		if n.Fields == nil {
			continue
		}
		if got := formNames(t, op.ID, n.Fields); !slices.Equal(got, schemaNames(op)) {
			t.Errorf("catalogue %s: _fields require %v, its input schema %v", op.ID, got, schemaNames(op))
		}
		switch op.Body {
		case model.BodyCreate:
			want["create"] = schemaNames(op)
		case model.BodyRecord:
			want["replace"] = schemaNames(op)
		case model.BodyAction:
			want[op.Action.Name] = schemaNames(op)
		}
	}
	h, err := Handler(formFixture(), testdb.NewStore(t, formFixture()...))
	if err != nil {
		t.Fatal(err)
	}
	if len(want["ship"]) != 0 || !slices.Contains(want["create"], "pin") || slices.Contains(want["create"], "tier") {
		t.Fatalf("the fixture is not the one the test means: %v", want)
	}
	list := doc(t, call(h, "GET", "/gadgets", "", asHyper))
	if got := formNames(t, "list", list["_fields"]); !slices.Equal(got, want["create"]) {
		t.Errorf("list _fields require %v, the create schema %v", got, want["create"])
	}
	w := call(h, "POST", "/gadgets", `{"name":"a","pin":"p","code":"c","carrier":"x"}`, asHyper)
	if w.Code != 201 {
		t.Fatalf("create: %d %s", w.Code, w.Body)
	}
	rec := doc(t, w)
	if got := formNames(t, "record", rec["_fields"]); !slices.Equal(got, want["replace"]) {
		t.Errorf("record _fields require %v, the replace schema %v", got, want["replace"])
	}
	ship := controlsOf(rec)["ship"]
	if ship == nil {
		t.Fatalf("no control ship: %v", rec["_controls"])
	}
	if got := formNames(t, "ship", ship["fields"]); !slices.Equal(got, want["ship"]) {
		t.Errorf("control ship requires %v, the move schema %v", got, want["ship"])
	}
}

// TestEveryGetBodyValidatesAgainstTheReplaceSchema: a body a read answers is valid for the `_replace` schema, so a readOnly field stays in
// its properties and a form built from it may show the field.
func TestEveryGetBodyValidatesAgainstTheReplaceSchema(t *testing.T) {
	t.Parallel()
	rs := model.Link(formFixture())
	h, err := Handler(formFixture(), testdb.NewStore(t, formFixture()...))
	if err != nil {
		t.Fatal(err)
	}
	w := call(h, "POST", "/gadgets", `{"name":"a","pin":"p","code":"c","carrier":"x"}`, nil)
	if w.Code != 201 {
		t.Fatalf("create: %d %s", w.Code, w.Body)
	}
	var made map[string]any
	unmarshal(t, w.Body.Bytes(), &made)
	b, _ := json.Marshal(model.ReplaceSchema(rs[0]))
	var s jsonschema.Schema
	unmarshal(t, b, &s)
	resolved, err := s.Resolve(nil)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	unmarshal(t, call(h, "GET", "/gadgets/"+made["id"].(string), "", nil).Body.Bytes(), &got)
	if err := resolved.Validate(got); err != nil {
		t.Errorf("the body of a get is not valid for the replace schema: %v", err)
	}
}
