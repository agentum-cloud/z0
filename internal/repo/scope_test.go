// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package repo

import (
	"go/ast"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// txReads lists where, in the Go files of the directory dir (tests left out), a method Get or List of model.Tx is used. The
// receiver is resolved by type (the source importer), so http.Client.Get is not one; a package that does not type-check still
// answers for what resolves.
func txReads(t *testing.T, dir string) []string {
	t.Helper()
	fset := token.NewFileSet()
	var files []*ast.File
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if n := e.Name(); strings.HasSuffix(n, ".go") && !strings.HasSuffix(n, "_test.go") {
			f, err := parser.ParseFile(fset, filepath.Join(dir, n), nil, 0)
			if err != nil {
				t.Fatal(err)
			}
			files = append(files, f)
		}
	}
	info := &types.Info{Selections: map[*ast.SelectorExpr]*types.Selection{}}
	conf := types.Config{Importer: importer.ForCompiler(fset, "source", nil), Error: func(error) {}}
	_, _ = conf.Check(files[0].Name.Name, fset, files, info)
	var found []string
	for sel, s := range info.Selections {
		n, _ := types.Unalias(s.Recv()).(*types.Named)
		if m := s.Obj(); (m.Name() == "Get" || m.Name() == "List") && n != nil && n.Obj().Name() == "Tx" && n.Obj().Pkg().Path() == rootModule+"/internal/model" {
			found = append(found, fset.Position(sel.Sel.Pos()).String()+": "+m.Name())
		}
	}
	return found
}

// TestHandlersDoNotReadWithoutTheScope: internal/rest, internal/mcp and internal/explorer reach records through the engine, where
// the scope of the policy is applied; a call of Get or List of model.Tx there would skip it.
func TestHandlersDoNotReadWithoutTheScope(t *testing.T) {
	for _, pkg := range []string{"rest", "mcp", "explorer"} {
		dir, err := filepath.Abs("../" + pkg)
		if err != nil {
			t.Fatal(err)
		}
		if found := txReads(t, dir); len(found) > 0 {
			t.Errorf("internal/%s reads a record without the scope of the policy (go through internal/engine):\n%s", pkg, strings.Join(found, "\n"))
		}
	}
}
