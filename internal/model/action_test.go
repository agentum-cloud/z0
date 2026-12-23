// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"go/ast"
	"go/parser"
	"go/token"
	"slices"
	"testing"
)

// TestEveryOpIsReservedForMoves: a move and an action are one string to a Rule, so a constant of type Op that
// policy.go gains must be in Ops, and so in ReservedActions. The constants are read from the source, so a new one cannot be missed.
func TestEveryOpIsReservedForMoves(t *testing.T) {
	t.Parallel()
	f, err := parser.ParseFile(token.NewFileSet(), "policy.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var found []string
	ast.Inspect(f, func(n ast.Node) bool {
		if vs, ok := n.(*ast.ValueSpec); ok {
			if id, ok := vs.Type.(*ast.Ident); ok && id.Name == "Op" {
				for _, v := range vs.Values {
					found = append(found, v.(*ast.BasicLit).Value[1:len(v.(*ast.BasicLit).Value)-1])
				}
			}
		}
		return true
	})
	if len(found) < 7 {
		t.Fatalf("found only the actions %v", found)
	}
	for _, a := range found {
		if !slices.Contains(ReservedActions, a) {
			t.Errorf("the action %q is not in ReservedActions: add it to Ops", a)
		}
	}
}

// Edits leave out the move's field and Input and a HookSet field, whatever changed, and whatever the provenance says of them, and a
// field the write keeps.
func TestEditsLeaveOutTheMovesOwnAndAHookSetField(t *testing.T) {
	t.Parallel()
	r := Resource{Name: "doc", Fields: []Field{
		{Name: "status", Type: String, Enum: []string{"open", "shut"}, Default: "open"},
		{Name: "qty", Type: String}, {Name: "hs", Type: String, HookSet: true}, {Name: "note", Type: String}, {Name: "tag", Type: String},
	}}
	m := Action{Name: "shut", Field: "status", To: "shut", From: []string{"open"}, Input: []string{"qty"}}
	old := map[string]any{"status": "open", "qty": "1", "hs": "a", "note": "x", "tag": "t"}
	rec := map[string]any{"status": "shut", "qty": "2", "hs": "b", "note": "y", "tag": "t"}
	for _, named := range []map[string]bool{nil, {"status": true, "qty": true, "hs": true}} {
		if got := r.Edits(m, old, rec, named); !slices.Equal(got, []string{"note"}) {
			t.Errorf("named %v: %v, want note alone", named, got)
		}
	}
}
