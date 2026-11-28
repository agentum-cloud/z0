// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package repo

import (
	"encoding/json"
	"fmt"
	"go/ast"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

var scopeGuarded = []string{"rest", "mcp", "explorer"}

// guarded is one package of internal/rest, mcp or explorer or below them: its directory and the files that build.
type guarded struct {
	ImportPath, Dir string
	GoFiles         []string
}

// exportData maps the import path of the guarded packages and of everything they import to its compiled export file (from the
// build cache), so the packages are type-checked without type-checking their dependencies from source. It returns the guarded
// packages too: every package under the three directories, found by go list (so build tags apply). overlay maps a path of the
// source tree to a file that stands in for it (go list -overlay): the tree itself is never written.
func exportData(t *testing.T, overlay map[string]string) (map[string]string, []guarded) {
	t.Helper()
	args := []string{"list", "-export", "-deps", "-json"}
	if overlay != nil {
		js, err := json.Marshal(map[string]map[string]string{"Replace": overlay})
		if err != nil {
			t.Fatal(err)
		}
		file := filepath.Join(t.TempDir(), "overlay.json")
		if err := os.WriteFile(file, js, 0o600); err != nil {
			t.Fatal(err)
		}
		args = append(args, "-overlay", file)
	}
	for _, p := range scopeGuarded {
		args = append(args, "./internal/"+p+"/...")
	}
	cmd := exec.Command("go", args...)
	cmd.Dir = "../.."
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go list: %v%s", err, stderrOf(err))
	}
	files := map[string]string{}
	var pkgs []guarded
	for d := json.NewDecoder(strings.NewReader(string(out))); ; {
		var p struct {
			guarded
			Export  string
			DepOnly bool
		}
		if err := d.Decode(&p); err == io.EOF {
			return files, pkgs
		} else if err != nil {
			t.Fatal(err)
		}
		files[p.ImportPath] = p.Export
		if !p.DepOnly {
			pkgs = append(pkgs, p.guarded)
		}
	}
}

func stderrOf(err error) string {
	if ee, ok := err.(*exec.ExitError); ok {
		return "\n" + string(ee.Stderr)
	}
	return ""
}

// txReads returns where, in files (one package), a method Get or List is used that is model.Tx's own (the same name and signature):
// through a variable of that type, of an interface or a struct that embeds it, of an interface that only has the method, or as a
// method value or expression; http.Client.Get is not one. A
// package that does not type-check, or an import without export data, fails the test: a guard that goes quiet when it cannot see
// is no guard.
func txReads(t *testing.T, fset *token.FileSet, files []*ast.File, exports map[string]string) []string {
	t.Helper()
	imp := importer.ForCompiler(fset, "gc", func(path string) (io.ReadCloser, error) {
		f, ok := exports[path]
		if !ok || f == "" {
			return nil, fmt.Errorf("no export data for %s", path)
		}
		return os.Open(f)
	})
	info := &types.Info{Selections: map[*ast.SelectorExpr]*types.Selection{}}
	if _, err := (&types.Config{Importer: imp}).Check(files[0].Name.Name, fset, files, info); err != nil {
		t.Fatalf("type-check of package %s: %v", files[0].Name.Name, err)
	}
	mp, err := imp.Import(rootModule + "/internal/model")
	if err != nil {
		t.Fatal(err)
	}
	var found []string
	for sel, s := range info.Selections {
		fn, _ := s.Obj().(*types.Func)
		if fn == nil || (fn.Name() != "Get" && fn.Name() != "List") {
			continue
		}
		own, _, _ := types.LookupFieldOrMethod(mp.Scope().Lookup("Tx").Type(), false, mp, fn.Name())
		if types.Identical(fn.Type(), own.Type()) {
			found = append(found, fset.Position(sel.Sel.Pos()).String()+": "+fn.Name())
		}
	}
	return found
}

// scopeReads type-checks each guarded package and returns what txReads finds, one message per package. A file in overlay is read
// from the file it maps to.
func scopeReads(t *testing.T, exports map[string]string, pkgs []guarded, overlay map[string]string) []string {
	t.Helper()
	var out []string
	for _, pkg := range pkgs {
		fset := token.NewFileSet()
		if len(pkg.GoFiles) == 0 { // only _test.go files: nothing is built, nothing to guard
			continue
		}
		var files []*ast.File
		for _, n := range pkg.GoFiles {
			name := filepath.Join(pkg.Dir, n)
			var src any
			if real, ok := overlay[name]; ok {
				b, err := os.ReadFile(real)
				if err != nil {
					t.Fatal(err)
				}
				src = b
			}
			f, err := parser.ParseFile(fset, name, src, 0)
			if err != nil {
				t.Fatal(err)
			}
			files = append(files, f)
		}
		if found := txReads(t, fset, files, exports); len(found) > 0 {
			out = append(out, pkg.ImportPath+" reads a record without the scope of the policy (go through internal/engine):\n"+strings.Join(found, "\n"))
		}
	}
	return out
}

// TestHandlersDoNotReadWithoutTheScope: internal/rest, internal/mcp and internal/explorer, and the packages below them, reach
// records through the engine, where the scope of the policy is applied; a call of Get or List of model.Tx there would skip it. The
// guard cannot see reflection, or a helper in a package it does not guard that reads with the tx.
func TestHandlersDoNotReadWithoutTheScope(t *testing.T) {
	exports, pkgs := exportData(t, nil)
	if len(pkgs) < len(scopeGuarded) {
		t.Fatalf("go list found %d packages to guard", len(pkgs))
	}
	for _, msg := range scopeReads(t, exports, pkgs, nil) {
		t.Error(msg)
	}
}

// overlayPkg returns an overlay that puts one file, with source src, in a package below internal/rest that does not exist on disk.
func overlayPkg(t *testing.T, pkg, file, src string) map[string]string {
	t.Helper()
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	stand := filepath.Join(t.TempDir(), file)
	if err := os.WriteFile(stand, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	return map[string]string{filepath.Join(root, "internal", "rest", pkg, file): stand}
}

// A package below a guarded one is guarded too.
func TestTheScopeGuardSeesASubpackage(t *testing.T) {
	src := "package p\nimport \"github.com/agentum-cloud/z0/internal/model\"\nfunc f(tx model.Tx) { tx.Get(\"a\", \"b\") }\n"
	overlay := overlayPkg(t, "zzprobe", "p.go", src)
	exports, pkgs := exportData(t, overlay)
	if got := scopeReads(t, exports, pkgs, overlay); len(got) != 1 || !strings.Contains(got[0], "zzprobe") {
		t.Errorf("the subpackage read is not found: %v", got)
	}
	for p := range overlay {
		if _, err := os.Stat(filepath.Dir(p)); err == nil {
			t.Errorf("the source tree was written: %s", filepath.Dir(p))
		}
	}
}

// A package below a guarded one that has only _test.go files has nothing built: the guard skips it and does not panic.
func TestTheScopeGuardSkipsATestOnlyPackage(t *testing.T) {
	overlay := overlayPkg(t, "zzonly", "p_test.go", "package p\n")
	exports, pkgs := exportData(t, overlay)
	if got := scopeReads(t, exports, pkgs, overlay); len(got) != 0 {
		t.Errorf("a test-only package: %v", got)
	}
}

// The guard sees each way to reach model.Tx's Get and List, and not the Get of another type.
func TestTheScopeGuardSeesEveryWayToATx(t *testing.T) {
	exports, _ := exportData(t, nil)
	const head = "package p\nimport (\"net/http\"; \"github.com/agentum-cloud/z0/internal/model\")\nvar _ = http.StatusOK\nvar _ model.Tx\n"
	for name, c := range map[string]struct {
		src  string
		want int
	}{
		"direct":      {"func f(tx model.Tx) { tx.Get(\"a\", \"b\") }", 1},
		"list":        {"func f(tx model.Tx) { tx.List(\"a\", model.Query{}) }", 1},
		"method":      {"func f(tx model.Tx) { _ = tx.List }", 1},
		"expression":  {"func f(tx model.Tx) { model.Tx.Get(tx, \"a\", \"b\") }", 1},
		"alias":       {"type a = model.Tx\nfunc f(tx a) { tx.Get(\"a\", \"b\") }", 1},
		"interface":   {"type myTx interface{ model.Tx }\nfunc f(tx myTx) { tx.Get(\"a\", \"b\") }", 1},
		"struct":      {"type wrap struct{ model.Tx }\nfunc f(w wrap) { w.Get(\"a\", \"b\") }", 1},
		"getter":      {"type getter interface{ Get(string, string) (model.Record, bool, error) }\nfunc f(tx model.Tx) { var g getter = tx; g.Get(\"a\", \"b\") }", 1},
		"assertion":   {"func f(tx model.Tx) { tx.(interface{ List(string, model.Query) ([]model.Record, error) }).List(\"a\", model.Query{}) }", 1},
		"http client": {"func f(c *http.Client) { c.Get(\"x\") }", 0},
		"other write": {"func f(tx model.Tx) { _ = tx.Insert(\"a\", nil) }", 0},
	} {
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, "p.go", head+c.src, 0)
		if err != nil {
			t.Fatal(err)
		}
		if got := txReads(t, fset, []*ast.File{f}, exports); len(got) != c.want {
			t.Errorf("%s: found %v, want %d", name, got, c.want)
		}
	}
}
