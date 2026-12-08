// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/rest"
	"github.com/google/jsonschema-go/jsonschema"
)

// bodyChecker returns a func that says whether a JSON body satisfies the component of the OpenAPI document.
func bodyChecker(t *testing.T, doc []byte) func(component, body string) error {
	t.Helper()
	var d struct {
		Components struct{ Schemas map[string]json.RawMessage }
	}
	if err := json.Unmarshal(doc, &d); err != nil {
		t.Fatalf("%v: %s", err, doc)
	}
	return func(component, body string) error {
		raw, ok := d.Components.Schemas[component]
		if !ok {
			t.Fatalf("no schema %s", component)
		}
		var s jsonschema.Schema
		if err := json.Unmarshal(raw, &s); err != nil {
			t.Fatalf("%s: %v", component, err)
		}
		rs, err := s.Resolve(nil)
		if err != nil {
			t.Fatalf("%s: %v", component, err)
		}
		var v map[string]any
		if err := json.Unmarshal([]byte(body), &v); err != nil {
			t.Fatalf("%s: %v", body, err)
		}
		return rs.Validate(v)
	}
}

// A body is valid against its schema exactly when the server takes it: a field with a Default is filled by the server, so a create and a
// replace that leave it out are valid, and a field with none that a body leaves out is still invalid.
func TestTheBodySchemasRequireWhatTheServerRequires(t *testing.T) {
	f := maskApp(t, personCreates, `{"key":"person-writes","when":{"all":[{"field":"$request.kind","eq":"person"}]},"then":{"effect":"allow"}}`)
	w := f.do("GET", "/openapi.json", bearerOf("person")...)
	if w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	valid := bodyChecker(t, w.Body.Bytes())
	if c := f.send(t, "/notices", `{"title":"no-note"}`, bearerOf("person")...); c.Code != 201 { // the server fills the note
		t.Fatalf("a create without the Default field: %d %s", c.Code, c.Body)
	}
	if err := valid("notice_create", `{"title":"no-note"}`); err != nil {
		t.Errorf("the create body the server takes is invalid: %v", err)
	}
	id := f.newNotice(t, "closed")
	req := httptest.NewRequest("PUT", "/notices/"+id, strings.NewReader(`{"title":"x"}`))
	req.Host = "localhost"
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("If-Match", `"1"`)
	req.Header.Set("Authorization", "Bearer person")
	u := httptest.NewRecorder()
	f.app.ServeHTTP(u, req)
	if u.Code != 200 {
		t.Fatalf("a replace without the Default field: %d %s", u.Code, u.Body)
	}
	if err := valid("notice_replace", `{"title":"x"}`); err != nil {
		t.Errorf("the replace body the server takes is invalid: %v", err)
	}
	for _, c := range []string{"notice_create", "notice_replace"} {
		if err := valid(c, `{"note":"n"}`); err == nil { // the title has no Default
			t.Errorf("%s accepts a body with no title", c)
		}
	}
	if c := f.send(t, "/notices", `{"note":"n"}`, bearerOf("person")...); c.Code != 400 {
		t.Errorf("a create with no title: %d %s", c.Code, c.Body)
	}
}

// A Generated field is given by the database and a body that names it with another value is a 400, so a typed client must be able to
// create and replace without it: neither body schema requires it, and both list it readOnly (as the system fields are).
func TestTheBodySchemasDoNotRequireAGeneratedField(t *testing.T) {
	for _, pg := range []bool{false, true} {
		t.Run(map[bool]string{false: "memory", true: "postgres"}[pg], func(t *testing.T) {
			url := saleServer(t, pg)
			c, _, doc := saleCall(t, "GET", url+"/openapi.json", "", "")
			if c != 200 {
				t.Fatalf("%d %s", c, doc)
			}
			valid := bodyChecker(t, []byte(doc))
			body := `{"customer":"Ann","qty":3}`
			c, etag, b := saleCall(t, "POST", url+"/sales", "", body)
			if c != 201 {
				t.Fatalf("a create that names no Generated field: %d %s", c, b)
			}
			if c, _, b := saleCall(t, "PUT", url+"/sales/"+idOf(t, b), etag, body); c != 200 {
				t.Fatalf("a replace that names no Generated field: %d %s", c, b)
			}
			for _, s := range []string{"sale_create", "sale_replace"} {
				if err := valid(s, body); err != nil {
					t.Errorf("%s refuses the body the server takes: %v", s, err)
				}
				if err := valid(s, `{"customer":"Ann"}`); err == nil {
					t.Errorf("%s accepts a body with no qty", s)
				}
			}
			var d struct {
				Components struct {
					Schemas map[string]struct {
						Properties map[string]map[string]any
					}
				}
			}
			if err := json.Unmarshal([]byte(doc), &d); err != nil {
				t.Fatal(err)
			}
			for _, s := range []string{"sale_create", "sale_replace"} {
				for _, f := range []string{"number", "total", "region"} {
					if d.Components.Schemas[s].Properties[f]["readOnly"] != true {
						t.Errorf("%s.%s: %v, want a readOnly property", s, f, d.Components.Schemas[s].Properties[f])
					}
				}
			}
		})
	}
}

// The server fills the partition column of a create and keeps it on a replace, so the OpenAPI body schemas, the form of the hypermedia
// documents and the input of an MCP tool (all from rest.Nodes) leave it out of what a body requires, and still require the rest.
func TestTheBodySchemasDoNotRequireThePartitionColumn(t *testing.T) {
	schemas := ptApp()
	a, err := New(schemas, append(allowAllSeed(schemas), ptStrict(), InMemory())...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	c, doc := asUser(a, "", "GET", "/openapi.json", "")
	if c != 200 {
		t.Fatalf("%d %s", c, doc)
	}
	valid := bodyChecker(t, []byte(doc))
	const bill = "7d2a8f3e-5b1c-4a6d-9e0f-1a2b3c4d5e6f"
	for _, s := range []string{"pt_bill_create", "pt_bill_replace"} {
		if err := valid(s, `{"total":1,"number":"n"}`); err != nil {
			t.Errorf("%s refuses a body with no partition: %v", s, err)
		}
		if err := valid(s, `{"number":"n"}`); err == nil {
			t.Errorf("%s accepts a body with no total", s)
		}
	}
	for _, s := range []string{"pt_bill_line_create", "pt_bill_line_replace"} {
		if err := valid(s, `{"qty":1,"bill_id":"`+bill+`"}`); err != nil {
			t.Errorf("%s refuses a body with no partition: %v", s, err)
		}
		if err := valid(s, `{"qty":1}`); err == nil {
			t.Errorf("%s accepts a body with no bill", s)
		}
	}
	rs, err := ptAssembled(t, schemas, ptStrict())
	if err != nil {
		t.Fatal(err)
	}
	nodes, err := rest.Nodes(rs)
	if err != nil {
		t.Fatal(err)
	}
	seen := 0
	for id, n := range nodes {
		var in struct {
			Properties map[string]json.RawMessage
			Required   []string
		}
		if len(n.Input) == 0 || json.Unmarshal(n.Input, &in) != nil || in.Properties["firm_id"] == nil || strings.HasSuffix(id, "pt_seat") { // the entitlement's firm_id is the root edge it exists for: required
			continue
		}
		seen++
		if slices.Contains(in.Required, "firm_id") {
			t.Errorf("the input of %s requires the partition column: %v", id, in.Required)
		}
		for _, d := range n.Fields {
			if d["name"] == "firm_id" && d["required"] != nil {
				t.Errorf("the form of %s requires the partition column", id)
			}
		}
	}
	if seen < 2 {
		t.Errorf("only %d operation inputs carry the partition column", seen)
	}
}

// Sealer has a Secret the Hook gives on a create, as the keys of contrib/identity have.
type Sealer struct{ Schema }

func (Sealer) Fields() []Field {
	return []Field{String("name"), String("sealed").Secret().HookSet()}
}
func (Sealer) Hook() Hook {
	return func(_ context.Context, req Request, rec map[string]any) error {
		if req.Op == OpCreate {
			rec["sealed"] = "S-1"
		}
		return nil
	}
}

// A HookSet field is given by the module: a create that names it is refused and a replace that leaves it out keeps it, so no body schema
// requires it, a Secret one included (a create without it is 201).
func TestTheBodySchemasDoNotRequireAHookSetField(t *testing.T) {
	a, err := New([]Interface{Stamped{}, Sealer{}}, append(allowAllSeed([]Interface{Stamped{}, Sealer{}}), InMemory())...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	c, doc := asUser(a, "", "GET", "/openapi.json", "")
	if c != 200 {
		t.Fatalf("%d %s", c, doc)
	}
	valid := bodyChecker(t, []byte(doc))
	for _, s := range []string{"stamped_create", "stamped_replace", "sealer_create", "sealer_replace"} {
		if err := valid(s, `{"name":"x"}`); err != nil {
			t.Errorf("%s refuses the body the server takes: %v", s, err)
		}
		if err := valid(s, `{}`); err == nil {
			t.Errorf("%s accepts a body with no name", s)
		}
	}
	if c, b := asUser(a, "", "POST", "/sealers", `{"name":"x"}`); c != 201 {
		t.Errorf("a create that names no Secret the Hook gives: %d %s, want 201", c, b)
	}
}
