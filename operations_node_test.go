// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/google/jsonschema-go/jsonschema"
)

// Docket is a resource that describes itself and its move.
type Docket struct{ Schema }

func (Docket) Comment() string { return "a case file" }
func (Docket) Fields() []Field {
	return []Field{Enum("state").Values("open", "closed").Default("open"), String("title").MaxLen(20)}
}
func (Docket) Actions() []Action {
	return []Action{Act("close").Sets("state", "closed").From("open").Comment("close the case file")}
}

func nodeOps(t *testing.T, schemas ...Interface) map[string]Operation {
	t.Helper()
	ops, err := Operations(schemas)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]Operation{}
	for _, o := range ops {
		out[o.ID] = o
	}
	return out
}

func validates(t *testing.T, schema json.RawMessage, body string) bool {
	t.Helper()
	var s jsonschema.Schema
	if err := json.Unmarshal(schema, &s); err != nil {
		t.Fatal(err)
	}
	rs, err := s.Resolve(nil)
	if err != nil {
		t.Fatal(err)
	}
	var v any
	if err := json.Unmarshal([]byte(body), &v); err != nil {
		t.Fatal(err)
	}
	return rs.Validate(v) == nil
}

// TestANodeIsDrawnFromTheCatalogueRow: the label is the OpenAPI summary, the ports are ok and error, the group the resource, and the
// description a move's or a resource's Comment.
func TestANodeIsDrawnFromTheCatalogueRow(t *testing.T) {
	t.Parallel()
	ops := nodeOps(t, Purchase{}, Docket{})
	_, ts := postgresApp(t, []Interface{Purchase{}, Docket{}})
	_, _, doc := hdo(t, "GET", ts.URL+"/openapi.json", "")
	var api struct {
		Paths map[string]map[string]json.RawMessage
	}
	if err := json.Unmarshal([]byte(doc), &api); err != nil {
		t.Fatal(err)
	}
	summaries := map[string]string{}
	for _, byMethod := range api.Paths {
		for _, raw := range byMethod {
			var o struct{ OperationID, Summary, Description string }
			if json.Unmarshal(raw, &o) != nil {
				continue // the parameters of the path
			}
			summaries[o.OperationID] = o.Summary
			if o.OperationID == "close_docket" && o.Description != "close the case file" {
				t.Errorf("the OpenAPI description of the move: %q", o.Description)
			}
		}
	}
	for id, o := range ops {
		if o.Label != summaries[id] {
			t.Errorf("%s: label %q, OpenAPI summary %q", id, o.Label, summaries[id])
		}
		if !reflect.DeepEqual(o.Outputs, []string{"ok", "error"}) {
			t.Errorf("%s: ports %v", id, o.Outputs)
		}
		if (o.Group == "") != (id == "batch") || o.Group != o.Resource {
			t.Errorf("%s: group %q", id, o.Group)
		}
	}
	for id, want := range map[string]string{"close_docket": "close the case file", "get_docket": "a case file", "pay_purchase": "", "batch": ""} {
		if got := ops[id].Description; got != want {
			t.Errorf("%s: description %q, want %q", id, got, want)
		}
	}
}

// TestAnInputSchemaIsWhatTheRouteAccepts: the schema of a body accepts a body the route answers 2xx to and refuses one it answers 400 to.
func TestAnInputSchemaIsWhatTheRouteAccepts(t *testing.T) {
	t.Parallel()
	ops := nodeOps(t, Purchase{}, Docket{})
	_, ts := postgresApp(t, []Interface{Docket{}})
	good, bad := `{"state":"open","title":"x"}`, `{"state":"open","title":"x","extra":1}`
	if s, _, b := hdo(t, "POST", ts.URL+"/dockets", good); s != 201 || !validates(t, ops["create_docket"].InputSchema, good) {
		t.Errorf("good create: %d %s", s, b)
	}
	if s, _, _ := hdo(t, "POST", ts.URL+"/dockets", bad); s != 400 || validates(t, ops["create_docket"].InputSchema, bad) {
		t.Errorf("bad create: %d", s)
	}
	if !validates(t, ops["patch_purchase"].InputSchema, `{"cancel_reason":null}`) || validates(t, ops["patch_purchase"].InputSchema, `{"status":"lost"}`) {
		t.Error("the patch takes null and an Enum value only")
	}
	if validates(t, ops["cancel_purchase"].InputSchema, `{"note":"x"}`) || !validates(t, ops["cancel_purchase"].InputSchema, `{"cancel_reason":"late"}`) {
		t.Error("a move's body holds its Input fields only")
	}
	if validates(t, ops["reopen_purchase"].InputSchema, `{}`) || !validates(t, ops["reopen_purchase"].InputSchema, `{"status":"new"}`) {
		t.Error("a MoveAny's body has the field it ends in")
	}
	if ops["get_purchase"].InputSchema != nil || ops["pay_purchase"].InputSchema != nil || ops["list_purchases"].OutputSchema == nil {
		t.Error("a read and a move with no input take no body; a list answers a page")
	}
	if strings.Contains(string(ops["list_purchases"].OutputSchema), "$ref") || strings.Contains(string(ops["batch"].InputSchema), "#/components/") {
		t.Error("a $ref is left in a schema") // a grammar's entries are the row's own $defs (TestACoreJSONFieldCarriesItsGrammar)
	}
}

// TestTheFormIsTheFieldsOfTheHypermedia: Fields of a write is the _fields of the document, and of a move the _fields of its control.
func TestTheFormIsTheFieldsOfTheHypermedia(t *testing.T) {
	t.Parallel()
	ops := nodeOps(t, Purchase{})
	_, ts := postgresApp(t, []Interface{Purchase{}})
	_, _, b := hdo(t, "POST", ts.URL+"/purchases", `{}`)
	var o struct{ ID string }
	_ = json.Unmarshal([]byte(b), &o)
	_, _, doc := hdo(t, "GET", ts.URL+"/purchases/"+o.ID, "", "Accept", "application/vnd.z0+json")
	var d struct {
		Fields   []json.RawMessage                             `json:"_fields"`
		Controls map[string]struct{ Fields []json.RawMessage } `json:"_controls"`
	}
	if err := json.Unmarshal([]byte(doc), &d); err != nil {
		t.Fatal(err)
	}
	same := func(id string, want []json.RawMessage) {
		t.Helper()
		got := ops[id].Fields
		if len(got) != len(want) {
			t.Fatalf("%s: %d fields, the document has %d", id, len(got), len(want))
		}
		for i, f := range got {
			g, _ := json.Marshal(f)
			var a, w any
			_ = json.Unmarshal(g, &a)
			_ = json.Unmarshal(want[i], &w)
			if !reflect.DeepEqual(a, w) {
				t.Errorf("%s field %d: %s, the document has %s", id, i, g, want[i])
			}
		}
	}
	for _, id := range []string{"create_purchase", "update_purchase", "patch_purchase"} {
		same(id, d.Fields)
	}
	same("cancel_purchase", d.Controls["cancel"].Fields)
	same("reopen_purchase", d.Controls["reopen"].Fields)
	if len(ops["pay_purchase"].Fields) != 0 || len(ops["get_purchase"].Fields) != 0 {
		t.Error("an operation with no body has no form")
	}
}

// TestACommentOnAMoveOrASchemaHasBounds: an empty one, and one over 500 characters, are refused when the schemas are read.
type EmptyNote struct{ Schema }

func (EmptyNote) Fields() []Field { return []Field{String("a")} }
func (EmptyNote) Comment() string { return " " }

type LongMove struct{ Schema }

func (LongMove) Fields() []Field { return []Field{Enum("s").Values("a", "b")} }
func (LongMove) Actions() []Action {
	return []Action{Act("finish").Sets("s", "b").From("a").Comment(strings.Repeat("x", 501))}
}

func TestACommentOnAMoveOrASchemaHasBounds(t *testing.T) {
	t.Parallel()
	for _, s := range []Interface{EmptyNote{}, LongMove{}} {
		if _, err := Operations([]Interface{s}); err == nil || !strings.Contains(err.Error(), "Comment") {
			t.Errorf("%T: %v", s, err)
		}
	}
}
