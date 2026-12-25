// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

// TestTheCatalogueIsWhatTheSurfacesServe: the operationIds of the OpenAPI document are the IDs of z0.Operations and the reverse (the batch
// included), the MCP server has the two tools that run any control (no tool per operation to drift), and every control of a record and of
// a collection names an operation of the catalogue.
func TestTheCatalogueIsWhatTheSurfacesServe(t *testing.T) {
	t.Parallel()
	schemas := []Interface{Purchase{}}
	ops, err := Operations(schemas)
	if err != nil {
		t.Fatal(err)
	}
	_, ts := postgresApp(t, schemas)

	var ids, names []string
	for _, o := range ops {
		ids = append(ids, o.ID)
		names = append(names, o.Name)
	}
	_, _, doc := hdo(t, "GET", ts.URL+"/openapi.json", "")
	var api struct {
		Paths map[string]map[string]json.RawMessage
	}
	if err := json.Unmarshal([]byte(doc), &api); err != nil {
		t.Fatal(err)
	}
	var got []string
	for path, byMethod := range api.Paths {
		for method, raw := range byMethod {
			var op struct {
				OperationID string `json:"operationId"`
			}
			if json.Unmarshal(raw, &op) != nil || op.OperationID == "" { // `parameters` of a path is a list, not an operation
				continue
			}
			if op.OperationID == "entry" { // GET / is the API's entry document, not an operation on a resource
				continue
			}
			got = append(got, op.OperationID)
			i := slices.IndexFunc(ops, func(o Operation) bool { return o.ID == op.OperationID })
			if i >= 0 && (ops[i].Path != path || !strings.EqualFold(ops[i].Method, method)) {
				t.Errorf("%s is %s %s in OpenAPI and %s %s in the catalogue", op.OperationID, method, path, ops[i].Method, ops[i].Path)
			}
		}
	}
	slices.Sort(got)
	slices.Sort(ids)
	if !slices.Equal(got, ids) {
		t.Errorf("OpenAPI operationIds %v, catalogue %v", got, ids)
	}

	cs := mcpSession(t, ts.URL+"/mcp")
	tools, err := cs.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var tn []string
	for _, tl := range tools.Tools {
		tn = append(tn, tl.Name)
	}
	slices.Sort(tn)
	if !slices.Equal(tn, []string{"open", "run"}) {
		t.Errorf("MCP tools %v: a tool per operation would be a second list", tn)
	}

	_, _, b := hdo(t, "POST", ts.URL+"/purchases", `{}`)
	var o struct{ ID string }
	_ = json.Unmarshal([]byte(b), &o)
	for _, url := range []string{ts.URL + "/purchases/" + o.ID, ts.URL + "/purchases"} {
		_, _, d := hdo(t, "GET", url, "", "Accept", "application/vnd.z0+json")
		var h struct {
			Controls map[string]struct{ Method, Href string } `json:"_controls"`
		}
		if err := json.Unmarshal([]byte(d), &h); err != nil || len(h.Controls) == 0 {
			t.Fatalf("%s: %v %s", url, err, d)
		}
		for name := range h.Controls {
			if name == "search" { // the control of the list is called a search
				name = "list"
			}
			if !slices.Contains(names, name) {
				t.Errorf("%s: the control %q names no operation of %v", url, name, names)
			}
		}
	}
}
