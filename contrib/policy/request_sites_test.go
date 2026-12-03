// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package policy

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// requestSites scans every Go file of the module tree (read only, no test file, and not contrib/policy itself, examples/ or testdata/) for
// the places that build a z0.Request: a composite literal of Request (also the elided ones of a []Request or a map of Request), and a
// function or a package-level variable that has a Request in its signature or body and sets the Actor, Via, Kind or Anonymous of something.
// Each is "dir/file.go:function" (Recv.Name for a method, "var name" for a package-level variable). A syntactic scan: it may name a place that
// only fills another type, and it does not miss a literal of Request.
func requestSites(t *testing.T) []string { return scanRequestSites(t, filepath.Join("..", ".."), true) }

// scanRequestSites is the scan of the tree at root (skipPolicy leaves out contrib/policy itself).
func scanRequestSites(t *testing.T, root string, skipPolicy bool) []string {
	t.Helper()
	skip := map[string]bool{".git": true, "examples": true, "testdata": true, "node_modules": true}
	var files []string
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		rel = filepath.ToSlash(rel)
		switch {
		case d.IsDir() && (skip[d.Name()] || skipPolicy && rel == "contrib/policy"):
			return filepath.SkipDir
		case !d.IsDir() && strings.HasSuffix(p, ".go") && !strings.HasSuffix(p, "_test.go"):
			files = append(files, rel)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	isRequest := func(e ast.Expr) bool {
		switch x := e.(type) {
		case *ast.Ident:
			return x.Name == "Request"
		case *ast.SelectorExpr:
			return x.Sel.Name == "Request"
		}
		return false
	}
	fset := token.NewFileSet()
	set := map[string]bool{}
	for _, f := range files {
		file, err := parser.ParseFile(fset, filepath.Join(root, f), nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		visit := func(node ast.Node, names []string) {
			literal, mentions, sets := false, false, false
			ast.Inspect(node, func(n ast.Node) bool {
				switch x := n.(type) {
				case *ast.CompositeLit:
					switch ty := x.Type.(type) {
					case *ast.ArrayType: // the inner literals are elided
						literal = literal || isRequest(ty.Elt)
					case *ast.MapType:
						literal = literal || isRequest(ty.Value)
					default:
						literal = literal || x.Type != nil && isRequest(x.Type)
					}
				case *ast.Ident:
					mentions = mentions || x.Name == "Request"
				case *ast.SelectorExpr:
					mentions = mentions || x.Sel.Name == "Request"
				case *ast.AssignStmt:
					for _, l := range x.Lhs {
						if s, ok := l.(*ast.SelectorExpr); ok && slices.Contains([]string{"Actor", "Via", "Kind", "Anonymous"}, s.Sel.Name) {
							sets = true
						}
					}
				}
				return true
			})
			if literal || mentions && sets {
				for _, name := range names {
					set[f+":"+name] = true
				}
			}
		}
		for _, d := range file.Decls {
			switch x := d.(type) {
			case *ast.FuncDecl:
				name := x.Name.Name
				if x.Recv != nil && len(x.Recv.List) == 1 {
					recv := x.Recv.List[0].Type
					if s, ok := recv.(*ast.StarExpr); ok {
						recv = s.X
					}
					if id, ok := recv.(*ast.Ident); ok {
						name = id.Name + "." + name
					}
				}
				visit(x, []string{name})
			case *ast.GenDecl:
				for _, sp := range x.Specs {
					if v, ok := sp.(*ast.ValueSpec); ok {
						var names []string
						for _, n := range v.Names {
							names = append(names, "var "+n.Name)
						}
						visit(v, names)
					}
				}
			}
		}
	}
	return slices.Sorted(func(yield func(string) bool) {
		for k := range set {
			if !yield(k) {
				return
			}
		}
	})
}

// A new or moved place that builds a z0.Request fails this test with the line to add to testdata/request_sites.txt, and a line there that the
// scan no longer finds fails it too: so the requests TestPossibleAdmitsEveryRequestZ0Sends plays are the ones z0 builds, and a new way to build
// one comes with a case (or a reason it sends none an authenticated principal's rule judges).
func TestEveryRequestBuilderHasACoveredCase(t *testing.T) {
	raw, err := os.ReadFile("testdata/request_sites.txt")
	if err != nil {
		t.Fatal(err)
	}
	listed := map[string]string{}
	for _, line := range strings.Split(string(raw), "\n") {
		if line = strings.TrimSpace(line); line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		site, reason, _ := strings.Cut(line, " #")
		listed[strings.TrimSpace(site)] = strings.TrimSpace(reason)
	}
	live := requestSites(t)
	for _, site := range live {
		reason, ok := listed[site]
		switch cases := requestSiteCases[site]; {
		case !ok:
			t.Errorf("%s builds a z0.Request and is not in testdata/request_sites.txt: add it with a case in requestSiteCases (a reason only if it sends none)", site)
		case len(cases) == 0 && reason == "":
			t.Errorf("%s is listed with neither a case nor a reason", site)
		case len(cases) > 0 && reason != "":
			t.Errorf("%s has cases and a reason: one of them is stale", site)
		default:
			for _, c := range cases {
				if !slices.Contains(doorCases, c) {
					t.Errorf("%s names the case %q, which TestPossibleAdmitsEveryRequestZ0Sends does not play", site, c)
				}
			}
		}
	}
	for site := range listed {
		if !slices.Contains(live, site) {
			t.Errorf("testdata/request_sites.txt lists %s, which builds no z0.Request now: remove or rename it", site)
		}
	}
	for site := range requestSiteCases {
		if !slices.Contains(live, site) {
			t.Errorf("requestSiteCases names %s, which builds no z0.Request now", site)
		}
	}
}

// The scan sees a builder that is not a plain function literal: a slice of elided literals, a package-level function value and a map of
// literals (the cases that a scan of function bodies and plain literals alone would pass).
func TestRequestSitesScanSeesElidedAndPackageLevelLiterals(t *testing.T) {
	dir := t.TempDir()
	src := `package z0

func many(a string) []Request { return []Request{{Actor: a}} }

var viaVar = func(a string) Request { return Request{Actor: a} }

var byName = map[string]Request{"x": {Kind: 1}}

func unrelated() []string { return []string{"a"} }
`
	if err := os.WriteFile(filepath.Join(dir, "builders.go"), []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	got := scanRequestSites(t, dir, false)
	want := []string{"builders.go:many", "builders.go:var byName", "builders.go:var viaVar"}
	if !slices.Equal(got, want) {
		t.Fatalf("the scan found %v, want %v", got, want)
	}
}
