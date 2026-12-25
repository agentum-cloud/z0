// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Package parshared reports two tests that call t.Parallel and write the same package-level value under the same constant key: a
// sync.Map (Store, LoadOrStore, Swap, CompareAndSwap) or a map (m[k] = x) of the package. The two run at the same time and the second
// overwrites the first, so each reads what the other stored (two tests of one package made the same user in each other's database,
// and failed on about one run in two). The fix is a key of its own per test, or a value that belongs to the test and not to the package.
//
// Only a key that is a constant (a literal or a constant expression) is compared: a key built at run time (a name from a counter, a
// uuid) is believed to differ. Only t.Parallel() as a statement of the body of a Test function counts, and the writes are looked for
// in the whole body, closures included. A write inside a helper that the test calls is not seen.
package parshared

import (
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"strings"

	"golang.org/x/tools/go/analysis"
)

// Analyzer reports a package-level map or sync.Map that two parallel tests write under the same constant key.
var Analyzer = &analysis.Analyzer{
	Name: "parshared",
	Doc:  "report two parallel tests that write one package-level map or sync.Map under the same constant key",
	Run:  run,
}

// slot is one key of one package-level value.
type slot struct {
	v   *types.Var
	key string
}

func run(pass *analysis.Pass) (any, error) {
	first := map[slot]string{} // the test that wrote the slot first
	for _, f := range pass.Files {
		if !strings.HasSuffix(pass.Fset.File(f.Pos()).Name(), "_test.go") {
			continue
		}
		for _, d := range f.Decls {
			fd, ok := d.(*ast.FuncDecl)
			if !ok || fd.Recv != nil || !strings.HasPrefix(fd.Name.Name, "Test") || fd.Body == nil || !callsParallel(pass, fd.Body) {
				continue
			}
			ast.Inspect(fd.Body, func(n ast.Node) bool {
				s, at, ok := write(pass, n)
				if !ok {
					return true
				}
				switch prev, seen := first[s]; {
				case !seen:
					first[s] = fd.Name.Name
				case prev != fd.Name.Name:
					pass.Reportf(at, "%s and %s both call t.Parallel and write %s under the key %s: they run at the same time and read each other's value. Give each test a key of its own, or keep the value in the test", prev, fd.Name.Name, s.v.Name(), s.key)
				}
				return true
			})
		}
	}
	return nil, nil
}

// callsParallel says whether a statement of the body is a call of Parallel on a *testing.T.
func callsParallel(pass *analysis.Pass, body *ast.BlockStmt) bool {
	for _, st := range body.List {
		es, ok := st.(*ast.ExprStmt)
		if !ok {
			continue
		}
		call, ok := es.X.(*ast.CallExpr)
		if !ok {
			continue
		}
		if sel, ok := call.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "Parallel" {
			if fn, ok := pass.TypesInfo.Uses[sel.Sel].(*types.Func); ok && fn.Pkg() != nil && fn.Pkg().Path() == "testing" {
				return true
			}
		}
	}
	return false
}

// write says whether n writes a package-level map or sync.Map of this package under a constant key, and which slot.
func write(pass *analysis.Pass, n ast.Node) (slot, token.Pos, bool) {
	switch n := n.(type) {
	case *ast.CallExpr:
		sel, ok := n.Fun.(*ast.SelectorExpr)
		if !ok || len(n.Args) == 0 {
			return slot{}, 0, false
		}
		switch sel.Sel.Name {
		case "Store", "LoadOrStore", "Swap", "CompareAndSwap":
		default:
			return slot{}, 0, false
		}
		named, ok := types.Unalias(pass.TypesInfo.TypeOf(sel.X)).(*types.Named)
		if !ok || named.Obj().Pkg() == nil || named.Obj().Pkg().Path() != "sync" || named.Obj().Name() != "Map" {
			return slot{}, 0, false
		}
		return keyed(pass, sel.X, n.Args[0], n.Pos())
	case *ast.AssignStmt:
		if n.Tok == token.DEFINE {
			return slot{}, 0, false
		}
		for _, l := range n.Lhs {
			if ix, ok := l.(*ast.IndexExpr); ok {
				if _, isMap := types.Unalias(pass.TypesInfo.TypeOf(ix.X)).Underlying().(*types.Map); isMap {
					if s, at, ok := keyed(pass, ix.X, ix.Index, ix.Pos()); ok {
						return s, at, true
					}
				}
			}
		}
	}
	return slot{}, 0, false
}

// keyed is the slot of the package-level variable of this package that e names, under the key if it is a constant.
func keyed(pass *analysis.Pass, e, key ast.Expr, at token.Pos) (slot, token.Pos, bool) {
	id, ok := ast.Unparen(e).(*ast.Ident)
	if !ok {
		return slot{}, 0, false
	}
	v, ok := pass.TypesInfo.Uses[id].(*types.Var)
	if !ok || v.IsField() || v.Pkg() != pass.Pkg || v.Parent() != pass.Pkg.Scope() {
		return slot{}, 0, false
	}
	tv, ok := pass.TypesInfo.Types[key]
	if !ok || tv.Value == nil || tv.Value.Kind() == constant.Unknown {
		return slot{}, 0, false
	}
	return slot{v, tv.Value.ExactString()}, at, true
}
