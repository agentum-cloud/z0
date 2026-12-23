// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package repo

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// An error, a comment and a document name an option (WithAuth, WithoutMCP) that the reader can use: the option of a module became a field of
// z0.Plugin once, and the errors of the start went on naming the function that was gone. The names are read from the declarations, never listed.
//
// The known ceiling: a name with a word before its dot that is no package of the repository (context.WithTimeout, r.WithContext) is not checked,
// and a name that a string is put together from is not seen.

var (
	withName = regexp.MustCompile(`(?:\b(\w+)\.)?\b(With(?:out)?[A-Z]\w*)`)
	withFunc = regexp.MustCompile(`(?m)^func (With\w+)\(`)
)

// withNameStays are the names that are not there and stay, "file name" and the reason. One that no text needs fails.
var withNameStays = map[string]string{
	"internal/z0vet/shape/shape.go WithAt": "a key of the table of the analyzer, a file and its function: internal/model/system.go declares it",
}

// withNames are the functions named With... that the repository declares outside its tests.
type withNames struct {
	z0      map[string]bool            // exported by package z0: the golden of its API
	byDir   map[string]map[string]bool // by the directory of the package
	byName  map[string]map[string]bool // by the name of the package: what a name with a dot is looked up in
	contrib map[string]map[string]bool // exported by the packages of a module of contrib/, by the directory of the module
}

// contribOf is the module of contrib/ that holds the file rel, "" for none.
func contribOf(rel string) string {
	if p := strings.Split(rel, "/"); p[0] == "contrib" && len(p) > 2 {
		return "contrib/" + p[1]
	}
	return ""
}

// goneNames are the names of text, with their package when it says one, that a reader of it cannot find; at is the offset of each. own says
// whether text may name a function with no dot.
func (w withNames) goneNames(text string, own func(name string) bool) (names []string, at []int) {
	for _, m := range withName.FindAllStringSubmatchIndex(text, -1) {
		name := text[m[4]:m[5]]
		ok := w.z0[name] || own(name)
		if m[2] >= 0 {
			pkg, ours := w.byName[text[m[2]:m[3]]]
			ok = !ours || pkg[name]
		}
		if !ok {
			names, at = append(names, text[m[0]:m[1]]), append(at, m[0])
		}
	}
	return names, at
}

// TestEveryWithNameIsThere: a With... in a string or a comment of the Go code of the repository, its tests aside, is an exported function of
// package z0 or, in a module of contrib/, of that module; a comment may also name a function of its own package. In docs/*.md it is one of z0 or
// of a module of contrib/. A name with a package before it (rest.WithDocs) is a function of that package.
func TestEveryWithNameIsThere(t *testing.T) {
	t.Parallel()
	type file struct {
		rel string
		f   *ast.File
	}
	fset := token.NewFileSet()
	w := withNames{map[string]bool{}, map[string]map[string]bool{}, map[string]map[string]bool{}, map[string]map[string]bool{}}
	add := func(in map[string]map[string]bool, key, name string) {
		if in[key] == nil {
			in[key] = map[string]bool{}
		}
		if name != "" {
			in[key][name] = true
		}
	}
	for _, m := range withFunc.FindAllStringSubmatch(read(t, "internal/repo/testdata/api.txt"), -1) {
		w.z0[m[1]] = true
		add(w.byName, "z0", m[1])
	}
	var goFiles []file
	if err := filepath.WalkDir("../..", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if n := d.Name(); d.IsDir() && path != "../.." && (n == "testdata" || n == "node_modules" || strings.HasPrefix(n, ".")) {
			return filepath.SkipDir
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		f, err := parser.ParseFile(fset, path, nil, parser.ParseComments)
		if err != nil {
			return err
		}
		rel := strings.TrimPrefix(filepath.ToSlash(path), "../../")
		goFiles = append(goFiles, file{rel, f})
		if filepath.Dir(rel) == "." {
			return nil // z0's own are the golden's
		}
		add(w.byName, f.Name.Name, "")
		for _, decl := range f.Decls {
			if fn, ok := decl.(*ast.FuncDecl); ok && fn.Recv == nil && strings.HasPrefix(fn.Name.Name, "With") {
				add(w.byDir, filepath.Dir(rel), fn.Name.Name)
				add(w.byName, f.Name.Name, fn.Name.Name)
				if m := contribOf(rel); m != "" {
					add(w.contrib, m, fn.Name.Name)
				}
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if len(w.z0) == 0 || len(w.contrib) == 0 || len(goFiles) == 0 {
		t.Fatalf("%d functions With... of z0, %d modules of contrib and %d files: the test reads nothing", len(w.z0), len(w.contrib), len(goFiles))
	}
	used := map[string]bool{}
	report := func(rel string, line int, kind, name string) {
		if key := rel + " " + name; withNameStays[key] != "" {
			used[key] = true
			return
		}
		t.Errorf("%s:%d: a %s names %s, which is not there: name what the reader can use (an option of a module is a field of z0.Plugin)", rel, line, kind, name)
	}
	for _, g := range goFiles {
		exported := func(name string) bool { return w.contrib[contribOf(g.rel)][name] }
		ast.Inspect(g.f, func(n ast.Node) bool {
			lit, ok := n.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}
			text, err := strconv.Unquote(lit.Value)
			if err != nil {
				t.Fatal(err)
			}
			names, _ := w.goneNames(text, exported)
			for _, name := range names {
				report(g.rel, fset.Position(lit.Pos()).Line, "string", name)
			}
			return true
		})
		for _, grp := range g.f.Comments {
			for _, c := range grp.List {
				names, at := w.goneNames(c.Text, func(name string) bool { return exported(name) || w.byDir[filepath.Dir(g.rel)][name] })
				for i, name := range names {
					report(g.rel, fset.Position(c.Pos()).Line+strings.Count(c.Text[:at[i]], "\n"), "comment", name)
				}
			}
		}
	}
	docs, err := filepath.Glob("../../docs/*.md")
	if err != nil || len(docs) == 0 {
		t.Fatalf("no document in docs/: %v", err)
	}
	for _, path := range docs {
		text, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		names, at := w.goneNames(string(text), func(name string) bool {
			for _, m := range w.contrib {
				if m[name] {
					return true
				}
			}
			return false
		})
		for i, name := range names {
			report("docs/"+filepath.Base(path), 1+strings.Count(string(text[:at[i]]), "\n"), "document", name)
		}
	}
	for key := range withNameStays {
		if !used[key] {
			t.Errorf("withNameStays has %q, which no text needs", key)
		}
	}
}

func TestGoneNamesAreFound(t *testing.T) {
	t.Parallel()
	w := withNames{
		z0:     map[string]bool{"WithAuth": true},
		byName: map[string]map[string]bool{"z0": {"WithAuth": true}, "rest": {"WithDocs": true}, "outbox": {}},
	}
	own := func(name string) bool { return name == "WithScopes" }
	for text, want := range map[string][]string{
		"WithAuth and z0.WithAuth":              nil,
		"WithScopes":                            nil,
		"rest.WithDocs":                         nil,
		"context.WithTimeout, r.WithContext":    nil,
		"TestWithHandler, withHandler, Without": nil,
		"WithHandler %q: the Only":              {"WithHandler"},
		"(z0.WithHandler), WithoutInternal":     {"z0.WithHandler", "WithoutInternal"},
		"WithDocs, z0.WithScopes":               {"WithDocs", "z0.WithScopes"},
		"outbox.WithAuth":                       {"outbox.WithAuth"},
	} {
		if got, _ := w.goneNames(text, own); !slices.Equal(got, want) {
			t.Errorf("%q: found %v, want %v", text, got, want)
		}
	}
	for rel, want := range map[string]string{"contrib/identity/oidc/oidc.go": "contrib/identity", "options.go": "", "examples/erp/main.go": ""} {
		if got := contribOf(rel); got != want {
			t.Errorf("the module of contrib of %s: %q, want %q", rel, got, want)
		}
	}
}
