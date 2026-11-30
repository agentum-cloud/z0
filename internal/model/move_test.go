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

// TestEveryActionIsReservedForMoves: a move and an action are one string to a Rule and to Casbin, so a constant of type Action that
// policy.go gains must be in Actions, and so in ReservedMoves. The constants are read from the source, so a new one cannot be missed.
func TestEveryActionIsReservedForMoves(t *testing.T) {
	f, err := parser.ParseFile(token.NewFileSet(), "policy.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var found []string
	ast.Inspect(f, func(n ast.Node) bool {
		if vs, ok := n.(*ast.ValueSpec); ok {
			if id, ok := vs.Type.(*ast.Ident); ok && id.Name == "Action" {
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
		if !slices.Contains(ReservedMoves, a) {
			t.Errorf("the action %q is not in ReservedMoves: add it to Actions", a)
		}
	}
}
