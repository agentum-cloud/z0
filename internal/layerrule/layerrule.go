// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Package layerrule is the layer rule of the module: the table of the layers and the check of the imports of one package. It imports
// nothing of z0, so that both the test of the tree (internal/repo) and the vet tool (internal/z0vet, a module of its own) read the one
// table.
package layerrule

import (
	"fmt"
	"slices"
	"strings"
)

// Root is the module the rule is about.
const Root = "github.com/agentum-cloud/z0"

// Layer is the table of the layers: the layer of each package of the module, by its directory ("." is the root package z0, the
// facade that a user names). A package of the module that is not here fails the check; one that is here may import only a package of
// a lower layer. internal/version is below layer 0 so that internal/mcp, which imports no other package of z0, may read the one
// version string. cmd/z0 and the example are above the facade, and internal/repo (it reads the whole module) above all.
var Layer = map[string]int{
	"internal/version": -1, "internal/wirejson": -1, "internal/layerrule": -1, "internal/generate": 0, "internal/model": 0, "internal/engine": 1, "internal/condition": 1,
	"internal/versionlife": 1, "internal/memstore": 2, "internal/postgres": 2, "internal/migrate": 2, "internal/decision": 2, "internal/flow": 2,
	"internal/rest": 3, "internal/outbox": 3, "internal/explorer": 3, "internal/testdb": 3, "internal/mcp": 0,
	"internal/storetest": 4, ".": 5, "storagetest": 6, "lifecycle": 6,
	"cmd/z0": 6, "examples/policy": 6, "internal/decision/fixture": 6, "internal/decision/apptest": 7, "internal/decision/apptest/company": 7, "internal/decision/apptest/prop": 8, "internal/repo": 8,
}

// Leaves are the packages that no package imports but the facade (and tests): the stores and the migrations are chosen in one place,
// run.go, so a package of the layer above them (rest, outbox) cannot reach for the one store it was not given. internal/testdb is one
// too: production code cannot import the test database helper (leafMay).
var Leaves = []string{"internal/memstore", "internal/postgres", "internal/migrate", "internal/testdb"}

// testMay lists, for a package, what its test files may import although it is of the same or a higher layer. The tests of the
// stores run the shared suite (internal/storetest, above every store), from any package. The tests of internal/postgres make their tables
// with the DDL of internal/migrate, a package of the same layer, and one test serves a handler over a store that fails. The tests of
// the engine run its rules on the memory store, which no layer below the engine could give them.
var testMay = map[string][]string{
	"":                  {"internal/storetest", "storagetest", "internal/testdb"},
	"internal/postgres": {"internal/migrate", "internal/rest"},
	"internal/engine":   {"internal/memstore"},
}

func testMayImport(from, to string) bool {
	return slices.Contains(testMay[""], to) || slices.Contains(testMay[from], to)
}

// leafMay says whether a non-test file of the package from may import the leaf to: the root package may import any leaf but the test
// database helper (the root reaches it from test files only, testMay); the helper opens postgres and migrate; the test support of
// internal/decision/apptest may import the helper. So production code never imports internal/testdb.
func leafMay(from, to string) bool {
	switch {
	case from == ".":
		return to != "internal/testdb"
	case from == "internal/testdb":
		return to == "internal/postgres" || to == "internal/migrate"
	}
	return to == "internal/testdb" && strings.HasPrefix(from, "internal/decision/apptest")
}

// Rel is the directory of the package path inside the module mod: "." for the root package, and path itself when it is not of the module.
func Rel(mod, path string) string {
	if path == mod {
		return "."
	}
	return strings.TrimPrefix(path, mod+"/")
}

// Import is one import of the package that is checked: the directory of the imported package of the module ("." for the root) and
// whether a test file makes it.
type Import struct {
	To   string
	Test bool
}

// Problem is one thing the rule refuses: Import is the index of the offending import in the list given to Check, or -1 when it is
// about the package itself (it is not in the table).
type Problem struct {
	Import int
	Msg    string
}

// Check returns one Problem for each import of the package in directory from, of the module, of a package of the same or a higher layer,
// one for each import of a leaf from a package that is not the root (a test file may), and one when the package is not in the table.
func Check(from string, imps []Import) []Problem {
	lf, ok := Layer[from]
	if !ok {
		return []Problem{{-1, fmt.Sprintf("package %s is not in the layer table: add it to Layer in internal/layerrule/layerrule.go", from)}}
	}
	var bad []Problem
	for i, imp := range imps {
		// Only a test file may import what testMay allows; the package itself may not.
		if imp.Test && testMayImport(from, imp.To) {
			continue
		}
		if !imp.Test && !leafMay(from, imp.To) && slices.Contains(Leaves, imp.To) {
			bad = append(bad, Problem{i, fmt.Sprintf("package %s imports %s, a leaf: only the root package may import it", from, imp.To)})
		}
		if lt, ok := Layer[imp.To]; ok && lt >= lf && imp.To != from {
			bad = append(bad, Problem{i, fmt.Sprintf("package %s (layer %d) imports %s (layer %d)", from, lf, imp.To, lt)})
		}
	}
	return bad
}
