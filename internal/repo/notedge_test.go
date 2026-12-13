// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package repo

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// A String field named like an edge (x_id) is either an edge (z0.To) or says so: `.NotEdge()` with a Comment that names its class (the
// key of another system, the id of a record of a varying resource, a name made for a flow). This gate reads every non-test Go file of every module
// (core, contrib, examples) and fails on a `String("x_id")` chain that has no `.NotEdge()`, so a reference is never left unchecked by
// accident (round table 97, story G5-C).

// unmarkedIDFields is "file:line: name" for each String("<x>_id") builder chain of src that does not call NotEdge.
func unmarkedIDFields(path string, src any) ([]string, error) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, path, src, 0)
	if err != nil {
		return nil, err
	}
	inner := map[*ast.CallExpr]bool{} // a call that is the receiver of another call of the chain
	ast.Inspect(f, func(n ast.Node) bool {
		if c, ok := n.(*ast.CallExpr); ok {
			if sel, ok := c.Fun.(*ast.SelectorExpr); ok {
				if recv, ok := sel.X.(*ast.CallExpr); ok {
					inner[recv] = true
				}
			}
		}
		return true
	})
	var out []string
	ast.Inspect(f, func(n ast.Node) bool {
		top, ok := n.(*ast.CallExpr)
		if !ok || inner[top] {
			return true
		}
		var methods []string
		c := top
		for { // walk down the chain to its first call
			sel, ok := c.Fun.(*ast.SelectorExpr)
			if !ok {
				break
			}
			recv, ok := sel.X.(*ast.CallExpr)
			if !ok {
				break
			}
			methods = append(methods, sel.Sel.Name)
			c = recv
		}
		if name := stringFieldName(c); strings.HasSuffix(name, "_id") && !slices.Contains(methods, "NotEdge") {
			out = append(out, fmt.Sprintf("%s:%d: String(%q) is named like an edge: make it z0.To(...) or add .NotEdge() with a Comment", filepath.ToSlash(path), fset.Position(c.Pos()).Line, name))
		}
		return true
	})
	return out, nil
}

// stringFieldName is the literal name of a call String("x") or z0.String("x"), "" for any other call.
func stringFieldName(c *ast.CallExpr) string {
	if typeName(c.Fun) != "String" || len(c.Args) != 1 {
		return ""
	}
	if sel, ok := c.Fun.(*ast.SelectorExpr); ok {
		if id, ok := sel.X.(*ast.Ident); !ok || id.Name != "z0" {
			return ""
		}
	}
	return str(c.Args[0])
}

func TestAStringNamedLikeAnEdgeIsAnEdgeOrNotEdge(t *testing.T) {
	var bad []string
	err := filepath.WalkDir("../..", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && slices.Contains([]string{"testdata", ".git", "node_modules", "dist"}, d.Name()) {
			return filepath.SkipDir
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		found, err := unmarkedIDFields(path, nil)
		bad = append(bad, found...)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range bad {
		t.Error(b)
	}
}

// The gate sees the chain whatever the order of its methods, the package that calls String and a chain cut over lines; it is no
// guess by text.
func TestTheNotEdgeGateFindsAChainWithoutNotEdge(t *testing.T) {
	src := `package x
func f() {
	_ = z0.String("a_id").MaxLen(36).Optional()
	_ = z0.String("b_id").NotEdge().Comment("x")
	_ = z0.String("c_id").
		MaxLen(36).
		Filter()
	_ = String("d_id")
	_ = z0.String("name").Optional()
	_ = other.String("e_id")
	_ = z0.String("f_id").Comment("x").MaxLen(1).NotEdge().Optional()
}`
	got, err := unmarkedIDFields("x.go", src)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"a_id", "c_id", "d_id"}
	if len(got) != len(want) {
		t.Fatalf("found %v, want the fields %v", got, want)
	}
	for i, w := range want {
		if !strings.Contains(got[i], `String("`+w+`")`) {
			t.Errorf("finding %d is %q, want the field %s", i, got[i], w)
		}
	}
}
