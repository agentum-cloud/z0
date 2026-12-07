// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Package testglobal reports a package-level variable that a test file changes and that non-test code of the package reads. A goroutine
// of the code (a driver, a runner) reads it while the next test assigns it: a data race that -race finds only on the run that is unlucky
// (the test seams flowTap, flowStopped and flowDrives were three red gates). The real fix is to take the value out of the package: it
// belongs to the app (an option, a field of what runs) or to the test (a parameter), so that no two tests share it. What the analyzer
// accepts is only the lesser one: a sync/atomic type, or a comment that names the package-level mutex that guards it ("guarded by mu"),
// stops the race but keeps the tests coupled through one package global. A variable that only the goroutine of the test reads carries
// the comment "testglobal:serial <why>".
//
// A change is an assignment (also +=, ++ and --), the address taken (&v), or either of them through a field or an index of the variable
// (v.f = x, v[k] = x). A change in an init function or in TestMain runs before any test goroutine and is not reported. A variable of
// another package that an external test package (package p_test) changes is reported too: the pass over p records the variables its
// code reads as a fact. There is no suggested fix: the type of the variable changes at every use, which only its author can do.
package testglobal

import (
	"go/ast"
	"go/build"
	"go/token"
	"go/types"
	"path/filepath"
	"regexp"
	"strings"

	"golang.org/x/tools/go/analysis"
)

// Analyzer reports a package-level variable that tests assign and non-test code reads, unless it is atomic or guarded.
var Analyzer = &analysis.Analyzer{
	Name:      "testglobal",
	Doc:       "report a package-level variable that a _test.go file assigns and non-test code of the package reads, unless it is a sync/atomic type or its comment names its mutex",
	Run:       run,
	FactTypes: []analysis.Fact{new(readByCode)},
}

// readByCode is the fact of an exported package-level variable that code of its package (not a test) reads and that is neither atomic
// nor guarded: an external test package that assigns it is racing with that code.
type readByCode struct{ At string }

func (*readByCode) AFact()           {}
func (f *readByCode) String() string { return "readByCode(" + f.At + ")" }

var (
	guardedBy = regexp.MustCompile(`guarded by (\w+)`)
	// serial marks a variable that is read only on the goroutine of the test that sets it (a command table that run reads while the test
	// waits for it): "testglobal:serial" and the reason, on the declaration. Without a reason it does not count.
	serial = regexp.MustCompile(`testglobal:serial\s+\S`)
)

func run(pass *analysis.Pass) (any, error) {
	reads, docs := scan(pass)
	// a variable of the standard library is not the tree's to change (os.Args is read by package os)
	std := len(pass.Files) > 0 && strings.HasPrefix(pass.Fset.File(pass.Files[0].Pos()).Name(), filepath.Join(build.Default.GOROOT, "src")+string(filepath.Separator))
	for v, at := range reads {
		if !std && v.Exported() && !exempt(pass, v, docs[v]) {
			pass.ExportObjectFact(v, &readByCode{At: pass.Fset.Position(at).String()})
		}
	}
	changed, hasTests := map[*types.Var]bool{}, false
	for _, f := range pass.Files {
		if !isTest(pass, f) {
			continue
		}
		hasTests = true
		for _, d := range f.Decls {
			fd, ok := d.(*ast.FuncDecl)
			if !ok || (fd.Recv == nil && (fd.Name.Name == "init" || fd.Name.Name == "TestMain")) {
				continue
			}
			ast.Inspect(fd, func(n ast.Node) bool {
				for _, w := range changes(pass, n) {
					changed[w.v] = true
					report(pass, w, reads, docs)
				}
				return true
			})
		}
	}
	// a marker is an exception: one on a variable that no test of the package changes matches nothing (an exported variable may be
	// changed by a test of another package, and a pass without test files cannot tell)
	if hasTests {
		for v, doc := range docs {
			if !v.Exported() && !changed[v] && (serial.MatchString(doc) || guardedBy.MatchString(doc)) {
				pass.Reportf(v.Pos(), "%s carries a marker (\"testglobal:serial\" or \"guarded by\") but no test of this package changes it: the marker matches nothing, delete it", v.Name())
			}
		}
	}
	return nil, nil
}

func isTest(pass *analysis.Pass, f *ast.File) bool {
	return strings.HasSuffix(pass.Fset.File(f.Pos()).Name(), "_test.go")
}

func packageLevel(o types.Object) (*types.Var, bool) {
	v, ok := o.(*types.Var)
	return v, ok && !v.IsField() && v.Pkg() != nil && v.Parent() == v.Pkg().Scope()
}

// scan returns, for each package-level variable of the package that code outside the test files reads, where it first does, and the
// comment of each variable's declaration.
func scan(pass *analysis.Pass) (reads map[*types.Var]token.Pos, docs map[*types.Var]string) {
	reads, docs = map[*types.Var]token.Pos{}, map[*types.Var]string{}
	for _, f := range pass.Files {
		for _, d := range f.Decls {
			if gd, ok := d.(*ast.GenDecl); ok && gd.Tok == token.VAR {
				for _, s := range gd.Specs {
					vs := s.(*ast.ValueSpec)
					for _, id := range vs.Names {
						if v, ok := packageLevel(pass.TypesInfo.Defs[id]); ok {
							docs[v] = gd.Doc.Text() + vs.Doc.Text() + vs.Comment.Text()
						}
					}
				}
			}
		}
		if isTest(pass, f) {
			continue
		}
		ast.Inspect(f, func(n ast.Node) bool {
			if id, ok := n.(*ast.Ident); ok {
				if v, ok := packageLevel(pass.TypesInfo.Uses[id]); ok && v.Pkg() == pass.Pkg {
					if _, seen := reads[v]; !seen {
						reads[v] = id.Pos()
					}
				}
			}
			return true
		})
	}
	return reads, docs
}

// change is a variable that a statement or an expression of a test changes, and where.
type change struct {
	v   *types.Var
	pos token.Pos
}

// changes returns the package-level variables that n itself changes (not what it contains).
func changes(pass *analysis.Pass, n ast.Node) []change {
	var targets []ast.Expr
	switch n := n.(type) {
	case *ast.AssignStmt:
		if n.Tok != token.DEFINE {
			targets = n.Lhs
		}
	case *ast.IncDecStmt:
		targets = []ast.Expr{n.X}
	case *ast.UnaryExpr:
		if n.Op == token.AND {
			targets = []ast.Expr{n.X}
		}
	}
	var out []change
	for _, e := range targets {
		if v := root(pass, e); v != nil {
			out = append(out, change{v, e.Pos()})
		}
	}
	return out
}

// root is the package-level variable that e is, or a field or an element of (not what a pointer in it points to).
func root(pass *analysis.Pass, e ast.Expr) *types.Var {
	for {
		switch x := e.(type) {
		case *ast.ParenExpr:
			e = x.X
		case *ast.IndexExpr:
			e = x.X
		case *ast.SelectorExpr:
			if v, ok := packageLevel(pass.TypesInfo.Uses[x.Sel]); ok { // pkg.V
				return v
			}
			e = x.X
		case *ast.Ident:
			v, _ := packageLevel(pass.TypesInfo.Uses[x])
			return v
		default:
			return nil
		}
	}
}

// exempt says whether the variable may be changed by a test while code reads it: a sync/atomic type, or a comment "guarded by mu" that
// names a package-level sync.Mutex or sync.RWMutex of the same package.
func exempt(pass *analysis.Pass, v *types.Var, doc string) bool {
	if named, ok := types.Unalias(v.Type()).(*types.Named); ok && named.Obj().Pkg() != nil && named.Obj().Pkg().Path() == "sync/atomic" {
		return true
	}
	if serial.MatchString(doc) {
		return true
	}
	m := guardedBy.FindStringSubmatch(doc)
	if m == nil {
		return false
	}
	mu, ok := v.Pkg().Scope().Lookup(m[1]).(*types.Var)
	if !ok {
		return false
	}
	named, ok := types.Unalias(mu.Type()).(*types.Named)
	return ok && named.Obj().Pkg() != nil && named.Obj().Pkg().Path() == "sync" && (named.Obj().Name() == "Mutex" || named.Obj().Name() == "RWMutex")
}

func report(pass *analysis.Pass, c change, reads map[*types.Var]token.Pos, docs map[*types.Var]string) {
	var readAt string
	switch {
	case c.v.Pkg() == pass.Pkg:
		at, ok := reads[c.v]
		if !ok || exempt(pass, c.v, docs[c.v]) {
			return
		}
		readAt = pass.Fset.Position(at).String()
	default:
		var fact readByCode
		if !pass.ImportObjectFact(c.v, &fact) {
			return
		}
		readAt = fact.At
	}
	pass.Reportf(c.pos, "%s is assigned by a test and read by code of its package (%s): a data race with any goroutine that reads it, and every test shares it. The value belongs to the app (an option, a field of what runs) or to the test (a parameter). A sync/atomic type or \"guarded by mu\" only stops the race and keeps the tests coupled through one package global; \"testglobal:serial <why>\" is for a variable that only the goroutine of the test reads", c.v.Name(), readAt)
}
