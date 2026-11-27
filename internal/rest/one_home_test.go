// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package rest

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"slices"
	"strconv"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

// The cases of the switch in parseQuery are exactly the names of model.ListParams,
// so a parameter added to the handler alone (or to the table alone) fails here.
func TestParseQueryCasesAreTheListParams(t *testing.T) {
	f, err := parser.ParseFile(token.NewFileSet(), "handler_list.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	ast.Inspect(f, func(n ast.Node) bool {
		sw, ok := n.(*ast.SwitchStmt)
		if !ok {
			return true
		}
		if id, _ := sw.Tag.(*ast.Ident); id == nil || id.Name != "name" { // the switch on the parameter name
			return true
		}
		for _, c := range sw.Body.List {
			for _, e := range c.(*ast.CaseClause).List {
				s, _ := strconv.Unquote(e.(*ast.BasicLit).Value)
				got = append(got, s)
			}
		}
		return false
	})
	var want []string
	for _, p := range model.ListParams {
		want = append(want, p.Name)
	}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("parseQuery has the cases %v, model.ListParams has %v", got, want)
	}
}

// Every list parameter is in the OpenAPI document, and in the search control unless the client gets it from a link.
func TestListParamsAreInTheSpecAndTheSearchControl(t *testing.T) {
	in := func(docs []map[string]any, name string) bool {
		return slices.ContainsFunc(docs, func(d map[string]any) bool { return d["name"] == name })
	}
	var spec []map[string]any
	raw, _ := json.Marshal(listParams(ticket))
	if err := json.Unmarshal(raw, &spec); err != nil {
		t.Fatal(err)
	}
	for _, p := range model.ListParams {
		if !in(spec, p.Name) {
			t.Errorf("OpenAPI lacks the list parameter %s", p.Name)
		}
		if !p.Link && !in(searchDocs(ticket), p.Name) {
			t.Errorf("the search control lacks the list parameter %s", p.Name)
		}
	}
}

// The Enum of a filtered field is one fact: the 400 on a value outside it, the options of the
// search control and the enum of the OpenAPI parameter all come from model.Param.
func TestEnumFilterHasOneHome(t *testing.T) {
	var enum []string
	for _, p := range listParams(ticket) {
		if p["name"] == "status" {
			enum = p["schema"].(obj)["enum"].([]string)
		}
	}
	if !slices.Equal(enum, []string{"open", "closed"}) {
		t.Errorf("OpenAPI enum of the status filter = %v", enum)
	}
	for _, d := range searchDocs(ticket) {
		if d["name"] == "status" && !slices.Equal(d["options"].([]string), enum) {
			t.Errorf("search options %v differ from the enum %v", d["options"], enum)
		}
	}
	if w := do(ticketServer(t), "GET", "/tickets?status=nope", ""); w.Code != 400 {
		t.Errorf("a value outside the Enum answers %d, want 400", w.Code)
	}
}
