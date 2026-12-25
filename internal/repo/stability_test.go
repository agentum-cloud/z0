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
	"sync"
	"testing"
)

// stability.md holds one row per surface that something outside z0 can depend on. The test fails both ways: a surface found in the
// code that has no row, and a backticked name in the first cell of a row that is not in the code. A name in plain words in that cell
// is a surface the code does not let us list (docs/stability.md says which); the test checks the tier and the pins of those too.

type goFile struct {
	path string
	test bool
	fset *token.FileSet
	f    *ast.File
}

// goFiles parses, once, every Go file of the module (not the examples, the testdata and the nested module).
var goFiles = sync.OnceValues(func() ([]goFile, error) {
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
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, path, nil, 0)
		// internal/testdb and pgtest are test support: their literals (the name of a scratch database) are not surfaces
		slash := filepath.ToSlash(path)
		out = append(out, goFile{slash, strings.HasSuffix(path, "_test.go") || strings.Contains(slash, "internal/testdb/") || strings.HasPrefix(slash, "../../pgtest/"), fset, f})
		return err
	})
	return out, err
})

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

// files is goFiles, or the end of the test.
func files(t *testing.T) []goFile {
	t.Helper()
	fs, err := goFiles()
	if err != nil {
		t.Fatal(err)
	}
	return fs
}

var (
	headerCall = regexp.MustCompile(`Header(\(\))?\.(Set|Get|Add|Values|Del)$`)
	inLiteral  = regexp.MustCompile(`\bz0_[a-z][a-z_]*|\bz0\.[a-z]+|application/vnd\.z0\+json|schemas_gen\.go|atlas\.sum`)
	codeName   = regexp.MustCompile(`^[cC]ode[A-Z]`)
)

// surfaces enumerates from the code what the file must list: token -> kind. What it cannot see is a name built at run time, passed
// through a variable or declared in another package; an environment variable read by such a name is an error.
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
	for _, g := range files(t) {
		in := func(suffix string) bool { return strings.HasSuffix(g.path, suffix) }
		consts := map[string]string{} // the string constants of the file: a route may be written by one
		for _, d := range g.f.Decls {
			if gd, ok := d.(*ast.GenDecl); ok && gd.Tok == token.CONST {
				for _, sp := range gd.Specs {
					if vs := sp.(*ast.ValueSpec); len(vs.Names) == 1 && len(vs.Values) == 1 {
						consts[vs.Names[0].Name] = str(vs.Values[0])
					}
				}
			}
		}
		held := map[string]bool{} // the variables that hold a Header() of the file: h := w.Header()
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
			case *ast.AssignStmt:
				if c, ok := n.Rhs[0].(*ast.CallExpr); ok && strings.HasSuffix(types.ExprString(c.Fun), "Header") {
					held[types.ExprString(n.Lhs[0])] = true
				}
			case *ast.CallExpr:
				name, arg := typeName(n.Fun), func(i int) string { return "" }
				if len(n.Args) > 0 {
					arg = func(i int) string { return str(n.Args[min(i, len(n.Args)-1)]) }
				}
				switch call := types.ExprString(n.Fun); {
				case strings.EqualFold(name, "getenv") || strings.EqualFold(name, "lookupenv"):
					if arg(0) == "" && !g.test {
						t.Errorf("%s reads an environment variable by a name that is not a literal: docs/stability.md cannot list it", g.path)
					}
					add("env", arg(0))
				case g.test:
				case name == "HandleFunc" || name == "Handle":
					if id, ok := n.Args[0].(*ast.Ident); ok {
						add("route", consts[id.Name])
					} else {
						add("route", arg(0))
					}
				case name == "WithPage" && len(n.Args) > 1:
					add("route", arg(1))
				case name == "op" && in("model/catalogue.go"): // op(name, id, method, path, ...): a route and a control
					add("route", arg(2)+" /{plural}"+str(n.Args[3]))
					add("control", arg(0))
				case (name == "String" || name == "Bool") && (strings.HasPrefix(call, "f.") || strings.HasPrefix(call, "fs.")):
					if arg(0) != "" {
						add("flag", "-"+arg(0))
					}
				case name == "Var" && (strings.HasPrefix(call, "f.") || strings.HasPrefix(call, "fs.")) && len(n.Args) > 1: // a flag of a type of its own
					add("flag", "-"+arg(1))
				case headerCall.MatchString(call) || held[strings.TrimSuffix(call, "."+name)] && slices.Contains([]string{"Set", "Get", "Add", "Values", "Del"}, name):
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
				if v := str(n.Y); in("cmd/z0/main.go") && !g.test && v != "" && (n.Op == token.EQL || n.Op == token.NEQ) {
					add("command", "z0 "+v)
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
					case typeName(n.Type) == "Op":
						add("action", v)
					case typeName(n.Type) == "Cmp" && v != "eq":
						add("suffix", "_"+v)
					case id.Name == "opSuffixes": // the suffixes a filtered field may not end in
						for _, e := range n.Values[i].(*ast.CompositeLit).Elts {
							add("suffix", str(e))
						}
					case id.Name == "commands" && in("cli.go"):
						for _, e := range n.Values[i].(*ast.CompositeLit).Elts {
							var cmd []string // "migrate diff NAME" is migrate diff: NAME is an argument
							for _, w := range strings.Fields(strings.Trim(str(e.(*ast.CompositeLit).Elts[0]), "[]")) {
								if w != strings.ToUpper(w) {
									cmd = append(cmd, w)
								}
							}
							add("command", strings.Join(cmd, " "))
						}
					}
				}
			}
			return true
		})
	}
	return found
}

var (
	backticked = regexp.MustCompile("`([^`]+)`")
	testName   = regexp.MustCompile(`Test\w+`)
)

// TestStabilityIsComplete: every surface of the code has a row of docs/stability.md and every backticked surface of a row is in the
// code; a row has a tier and four cells, and a Promised or Experimental row names tests that exist ("no test, no promise").
func TestStabilityIsComplete(t *testing.T) {
	t.Parallel()
	found, rowTokens := surfaces(t), map[string]bool{}
	funcs := map[string]bool{}
	for _, g := range files(t) {
		for _, d := range g.f.Decls {
			if f, ok := d.(*ast.FuncDecl); ok && g.test && f.Recv == nil && strings.HasPrefix(f.Name.Name, "Test") {
				funcs[f.Name.Name] = true
			}
		}
	}
	for i, row := range strings.Split(read(t, "docs/stability.md"), "\n") {
		if !strings.HasPrefix(row, "| ") {
			continue
		}
		cells := strings.Split(strings.Trim(row, "| "), " | ")
		if cells[0] == "Surface" {
			continue
		}
		if len(cells) != 4 {
			t.Errorf("docs/stability.md:%d has %d cells, not 4 (a | in a note?): %.60s", i+1, len(cells), row)
			continue
		}
		for _, m := range backticked.FindAllStringSubmatch(cells[0], -1) {
			rowTokens[m[1]] = true
		}
		pins := testName.FindAllString(cells[2], -1)
		switch tier, pinned := cells[1], strings.Join(pins, ", ") == cells[2] && len(pins) > 0; {
		case !slices.Contains([]string{"Promised", "Experimental", "Not promised"}, tier):
			t.Errorf("row %q: the tier %q is none of Promised, Experimental, Not promised", cells[0], tier)
		case tier == "Not promised" && cells[2] != "none", tier != "Not promised" && !pinned:
			t.Errorf("row %q: a Not promised row says none, any other row names the tests that pin it, separated by commas (got %q)", cells[0], cells[2])
		}
		for _, p := range pins {
			if !funcs[p] {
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
