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

// exportData maps the import path of the three guarded packages and of everything they import to its compiled export file (from the
// build cache), so the packages are type-checked without type-checking their dependencies from source.
func exportData(t *testing.T) map[string]string {
	t.Helper()
	args := []string{"list", "-export", "-deps", "-json"}
	for _, p := range scopeGuarded {
		args = append(args, "./internal/"+p)
	}
	cmd := exec.Command("go", args...)
	cmd.Dir = "../.."
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go list: %v%s", err, stderrOf(err))
	}
	files := map[string]string{}
	for d := json.NewDecoder(strings.NewReader(string(out))); ; {
		var p struct{ ImportPath, Export string }
		if err := d.Decode(&p); err == io.EOF {
			return files
		} else if err != nil {
			t.Fatal(err)
		}
		files[p.ImportPath] = p.Export
	}
}

func stderrOf(err error) string {
	if ee, ok := err.(*exec.ExitError); ok {
		return "\n" + string(ee.Stderr)
	}
	return ""
}

// txReads returns where, in files (one package), a method Get or List is used whose own receiver is model.Tx: through a variable of
// that type, or of an interface or a struct that embeds it, or as a method value or expression; http.Client.Get is not one. A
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
	var found []string
	for sel, s := range info.Selections {
		fn, _ := s.Obj().(*types.Func)
		if fn == nil || (fn.Name() != "Get" && fn.Name() != "List") {
			continue
		}
		if n, _ := types.Unalias(fn.Type().(*types.Signature).Recv().Type()).(*types.Named); n != nil && n.Obj().Name() == "Tx" && n.Obj().Pkg().Path() == rootModule+"/internal/model" {
			found = append(found, fset.Position(sel.Sel.Pos()).String()+": "+fn.Name())
		}
	}
	return found
}

// TestHandlersDoNotReadWithoutTheScope: internal/rest, internal/mcp and internal/explorer reach records through the engine, where
// the scope of the policy is applied; a call of Get or List of model.Tx there would skip it.
func TestHandlersDoNotReadWithoutTheScope(t *testing.T) {
	exports := exportData(t)
	for _, pkg := range scopeGuarded {
		dir, err := filepath.Abs("../" + pkg)
		if err != nil {
			t.Fatal(err)
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		fset := token.NewFileSet()
		var files []*ast.File
		for _, e := range entries {
			if n := e.Name(); strings.HasSuffix(n, ".go") && !strings.HasSuffix(n, "_test.go") {
				f, err := parser.ParseFile(fset, filepath.Join(dir, n), nil, 0)
				if err != nil {
					t.Fatal(err)
				}
				files = append(files, f)
			}
		}
		if found := txReads(t, fset, files, exports); len(found) > 0 {
			t.Errorf("internal/%s reads a record without the scope of the policy (go through internal/engine):\n%s", pkg, strings.Join(found, "\n"))
		}
	}
}

// The guard sees each way to reach model.Tx's Get and List, and not the Get of another type.
func TestTheScopeGuardSeesEveryWayToATx(t *testing.T) {
	exports := exportData(t)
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
