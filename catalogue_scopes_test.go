// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	dec "github.com/agentum-cloud/z0/internal/decision"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/rest"
)

// TestCatalogueIsTheOneSourceOfScopes is the gate of G2 (Scopes.one_op_one_scope): the Scope column of the catalogue is the one list of scope
// names, and everything that names scopes reads it. The app is the core one (decisions, flows, approvals) with a move, a Digest that rotates,
// a File and an Immutable resource.
func TestCatalogueIsTheOneSourceOfScopes(t *testing.T) {
	t.Parallel()
	schemas := []Interface{Purchase{}, Rot{}, Claim{}, Chronicle{}}
	rs, err := resources(schemas)
	if err != nil {
		t.Fatal(err)
	}
	rs = dec.New(rs, nil, dec.Options{}).Hooks(rs) // with core's Reads, as Scopes and the app have them
	var union, stored []string
	for _, r := range rs {
		var column []string // the Scope column, then what the schema declares
		for _, o := range model.Catalogue(r) {
			if !slices.Contains(column, o.Scope) {
				column = append(column, o.Scope)
			}
		}
		column = append(column, r.Scopes...)
		if got := r.ScopeNames(); !slices.Equal(got, column) {
			t.Errorf("%s: ScopeNames %v, the Scope column and Scopes() %v", r.Name, got, column)
		}
		union = append(union, column...)
		if !r.Unstored {
			stored = append(stored, column...)
		}
		// a token that holds only the scope of a row passes the check of its request, and one that holds every other name of the resource
		// is refused naming it (the check of a request is made by Resource.CheckScopes, the one function every route reaches)
		for _, o := range model.Catalogue(r) {
			if o.Field != "" { // a file's upload, download and open are no request: AsOperation asks ScopeName(op, o.Name), which the column holds
				if want := r.ScopeName("", o.Name); o.Scope != want {
					t.Errorf("%s %s: the column says %q, ScopeName %q", r.Name, o.Name, o.Scope, want)
				}
				continue
			}
			req := model.Request{Resource: r.Name, Op: o.Op}
			switch {
			case o.Move != nil:
				req.Action = o.Move.Name
			case o.Read != nil:
				req.Action = o.Read.Name
			}
			if need := r.CheckScopes([]string{o.Scope}, req); len(need) != 0 {
				t.Errorf("%s %s: a token that holds %q is refused %v", r.Name, o.ID, o.Scope, need)
			}
			others := slices.DeleteFunc(slices.Clone(column), func(n string) bool { return n == o.Scope })
			if need := r.CheckScopes(others, req); !slices.Equal(need, []string{o.Scope}) {
				t.Errorf("%s %s: a token that holds every other name is refused %v, want %q", r.Name, o.ID, need, o.Scope)
			}
		}
	}
	// z0.Scopes is that union
	listed, err := Scopes(schemas)
	if err != nil || !slices.Equal(listed, union) {
		t.Errorf("z0.Scopes: %v, %v; the union of the columns is %v", listed, err, union)
	}
	sorted := func(s []string) []string { return slices.Compact(slices.Sorted(slices.Values(s))) }
	// the names that turn on the automatic check are those
	if got := dec.AppOf(rs).ScopeNames(); !slices.Equal(got, sorted(union)) {
		t.Errorf("the names that turn the check on: %v, want %v", got, sorted(union))
	}
	// the OpenAPI description of the bearer scheme lists those of the stored resources
	doc, err := rest.OpenAPI(rs, rest.WithBearer())
	if err != nil {
		t.Fatal(err)
	}
	var d struct {
		Components struct {
			SecuritySchemes struct{ Bearer struct{ Description string } }
		}
	}
	if err := json.Unmarshal(doc, &d); err != nil {
		t.Fatal(err)
	}
	_, list, _ := strings.Cut(d.Components.SecuritySchemes.Bearer.Description, "none implies another): ")
	if got := slices.Sorted(slices.Values(strings.Fields(list))); !slices.Equal(got, slices.Sorted(slices.Values(stored))) {
		t.Errorf("the OpenAPI list: %v, want %v", got, slices.Sorted(slices.Values(stored)))
	}
}
