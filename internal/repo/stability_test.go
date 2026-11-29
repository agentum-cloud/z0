// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package repo

import (
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"io/fs"
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// stability.md holds one row per surface that something outside z0 can depend on. The test fails both ways: a surface found in the
// code that has no row, and a backticked name in the first cell of a row that is not in the code. A name in plain words in that cell
// is a surface the code does not let us list (docs/stability.md says which); the test checks the tier and the pins of those too.

type goFile struct {
	path string
	test bool
	f    *ast.File
}

// goFiles parses every Go file of the module (not the examples, the testdata and the nested module).
func goFiles(t *testing.T) []goFile {
	t.Helper()
	var out []goFile
	err := filepath.WalkDir("../..", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && slices.Contains([]string{"examples", "testdata", "contrib", ".git"}, d.Name()) {
			return filepath.SkipDir
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") {
			return nil
		}
		f, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
		out = append(out, goFile{filepath.ToSlash(path), strings.HasSuffix(path, "_test.go"), f})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func str(e ast.Expr) string {
	if l, ok := e.(*ast.BasicLit); ok && l.Kind == token.STRING {
		s, _ := strconv.Unquote(l.Value)
		return s
	}
	return ""
}

func typeName(e ast.Expr) string {
	switch e := e.(type) {
	case *ast.Ident:
		return e.Name
	case *ast.SelectorExpr:
		return e.Sel.Name
	}
	return ""
}

var (
	inLiteral = regexp.MustCompile(`\bz0_[a-z][a-z_]*|\bz0\.[a-z]+|application/vnd\.z0\+json|schemas_gen\.go`)
	codeName  = regexp.MustCompile(`^[cC]ode[A-Z]`)
)

// surfaces enumerates from the code what the file must list: token -> kind.
func surfaces(t *testing.T) map[string]string {
	t.Helper()
	found := map[string]string{}
	add := func(kind string, toks ...string) {
		for _, s := range toks {
			if s != "" {
				found[s] = kind
			}
		}
	}
	for _, g := range goFiles(t) {
		in := func(suffix string) bool { return strings.HasSuffix(g.path, suffix) }
		ast.Inspect(g.f, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.BasicLit:
				if !g.test {
					for _, m := range inLiteral.FindAllString(str(n), -1) {
						if m != "z0.local" { // the host name of the in-process client, not a setting
							add("literal", m)
						}
					}
				}
			case *ast.CallExpr:
				name, arg := typeName(n.Fun), func(i int) string { return "" }
				if len(n.Args) > 0 {
					arg = func(i int) string { return str(n.Args[min(i, len(n.Args)-1)]) }
				}
				switch {
				case strings.EqualFold(name, "getenv") || strings.EqualFold(name, "lookupenv"):
					add("env", arg(0))
				case g.test:
				case name == "HandleFunc" || name == "Handle":
					add("route", arg(0))
				case name == "WithPage" && len(n.Args) > 1:
					add("route", arg(1))
				case name == "op" && in("rest/operations.go"): // op(name, id, method, path, ...): a route and a control
					m := strings.ToUpper(strings.TrimPrefix(typeName(n.Args[2]), "Method"))
					add("route", m+" /{plural}"+str(n.Args[3]))
					add("control", arg(0))
				case slices.Contains([]string{"String", "Bool"}, name) && slices.Contains([]string{"f.", "fs."}, recvOf(n.Fun)):
					if arg(0) != "" {
						add("flag", "-"+arg(0))
					}
				case slices.Contains([]string{"Set", "Get", "Add", "Values", "Del"}, name) && strings.Contains(types.ExprString(n.Fun), "eader"):
					add("header", arg(0))
				}
			case *ast.CompositeLit:
				if typeName(n.Type) == "Tool" && !g.test { // the MCP tools
					for _, e := range n.Elts {
						if kv := e.(*ast.KeyValueExpr); typeName(kv.Key) == "Name" {
							add("mcp tool", str(kv.Value))
						}
					}
				}
			case *ast.KeyValueExpr: // the query names of internal/model/list.go
				if in("model/list.go") && !g.test && typeName(n.Key) == "Name" {
					add("query", str(n.Value))
				}
			case *ast.BinaryExpr: // z0 init, z0 generate
				if in("cmd/z0/main.go") && !g.test && (n.Op == token.EQL || n.Op == token.NEQ) {
					add("command", "z0 "+str(n.Y))
				}
			case *ast.ValueSpec:
				if g.test {
					break
				}
				for i, id := range n.Names {
					if i >= len(n.Values) {
						continue
					}
					v := str(n.Values[i])
					switch {
					case codeName.MatchString(id.Name):
						add("code", v)
					case typeName(n.Type) == "Action":
						add("action", v)
					case typeName(n.Type) == "Op" && v != "eq":
						add("suffix", "_"+v)
					case id.Name == "futureOps": // reserved, not yet in use
						for _, e := range n.Values[i].(*ast.CompositeLit).Elts {
							add("suffix", str(e))
						}
					case id.Name == "commands" && in("commands.go"):
						for _, e := range n.Values[i].(*ast.CompositeLit).Elts {
							use := str(e.(*ast.CompositeLit).Elts[0])
							add("command", strings.Join(words(use), " "))
						}
					}
				}
			}
			return true
		})
	}
	delete(found, "z0 ") // the BinaryExpr rule meets the other comparisons of main.go too
	return found
}

func words(use string) []string {
	var w []string
	for _, x := range strings.Fields(strings.Trim(use, "[]")) {
		if x != strings.ToUpper(x) { // NAME is an argument
			w = append(w, x)
		}
	}
	return w
}

// recvOf is the receiver of a method call, with its dot: "f." for f.String.
func recvOf(fun ast.Expr) string { r, _, _ := strings.Cut(types.ExprString(fun), "."); return r + "." }

var (
	backticked = regexp.MustCompile("`([^`]+)`")
	testName   = regexp.MustCompile(`Test\w+`)
)

// TestStabilityIsComplete: every surface of the code has a row of docs/stability.md and every backticked surface of a row is in the
// code; a row has a tier, and a Promised or Experimental row names tests that exist ("no test, no promise").
func TestStabilityIsComplete(t *testing.T) {
	found, rowTokens, funcs := surfaces(t), map[string]bool{}, testFuncs(t)
	for _, row := range strings.Split(read(t, "docs/stability.md"), "\n") {
		cells := strings.Split(strings.Trim(row, "| "), " | ")
		if !strings.HasPrefix(row, "| ") || len(cells) != 4 || cells[0] == "Surface" || strings.HasPrefix(cells[0], "---") {
			continue
		}
		for _, m := range backticked.FindAllStringSubmatch(cells[0], -1) {
			rowTokens[m[1]] = true
		}
		pins := testName.FindAllString(cells[2], -1)
		switch tier := cells[1]; {
		case !slices.Contains([]string{"Promised", "Experimental", "Not promised"}, tier):
			t.Errorf("row %q: the tier %q is none of Promised, Experimental, Not promised", cells[0], tier)
		case (tier == "Not promised") != (cells[2] == "none") || (cells[2] != "none") != (len(pins) > 0):
			t.Errorf("row %q: a Not promised row says none, any other row names the tests that pin it (got %q)", cells[0], cells[2])
		}
		for _, p := range pins {
			if !slices.Contains(funcs, p) {
				t.Errorf("row %q: the pin %s is not a test of the module", cells[0], p)
			}
		}
	}
	for _, tok := range slices.Sorted(maps.Keys(found)) {
		if !rowTokens[tok] {
			t.Errorf("new %s `%s` has no row in docs/stability.md", found[tok], tok)
		}
	}
	for _, tok := range slices.Sorted(maps.Keys(rowTokens)) {
		if _, ok := found[tok]; !ok {
			t.Errorf("the row `%s` of docs/stability.md names no surface of the code any more (a name in plain words is not checked)", tok)
		}
	}
}

// testFuncs lists the Test functions of the module.
func testFuncs(t *testing.T) []string {
	var names []string
	for _, g := range goFiles(t) {
		for _, d := range g.f.Decls {
			if f, ok := d.(*ast.FuncDecl); ok && g.test && f.Recv == nil && strings.HasPrefix(f.Name.Name, "Test") {
				names = append(names, f.Name.Name)
			}
		}
	}
	return names
}
