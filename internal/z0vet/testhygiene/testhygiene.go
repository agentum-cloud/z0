// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Package testhygiene reports three habits of tests that cost the gate time or luck, in _test.go files:
//
//   - t.Setenv: a test that calls it cannot call t.Parallel (the testing package panics), so every such test runs alone while the rest of
//     the package could share the clock. Each use is reported with its number in the package ("3 of 12"), so the count per package is in
//     the output.
//   - time.Sleep of a constant of one second or more: a wait for a time, not for a condition, that is too short under load and a second
//     lost on an idle machine. Wait for the condition with a deadline (poll, a channel, the context of the test).
//   - a top-level test (func TestXxx(t *testing.T)) whose body has no t.Parallel() statement: go test runs every such test first, one at a
//     time, before any parallel one, so a test that waits keeps the whole package waiting. A test that shares the state of the process (the
//     slog default, the environment, a package variable other tests read) says why in its doc comment, `//testhygiene:serial <reason>`.
//
// A call whose line ends in `//testhygiene:ok <reason>`, or whose line above holds only that comment, is not reported: the code under test
// reads the environment by design (one test for a variable), and the reason says so. A marker that silences nothing is reported, and so
// is a `//testhygiene:serial` that is not in the doc comment of a test that runs alone.
//
// There is no suggested fix: replacing a Setenv means passing the value in, and replacing a Sleep means knowing the condition, which only
// the author of the test knows. bin/check runs this analyzer in the failing go vet call of z0vet().
package testhygiene

import (
	"bytes"
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"sort"
	"strings"
	"time"
	"unicode"

	"golang.org/x/tools/go/analysis"
)

// Analyzer reports t.Setenv and time.Sleep(1s or more) in test files.
var Analyzer = &analysis.Analyzer{
	Name: "testhygiene",
	Doc:  "report t.Setenv (the test cannot be parallel), time.Sleep of a second or more (a flake under load) and a top-level test with no t.Parallel and no //testhygiene:serial reason in _test.go files",
	Run:  run,
}

// longSleep is the shortest time.Sleep that is reported.
const longSleep = time.Second

func run(pass *analysis.Pass) (any, error) {
	var setenvs []token.Pos
	var sleeps []sleep
	for _, f := range pass.Files {
		if !strings.HasSuffix(pass.Fset.File(f.Pos()).Name(), "_test.go") {
			continue
		}
		marked, err := markedLines(pass, f)
		if err != nil {
			return nil, err
		}
		serialTests(pass, f)
		ast.Inspect(f, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			fn, ok := pass.TypesInfo.Uses[sel.Sel].(*types.Func)
			if !ok || fn.Pkg() == nil {
				return true
			}
			line := pass.Fset.Position(call.Pos()).Line
			m := marked[line]
			if m == nil && marked[line-1] != nil && marked[line-1].own {
				m = marked[line-1]
			}
			switch {
			case fn.Pkg().Path() == "testing" && fn.Name() == "Setenv":
				if m != nil {
					m.used = true
				} else {
					setenvs = append(setenvs, call.Pos())
				}
			case fn.Pkg().Path() == "time" && fn.Name() == "Sleep" && len(call.Args) == 1:
				if tv := pass.TypesInfo.Types[call.Args[0]]; tv.Value != nil && tv.Value.Kind() == constant.Int {
					if ns, ok := constant.Int64Val(tv.Value); ok && time.Duration(ns) >= longSleep {
						if m != nil {
							m.used = true
						} else {
							sleeps = append(sleeps, sleep{call.Pos(), time.Duration(ns)})
						}
					}
				}
			}
			return true
		})
		for _, m := range marked {
			if !m.used {
				pass.Reportf(m.pos, "unused //testhygiene:ok: no t.Setenv or time.Sleep of a second or more on this line (or the next, for a marker alone on its line); remove the marker")
			}
		}
	}
	sort.Slice(setenvs, func(i, j int) bool { return setenvs[i] < setenvs[j] })
	for i, pos := range setenvs {
		pass.Reportf(pos, "t.Setenv (%d of %d in this package): the test cannot call t.Parallel and runs alone; pass the value in (an option, a parameter) when the code under test can take it", i+1, len(setenvs))
	}
	for _, s := range sleeps {
		pass.Reportf(s.pos, "time.Sleep(%v) in a test waits for a time, not for a condition: a flake under load and %v lost when idle; wait for the condition with a deadline", s.d, s.d)
	}
	return nil, nil
}

// marker is the comment that keeps a call out of the report: the code under test reads the environment (or waits for a wall-clock time) by
// design, and the reason follows. A marker after code covers the call on its own line; a marker alone on its line covers the next line too.
// A marker with no reason does not count.
const marker = "//testhygiene:ok "

// mark is one marker: own is true when nothing but blanks comes before it on its line.
type mark struct {
	pos  token.Pos
	own  bool
	used bool // a t.Setenv or a long time.Sleep it silenced
}

// markedLines is the markers of f with a reason, by line.
func markedLines(pass *analysis.Pass, f *ast.File) (map[int]*mark, error) {
	lines := map[int]*mark{}
	for _, g := range f.Comments {
		for _, c := range g.List {
			if rest, ok := strings.CutPrefix(c.Text, marker); !ok || strings.TrimSpace(rest) == "" {
				continue
			}
			file := pass.Fset.File(c.Pos())
			src, err := pass.ReadFile(file.Name())
			if err != nil {
				return nil, err
			}
			line := file.Line(c.Pos())
			before := src[file.Offset(file.LineStart(line)):file.Offset(c.Pos())]
			lines[line] = &mark{pos: c.Pos(), own: len(bytes.TrimSpace(before)) == 0}
		}
	}
	return lines, nil
}

type sleep struct {
	pos token.Pos
	d   time.Duration
}

// serialMarker says why a top-level test runs alone; it stands in the test's doc comment, and a marker with no reason does not count.
const serialMarker = "//testhygiene:serial"

// serialTests reports each top-level test of f that has no t.Parallel() statement in its body and no serialMarker with a reason in its doc
// comment, and each serialMarker with a reason that is not in the doc comment of such a test.
func serialTests(pass *analysis.Pass, f *ast.File) {
	used := map[*ast.Comment]bool{}
	for _, d := range f.Decls {
		fd, ok := d.(*ast.FuncDecl)
		if !ok || fd.Body == nil || !isTest(pass, fd) {
			continue
		}
		var reasoned *ast.Comment
		if fd.Doc != nil {
			for _, c := range fd.Doc.List {
				if rest, ok := strings.CutPrefix(c.Text, serialMarker+" "); ok && strings.TrimSpace(rest) != "" {
					reasoned = c
				}
			}
		}
		switch parallel := callsParallel(pass, fd); {
		case !parallel && reasoned == nil:
			pass.Reportf(fd.Name.Pos(), "%s runs alone, before every parallel test of the package: call t.Parallel() at its start, or say why it cannot with %s <reason> in its doc comment", fd.Name.Name, serialMarker)
		case !parallel:
			used[reasoned] = true
		}
	}
	for _, g := range f.Comments {
		for _, c := range g.List {
			if rest, ok := strings.CutPrefix(c.Text, serialMarker+" "); ok && strings.TrimSpace(rest) != "" && !used[c] {
				pass.Reportf(c.Pos(), "unused %s: it counts only with a reason, in the doc comment of a top-level test that does not call t.Parallel; remove it", serialMarker)
			}
		}
	}
}

// isTest says fd is a test go test runs: TestXxx (Xxx not lower case), no receiver, one parameter of type *testing.T.
func isTest(pass *analysis.Pass, fd *ast.FuncDecl) bool {
	rest, ok := strings.CutPrefix(fd.Name.Name, "Test")
	if !ok || fd.Recv != nil || rest != "" && unicode.IsLower([]rune(rest)[0]) {
		return false
	}
	fn, ok := pass.TypesInfo.Defs[fd.Name].(*types.Func)
	if !ok {
		return false
	}
	params := fn.Signature().Params()
	if params.Len() != 1 {
		return false
	}
	p, ok := params.At(0).Type().(*types.Pointer)
	if !ok {
		return false
	}
	n, ok := p.Elem().(*types.Named)
	return ok && n.Obj().Pkg() != nil && n.Obj().Pkg().Path() == "testing" && n.Obj().Name() == "T"
}

// callsParallel says a statement of fd's body (not of a closure in it) calls Parallel of its *testing.T.
func callsParallel(pass *analysis.Pass, fd *ast.FuncDecl) bool {
	for _, st := range fd.Body.List {
		es, ok := st.(*ast.ExprStmt)
		if !ok {
			continue
		}
		call, ok := es.X.(*ast.CallExpr)
		if !ok {
			continue
		}
		if sel, ok := call.Fun.(*ast.SelectorExpr); ok {
			if fn, ok := pass.TypesInfo.Uses[sel.Sel].(*types.Func); ok && fn.Pkg() != nil && fn.Pkg().Path() == "testing" && fn.Name() == "Parallel" {
				return true
			}
		}
	}
	return false
}
