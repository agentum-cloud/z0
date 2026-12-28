// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package repo

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// Contrib and examples use the public API. Only z0's own modules bring first tables. Tests of contrib can
// supply fixtures, while examples exercise the same API as an owner.
func TestContribAndExamplesUseThePublicAPIOnly(t *testing.T) {
	t.Parallel()
	const internal = "github.com/agentum-cloud/z0/internal/"
	seen := 0
	for _, dir := range []string{"contrib", "examples"} {
		err := filepath.WalkDir("../../"+dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") {
				return err
			}
			f, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
			if err != nil {
				return err
			}
			seen++
			for _, im := range f.Imports {
				p, _ := strconv.Unquote(im.Path.Value)
				if p == internal+"ownertest" && dir == "examples" && strings.HasSuffix(path, "_test.go") {
					continue
				}
				if dir == "contrib" {
					if p == internal+"platform" && slices.Contains([]string{"audit", "identity", "mail", "settings", "ui"}, strings.TrimPrefix(filepath.ToSlash(filepath.Dir(path)), "../../contrib/")) {
						continue
					}
					if p == internal+"platform/platformtest" && strings.HasSuffix(path, "_test.go") {
						continue
					}
				}
				if strings.HasPrefix(p, internal) {
					t.Errorf("%s imports %s: use the public API of z0, or move what it needs out of internal/", path, p)
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if seen == 0 {
		t.Error("no Go file under contrib/ or examples/: the test reads nothing")
	}
}

// TestNoExampleGivesARule: an example starts closed, as every application does, so that nobody learns from one to put rules into a program. No file of one gives a
// table, a flow or a record to the start, its tests neither, and no code of one writes a rule or a flow by z0.Do. Only tests read testdata/.
func TestNoExampleGivesARule(t *testing.T) {
	t.Parallel()
	for src, want := range map[string]int{
		`func f() any { return z0.WithSeed(nil) }`:                                                                   1,
		`var p = z0.Plugin{Name: "a", Rules: a}`:                                                                     1,
		`var p = z0.Plugin{Name: "a", Seed: nil}`:                                                                    1,
		`func f(tx z0.Tx) { tx.Create("decision", nil); tx.Action("flow", "x", "activate", nil) }`:                   2,
		`func f(tx z0.Tx) { tx.DeleteWhere("flow"); tx.PatchWhere("flow_version", nil) }`:                            2,
		`func f(tx z0.Tx) { tx.CreateIfAbsent("decision", nil); tx.CreateIfAbsentOn("decision_version", "x", nil) }`: 2,
		`var rules = "testdata/rules.json"`:                                                                          1,
		"//go:embed testdata/rules.json\nvar rules []byte":                                                           1,
		`func f(tx z0.Tx) { tx.Create("order", nil); tx.Get("decision", "x") }`:                                      0,
	} {
		if got := givesARule(t, "main.go", "package p\n"+src); len(got) != want {
			t.Errorf("%s: %q, want %d", src, got, want)
		}
	}
	seen, root := 0, "../../examples"
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Name() == "node_modules" {
			return filepath.SkipDir
		}
		if d.Name() == "seed" || d.Name() == "seed.json" {
			t.Errorf("%s: an example has no seed", path)
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") {
			return nil
		}
		seen++
		for _, what := range givesARule(t, path, nil) {
			t.Errorf("%s: %s", path, what)
		}
		return nil
	})
	if err != nil || seen < 50 {
		t.Errorf("%d Go files read: %v", seen, err)
	}
}

// givesARule is what the Go file does of what TestNoExampleGivesARule refuses; src is its text, and nil has it read.
func givesARule(t *testing.T, path string, src any) (found []string) {
	t.Helper()
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, path, src, parser.ParseComments)
	if err != nil {
		t.Fatal(err)
	}
	say := func(n ast.Node, what string) {
		found = append(found, "line "+strconv.Itoa(fset.Position(n.Pos()).Line)+": "+what)
	}
	literal := func(e ast.Expr) string {
		if l, ok := e.(*ast.BasicLit); ok && l.Kind == token.STRING {
			s, _ := strconv.Unquote(l.Value)
			return s
		}
		return ""
	}
	isTest := strings.HasSuffix(path, "_test.go")
	ast.Inspect(f, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.Ident:
			if n.Name == "WithSeed" {
				say(n, "WithSeed")
			}
		case *ast.KeyValueExpr:
			if key, ok := n.Key.(*ast.Ident); ok && (key.Name == "Seed" || key.Name == "Rules") {
				say(n, "a plugin with "+key.Name)
			}
		case *ast.BasicLit:
			if !isTest && strings.Contains(literal(n), "testdata/") {
				say(n, "it reads the files of its tests")
			}
		case *ast.CallExpr:
			call, ok := n.Fun.(*ast.SelectorExpr)
			if ok && len(n.Args) > 0 && slices.Contains([]string{"Create", "CreateIfAbsent", "CreateIfAbsentOn", "Update", "Patch", "PatchWhere", "Delete", "DeleteWhere", "Restore", "Action"}, call.Sel.Name) &&
				slices.Contains([]string{"decision", "decision_version", "flow", "flow_version"}, literal(n.Args[0])) {
				say(n, "code writes a "+literal(n.Args[0]))
			}
		}
		return true
	})
	for _, group := range f.Comments {
		for _, c := range group.List {
			if !isTest && strings.HasPrefix(c.Text, "//go:embed testdata") {
				say(c, "it embeds the files of its tests")
			}
		}
	}
	return found
}
