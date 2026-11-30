// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"slices"
	"strings"
	"testing"
)

const z = "github.com/agentum-cloud/z0"

func importPath(dir string) string {
	if dir == "." {
		return z
	}
	return z + "/" + dir
}

func pkg(dir string, deps, tests []string) Pkg {
	p := Pkg{ImportPath: importPath(dir), Dir: dir}
	for _, d := range deps {
		p.Deps = append(p.Deps, importPath(d))
	}
	for _, d := range tests {
		p.TestImports = append(p.TestImports, importPath(d))
	}
	return p
}

// fake is the shape of the real module in small: a stack (model, engine, rest), a store with a shared suite that its tests import,
// the root that imports the stack, a command and the package that reads the whole tree; and three nested modules, one of them
// (examples/identity) importing another (contrib/identity).
var fakePkgs = []Pkg{
	pkg("internal/model", nil, nil),
	pkg("internal/engine", []string{"internal/model"}, nil),
	pkg("internal/rest", []string{"internal/engine", "internal/model"}, nil),
	pkg("internal/storetest", []string{"internal/engine", "internal/model"}, nil),
	pkg("internal/memstore", []string{"internal/engine", "internal/model"}, []string{"internal/storetest"}),
	pkg("internal/postgres", []string{"internal/engine", "internal/model"}, nil),
	pkg(".", []string{"internal/rest", "internal/engine", "internal/model", "internal/postgres", "internal/memstore"}, nil),
	pkg("cmd/z0", []string{".", "internal/rest", "internal/engine", "internal/model", "internal/postgres", "internal/memstore"}, nil),
	pkg("internal/repo", []string{".", "internal/rest", "internal/engine", "internal/model", "internal/postgres", "internal/memstore"}, nil),
}

var fakeMods = []Mod{
	{Dir: "contrib/casbin", Deps: []string{".", "internal/rest", "internal/engine", "internal/model", "internal/postgres"}},
	{Dir: "contrib/identity", Deps: []string{".", "internal/rest", "internal/engine", "internal/model", "internal/postgres"}},
	{Dir: "examples/identity", Deps: []string{".", "contrib/identity", "internal/rest", "internal/engine", "internal/model", "internal/postgres"}},
}

func TestSelect(t *testing.T) {
	everyone := "cmd/z0 . internal/engine internal/memstore internal/model internal/postgres internal/repo internal/rest internal/storetest"
	allMods := "contrib/casbin contrib/identity examples/identity"
	for _, c := range []struct{ name, changed, pkgs, mods string }{
		{"nothing", "", "", ""},
		{"model runs what imports it", "internal/model/x.go", everyone, allMods},
		{"engine runs rest, not model", "internal/engine/x.go", "cmd/z0 . internal/engine internal/memstore internal/postgres internal/repo internal/rest internal/storetest", allMods},
		{"rest is imported by the root and the command only", "internal/rest/x.go", "cmd/z0 . internal/repo internal/rest", allMods},
		{"the suite a store's tests import", "internal/storetest/s.go", "internal/memstore internal/repo internal/storetest", ""},
		{"a SQL file counts for its package", "internal/postgres/q.sql", "cmd/z0 . internal/postgres internal/repo", allMods},
		{"testdata of internal/repo", "internal/repo/testdata/api.txt", "internal/repo", ""},
		{"a document runs the root and the tree readers", "docs/schema.md", "cmd/z0 . internal/repo", ""},
		{"a file at the root", "README.md", "cmd/z0 . internal/repo", "contrib/casbin contrib/identity examples/identity"},
		{"identity runs itself and the example", "contrib/identity/account.go", "internal/repo", "contrib/identity examples/identity"},
		{"a migration of the module", "contrib/identity/migrations/1.sql", "internal/repo", "contrib/identity examples/identity"},
		{"the example alone", "examples/identity/e2e_test.go", "internal/repo", "examples/identity"},
		{"a module's go.mod stays in the module", "contrib/casbin/go.mod", "internal/repo", "contrib/casbin"},
		{"a deleted file counts", "internal/rest/gone.go", "cmd/z0 . internal/repo internal/rest", allMods},
		{"go.mod", "go.mod", everyone, allMods},
		{"go.sum", "go.sum", everyone, allMods},
		{"the gate", "bin/check", everyone, allMods},
		{"a compose file", "examples/identity/compose.yaml", everyone, allMods},
	} {
		t.Run(c.name, func(t *testing.T) {
			runP, skipP, runM, skipM := Select(strings.Fields(c.changed), fakePkgs, fakeMods)
			var got []string
			for _, p := range runP {
				got = append(got, relPath(p))
			}
			slices.Sort(got)
			if w := strings.Fields(c.pkgs); !slices.Equal(got, sorted(w)) {
				t.Errorf("packages run: got %v, want %v", got, sorted(w))
			}
			if len(runP)+len(skipP) != len(fakePkgs) || len(runM)+len(skipM) != len(fakeMods) {
				t.Errorf("run and skip do not add up: %d+%d packages, %d+%d modules", len(runP), len(skipP), len(runM), len(skipM))
			}
			slices.Sort(runM)
			if w := sorted(strings.Fields(c.mods)); !slices.Equal(runM, w) && !(len(runM) == 0 && len(w) == 0) {
				t.Errorf("modules run: got %v, want %v", runM, w)
			}
		})
	}
}

func relPath(p string) string {
	if p == z {
		return "."
	}
	return strings.TrimPrefix(p, z+"/")
}

func sorted(l []string) []string { l = slices.Clone(l); slices.Sort(l); return l }
