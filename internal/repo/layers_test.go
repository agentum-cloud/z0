// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package repo

import (
	"bytes"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"
)

// pkgLayer is the table of the layers: the layer of each package of the module, by its directory ("." is the root package z0, the
// facade that a user names). A package of the module that is not here fails the test; one that is here may import only a package of
// a lower layer. internal/version is below layer 0 so that internal/mcp, which imports no other package of z0, may read the one
// version string. cmd/z0 and the example are above the facade, and this package (it reads the whole module) above all.
var pkgLayer = map[string]int{
	"internal/version": -1, "internal/wirejson": -1, "internal/affected": 8, "internal/generate": 0, "internal/model": 0, "internal/engine": 1, "internal/condition": 1,
	"internal/versionlife": 1, "internal/memstore": 2, "internal/postgres": 2, "internal/migrate": 2, "internal/decision": 2, "internal/flow": 2,
	"internal/rest": 3, "internal/outbox": 3, "internal/explorer": 3, "internal/mcp": 0,
	"internal/storetest": 4, ".": 5, "storagetest": 6, "lifecycle": 6,
	"cmd/z0": 6, "examples/policy": 6, "internal/decision/fixture": 6, "internal/decision/apptest": 7, "internal/decision/apptest/company": 7, "internal/decision/apptest/prop": 8, "internal/repo": 8,
}

// leaves are the packages that no package imports but the facade (and tests): the stores and the migrations are chosen in one place,
// run.go, so a package of the layer above them (rest, outbox) cannot reach for the one store it was not given.
var leaves = []string{"internal/memstore", "internal/postgres", "internal/migrate"}

// testMay lists, for a package, what its test files may import although it is of the same or a higher layer. The tests of the
// stores run the shared suite (internal/storetest, above every store), from any package. The tests of internal/postgres make their tables
// with the DDL of internal/migrate, a package of the same layer, and one test serves a handler over a store that fails. The tests of
// the engine run its rules on the memory store, which no layer below the engine could give them.
var testMay = map[string][]string{
	"":                  {"internal/storetest", "storagetest"},
	"internal/postgres": {"internal/migrate", "internal/rest"},
	"internal/engine":   {"internal/memstore"},
}

func testMayImport(from, to string) bool {
	return slices.Contains(testMay[""], to) || slices.Contains(testMay[from], to)
}

// listedPkg is what of go list -json is read: the package, its module and everything it imports, tests included.
type listedPkg struct {
	ImportPath                         string
	Module                             struct{ Path string }
	Imports, TestImports, XTestImports []string
}

func listPackages(t *testing.T, dir string) []listedPkg {
	t.Helper()
	cmd := exec.Command("go", "list", "-json", "./...")
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go list: %v%s", err, stderrOf(err))
	}
	var pkgs []listedPkg
	d := jsontext.NewDecoder(bytes.NewReader(out))
	for {
		var p listedPkg
		if err := jsonv2.UnmarshalDecode(d, &p); err == io.EOF {
			return pkgs
		} else if err != nil {
			t.Fatal(err)
		}
		pkgs = append(pkgs, p)
	}
}

// checkImports returns one line for each import, in a package or its tests, of a package of the same or a higher layer, one for
// each import of a leaf from a package that is not the root (a test file may), and one for each package that is not in pkgLayer.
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
			bad = append(bad, fmt.Sprintf("package %s is not in the layer table: add it to pkgLayer in internal/repo/layers_test.go", from))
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
				if i == 0 && from != "." && slices.Contains(leaves, to) {
					bad = append(bad, fmt.Sprintf("package %s imports %s, a leaf: only the root package may import it", from, to))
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

// TestLayers: no package of the module imports a package of the same or a higher layer, and only the root imports a leaf.
func TestLayers(t *testing.T) {
	if bad := checkImports(listPackages(t, "../..")); len(bad) > 0 {
		t.Errorf("%d import(s) break the layer rule (the same or a higher layer, or a leaf):\n%s", len(bad), strings.Join(bad, "\n"))
	}
}

// rootModule is the module of the facade; a module of contrib/ may import its root package and the contract tests of an adapter
// (storagetest), nothing else of it.
const rootModule = "github.com/agentum-cloud/z0"

// internalImports returns one line for each import, in a package of a module of its own or its tests, of a package of the root
// module other than the root package and its own: a module of contrib/ builds on the public face only (Go's internal rule goes by
// the path, so a contrib module may import internal/ and build; only this test notices).
func internalImports(pkgs []listedPkg) []string {
	var bad []string
	for _, p := range pkgs {
		for _, list := range [][]string{p.Imports, p.TestImports, p.XTestImports} {
			for _, imp := range list {
				if strings.HasPrefix(imp, rootModule+"/") && imp != rootModule+"/storagetest" && imp != rootModule+"/lifecycle" && imp != p.Module.Path && !strings.HasPrefix(imp, p.Module.Path+"/") {
					bad = append(bad, fmt.Sprintf("package %s imports %s: a module of contrib/ may import only %s, %s/storagetest and %s/lifecycle", p.ImportPath, imp, rootModule, rootModule, rootModule))
				}
			}
		}
	}
	sort.Strings(bad)
	return bad
}

// TestContribImportsOnlyTheRoot: no module of contrib/ imports a package of z0 but the root and storagetest.
func TestContribImportsOnlyTheRoot(t *testing.T) {
	mods, err := filepath.Glob("../../contrib/*/go.mod")
	if err != nil || len(mods) == 0 {
		t.Fatalf("no module in contrib/: %v", err)
	}
	for _, m := range mods {
		if bad := internalImports(listPackages(t, filepath.Dir(m))); len(bad) > 0 {
			t.Errorf("%s:\n%s", filepath.Dir(m), strings.Join(bad, "\n"))
		}
	}
}

func TestAnImportThatGoesUpOrSidewaysIsFound(t *testing.T) {
	mod := "example.com/m"
	pkgs := []listedPkg{
		{ImportPath: mod + "/internal/model", Module: struct{ Path string }{mod}, Imports: []string{"fmt", mod + "/internal/rest"}},
		{ImportPath: mod + "/internal/rest", Module: struct{ Path string }{mod}, Imports: []string{mod + "/internal/model", mod + "/internal/postgres"}, TestImports: []string{mod + "/internal/explorer", mod + "/internal/memstore"}},
		{ImportPath: mod, Module: struct{ Path string }{mod}, Imports: []string{mod + "/internal/rest", mod + "/other"}, XTestImports: []string{mod}},
		// a test file may import the shared suite of the stores from any layer; the package itself may not
		{ImportPath: mod + "/internal/memstore", Module: struct{ Path string }{mod}, Imports: []string{mod + "/internal/storetest"}, XTestImports: []string{mod + "/internal/storetest"}},
		// the tests of internal/postgres may import internal/migrate (for its DDL) but not the root; the root it may not
		{ImportPath: mod + "/internal/postgres", Module: struct{ Path string }{mod}, XTestImports: []string{mod + "/internal/migrate", mod}},
		{ImportPath: mod + "/internal/engine", Module: struct{ Path string }{mod}, TestImports: []string{mod + "/internal/storetest"}},
		// a package that is not in the table is a failure, not a skip
		{ImportPath: mod + "/internal/unlisted", Module: struct{ Path string }{mod}},
	}
	got := strings.Join(checkImports(pkgs), "\n")
	want := "package internal/memstore (layer 2) imports internal/storetest (layer 4)\npackage internal/model (layer 0) imports internal/rest (layer 3)\npackage internal/postgres (layer 2) imports . (layer 5)\npackage internal/rest (layer 3) imports internal/explorer (layer 3)\npackage internal/rest imports internal/postgres, a leaf: only the root package may import it\npackage internal/unlisted is not in the layer table: add it to pkgLayer in internal/repo/layers_test.go"
	if got != want {
		t.Fatalf("got\n%s\nwant\n%s", got, want)
	}
}
