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
	"sort"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/layerrule"
)

// The table of the layers (which package may import which) and the check of the imports of one package are in internal/layerrule, which
// the vet tool of the repository (internal/z0vet, analyzer layers) reads too: this file applies the rule to what go list says.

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
		var imps []layerrule.Import
		seen := map[string]bool{}
		for i, list := range [][]string{p.Imports, p.TestImports, p.XTestImports} {
			for _, imp := range list {
				if strings.HasPrefix(imp, p.Module.Path) && !seen[imp] {
					seen[imp] = true
					imps = append(imps, layerrule.Import{To: layerrule.Rel(p.Module.Path, imp), Test: i > 0})
				}
			}
		}
		for _, pr := range layerrule.Check(layerrule.Rel(p.Module.Path, p.ImportPath), imps) {
			bad = append(bad, pr.Msg)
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
	want := "package internal/memstore (layer 2) imports internal/storetest (layer 4)\npackage internal/model (layer 0) imports internal/rest (layer 3)\npackage internal/postgres (layer 2) imports . (layer 5)\npackage internal/rest (layer 3) imports internal/explorer (layer 3)\npackage internal/rest imports internal/postgres, a leaf: only the root package may import it\npackage internal/unlisted is not in the layer table: add it to Layer in internal/layerrule/layerrule.go"
	if got != want {
		t.Fatalf("got\n%s\nwant\n%s", got, want)
	}
}
