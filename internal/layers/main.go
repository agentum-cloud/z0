// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Command layers checks that the files of the root package keep to their layers: a use of a name declared in a file that goes
// to another package must be a use of a package of a lower layer (see bin/layers.txt). It reads a table of "file package"
// lines, parses the production files of the current directory and resolves every use with go/types.
package main

import (
	"bufio"
	"bytes"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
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
	"slices"
	"sort"
	"strings"
)

var layer = map[string]int{"model": 0, "engine": 1, "memstore": 2, "migrate": 2, "rest": 3, "explorer": 3, "facade": 4}

// pkgLayer is the table of the layers: the layer of each package of the module, by its directory ("." is the root package z0). A
// package that is not here is not checked yet; one that is here may import only a package of a lower layer.
var pkgLayer = map[string]int{
	"internal/generate": 0, "internal/model": 0, "internal/engine": 1,
	"internal/memstore": 2, "internal/postgres": 2, "internal/migrate": 2,
	"internal/rest": 3, "internal/explorer": 3, "internal/mcp": 3,
	"internal/storetest": 4, ".": 5,
}

// testMay lists, for a package, what its test files may import although it is of the same or a higher layer. The tests of the
// stores run the shared suite (internal/storetest, above every store), from any package. The tests of internal/postgres make their tables
// with the DDL of internal/migrate, a package of the same layer, and one test serves a handler over a store that fails. The tests of
// the engine run its rules on the memory store, which no layer below the engine could give them.
var testMay = map[string][]string{
	"":                  {"internal/storetest"},
	"internal/postgres": {"internal/migrate", "internal/rest"},
	"internal/engine":   {"internal/memstore"},
}

func testMayImport(from, to string) bool {
	return slices.Contains(testMay[""], to) || slices.Contains(testMay[from], to)
}

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: layers <table>")
		os.Exit(2)
	}
	table, err := readTable(os.Args[1])
	if err != nil {
		fmt.Fprintln(os.Stderr, "layers:", err)
		os.Exit(2)
	}
	bad, err := check(".", table)
	if err != nil {
		fmt.Fprintln(os.Stderr, "layers:", err)
		os.Exit(2)
	}
	pkgs, err := listPackages()
	if err != nil {
		fmt.Fprintln(os.Stderr, "layers:", err)
		os.Exit(2)
	}
	bad = append(bad, checkImports(pkgs)...)
	for _, b := range bad {
		fmt.Println(b)
	}
	if len(bad) > 0 {
		fmt.Printf("layers: %d use(s) or import(s) go to a package of the same or a higher layer\n", len(bad))
		os.Exit(1)
	}
	fmt.Println("layers ok")
}

func readTable(path string) (map[string]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	t := map[string]string{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		w := strings.Fields(sc.Text())
		if len(w) == 0 || strings.HasPrefix(w[0], "#") {
			continue
		}
		if len(w) != 2 {
			return nil, fmt.Errorf("a line is \"file package\": %q", sc.Text())
		}
		if _, ok := layer[w[1]]; !ok {
			return nil, fmt.Errorf("%s: the package %q has no layer", w[0], w[1])
		}
		if _, dup := t[w[0]]; dup {
			return nil, fmt.Errorf("%s is listed twice", w[0])
		}
		t[w[0]] = w[1]
	}
	return t, sc.Err()
}

// check returns one line for each pair of files whose use goes up or sideways, with the names used.
func check(dir string, table map[string]string) ([]string, error) {
	fset := token.NewFileSet()
	paths, _ := filepath.Glob(filepath.Join(dir, "*.go"))
	var files []*ast.File
	for _, p := range paths {
		if strings.HasSuffix(p, "_test.go") {
			continue
		}
		if _, ok := table[filepath.Base(p)]; !ok {
			return nil, fmt.Errorf("%s is not in the table", filepath.Base(p))
		}
		f, err := parser.ParseFile(fset, p, nil, 0)
		if err != nil {
			return nil, err
		}
		files = append(files, f)
	}
	for name := range table {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			return nil, fmt.Errorf("%s is in the table and not in the directory", name)
		}
	}
	info := &types.Info{Uses: map[*ast.Ident]types.Object{}, Selections: map[*ast.SelectorExpr]*types.Selection{}}
	pkg, err := (&types.Config{Importer: importer.ForCompiler(fset, "source", nil)}).Check("root", fset, files, info)
	if err != nil {
		return nil, err
	}
	base := func(p token.Pos) string { return filepath.Base(fset.Position(p).Filename) }
	edges := map[[2]string]map[string]bool{}
	add := func(from string, obj types.Object) {
		if obj == nil || obj.Pkg() != pkg || !obj.Pos().IsValid() {
			return
		}
		to := base(obj.Pos())
		if to == from {
			return
		}
		k := [2]string{from, to}
		if edges[k] == nil {
			edges[k] = map[string]bool{}
		}
		edges[k][obj.Name()] = true
	}
	for _, f := range files {
		from := base(f.Pos())
		ast.Inspect(f, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.Ident:
				add(from, info.Uses[x])
			case *ast.SelectorExpr:
				if s := info.Selections[x]; s != nil {
					add(from, s.Obj())
				}
			}
			return true
		})
	}
	var bad []string
	for k, names := range edges {
		p, q := table[k[0]], table[k[1]]
		if p == q || layer[q] < layer[p] {
			continue
		}
		var ns []string
		for n := range names {
			ns = append(ns, n)
		}
		sort.Strings(ns)
		bad = append(bad, fmt.Sprintf("%s (%s) uses %s (%s): %s", k[0], p, k[1], q, strings.Join(ns, ", ")))
	}
	sort.Strings(bad)
	return bad, nil
}

// listedPkg is what of go list -json is read: the package, its module and everything it imports, tests included.
type listedPkg struct {
	ImportPath                         string
	Module                             struct{ Path string }
	Imports, TestImports, XTestImports []string
}

func listPackages() ([]listedPkg, error) {
	out, err := exec.Command("go", "list", "-json", "./...").Output()
	if err != nil {
		return nil, fmt.Errorf("go list: %w", err)
	}
	var pkgs []listedPkg
	d := jsontext.NewDecoder(bytes.NewReader(out))
	for {
		var p listedPkg
		if err := jsonv2.UnmarshalDecode(d, &p); err == io.EOF {
			return pkgs, nil
		} else if err != nil {
			return nil, err
		}
		pkgs = append(pkgs, p)
	}
}

// checkImports returns one line for each import, in a package or its tests, of a package of the same or a higher layer. Only
// packages of pkgLayer are looked at, on both sides.
func checkImports(pkgs []listedPkg) []string {
	var bad []string
	for _, p := range pkgs {
		rel := func(path string) string {
			if path == p.Module.Path {
				return "."
			}
			return strings.TrimPrefix(path, p.Module.Path+"/")
		}
		from := rel(p.ImportPath)
		lf, ok := pkgLayer[from]
		if !ok {
			continue
		}
		seen := map[string]bool{}
		for i, list := range [][]string{p.Imports, p.TestImports, p.XTestImports} {
			for _, imp := range list {
				if !strings.HasPrefix(imp, p.Module.Path) || seen[imp] {
					continue
				}
				seen[imp] = true
				to := rel(imp)
				// Only a test file may import what testMay allows; the package itself may not.
				if i > 0 && testMayImport(from, to) {
					continue
				}
				if lt, ok := pkgLayer[to]; ok && lt >= lf && to != from {
					bad = append(bad, fmt.Sprintf("package %s (layer %d) imports %s (layer %d)", from, lf, to, lt))
				}
			}
		}
	}
	sort.Strings(bad)
	return bad
}
