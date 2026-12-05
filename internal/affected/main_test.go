// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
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

// pkg makes a package of the fake module: its transitive imports, the packages its tests import, and those its external tests import.
func pkg(dir string, deps, tests, xtests []string) Pkg {
	p := Pkg{ImportPath: importPath(dir), Dir: dir}
	for _, d := range deps {
		p.Deps = append(p.Deps, importPath(d))
	}
	for _, d := range tests {
		p.TestImports = append(p.TestImports, importPath(d))
	}
	for _, d := range xtests {
		p.XTestImports = append(p.XTestImports, importPath(d))
	}
	return p
}

// fakePkgs is the shape of the real module in small: a stack (model, engine, rest), a store whose tests import the shared suite
// (memstore: internally, mcp: externally), the root that imports the stack, a command, the tree readers, and two packages that
// nothing imports (outbox, explorer). Three nested modules: examples/identity imports contrib/identity.
var fakePkgs = []Pkg{
	pkg("internal/model", nil, nil, nil),
	pkg("internal/engine", []string{"internal/model"}, nil, nil),
	pkg("internal/rest", []string{"internal/engine", "internal/model"}, nil, nil),
	pkg("internal/storetest", []string{"internal/engine", "internal/model"}, nil, nil),
	pkg("internal/memstore", []string{"internal/engine", "internal/model"}, []string{"internal/storetest"}, nil),
	pkg("internal/postgres", []string{"internal/engine", "internal/model"}, nil, nil),
	pkg("internal/migrate", []string{"internal/model"}, nil, nil),
	pkg("internal/generate", []string{"internal/model"}, nil, nil),
	pkg("internal/mcp", []string{"internal/model", "internal/engine"}, nil, []string{"internal/storetest"}),
	pkg("internal/outbox", []string{"internal/model"}, nil, nil),
	pkg("internal/explorer", nil, nil, nil),
	pkg("internal/affected", nil, nil, nil),
	pkg("internal/probe", nil, []string{"internal/storetest"}, nil),  // imports nothing, its tests import the suite
	pkg("internal/xprobe", nil, nil, []string{"internal/storetest"}), // the same through an external test
	pkg(".", []string{"internal/rest", "internal/engine", "internal/model", "internal/postgres", "internal/memstore", "internal/migrate", "internal/generate", "internal/mcp", "internal/outbox", "internal/explorer"}, nil, nil),
	pkg("cmd/z0", []string{".", "internal/rest", "internal/engine", "internal/model", "internal/generate"}, nil, nil),
	pkg("internal/repo", []string{".", "internal/rest", "internal/engine", "internal/model", "internal/postgres", "internal/memstore", "internal/explorer"}, nil, nil),
}

var fakeMods = []Mod{
	{Dir: "contrib/oidc", Deps: []string{".", "internal/rest", "internal/engine", "internal/model", "internal/postgres", "internal/explorer"}},
	{Dir: "contrib/identity", Deps: []string{".", "internal/rest", "internal/engine", "internal/model", "internal/postgres", "internal/explorer"}},
	{Dir: "examples/identity", Deps: []string{".", "contrib/identity", "internal/rest", "internal/engine", "internal/model", "internal/postgres", "internal/explorer"}},
}

func relPath(p string) string {
	if p == z {
		return "."
	}
	return strings.TrimPrefix(p, z+"/")
}

func rels(l []string) []string {
	var out []string
	for _, p := range l {
		out = append(out, relPath(p))
	}
	slices.Sort(out)
	return out
}

// TestSelect names, for each change, what is skipped; everything else runs.
func TestSelect(t *testing.T) {
	const allMods = "contrib/identity contrib/oidc examples/identity"
	for _, c := range []struct{ name, changed, skipPkgs, runMods string }{
		{"nothing", "", "internal/affected internal/explorer internal/generate internal/mcp internal/migrate internal/model internal/outbox internal/postgres internal/memstore internal/engine internal/rest internal/storetest internal/repo . cmd/z0 internal/probe internal/xprobe", ""},
		{"model: its importers and the tree readers", "internal/model/x.go", "internal/explorer", allMods},
		{"engine: not model, not what does not import it", "internal/engine/x.go", "internal/explorer internal/outbox", allMods},
		{"the stores' tests run when the suite they import changes (internal and external test import)", "internal/storetest/s.go", ". internal/explorer internal/outbox internal/engine internal/postgres", ""},
		{"a SQL file counts for its package", "internal/postgres/q.sql", "internal/explorer internal/outbox internal/engine internal/memstore internal/storetest internal/probe internal/xprobe", allMods},
		{"a leaf only the root imports", "internal/explorer/e.html", "internal/engine internal/memstore internal/outbox internal/postgres internal/storetest internal/probe internal/xprobe", allMods},
		{"a document", "docs/schema.md", "internal/engine internal/explorer internal/memstore internal/outbox internal/postgres internal/storetest internal/probe internal/xprobe", ""},
		{"testdata of internal/repo", "internal/repo/testdata/api.txt", ". internal/engine internal/explorer internal/memstore internal/outbox internal/postgres internal/storetest internal/probe internal/xprobe", ""},
		{"a file at the root", "app.go", "internal/engine internal/explorer internal/memstore internal/outbox internal/postgres internal/storetest internal/probe internal/xprobe", allMods},
		{"identity: itself, its example, internal/repo and rest (it parses the Go of the tree)", "contrib/identity/account.go", "internal/affected internal/engine internal/explorer internal/generate internal/mcp internal/memstore internal/migrate internal/model internal/outbox internal/postgres internal/storetest . cmd/z0 internal/probe internal/xprobe", "contrib/identity examples/identity"},
		{"a test file of a module does not run rest", "contrib/identity/account_test.go", "internal/affected internal/engine internal/explorer internal/generate internal/mcp internal/memstore internal/migrate internal/model internal/outbox internal/postgres internal/rest internal/storetest . cmd/z0 internal/probe internal/xprobe", "contrib/identity examples/identity"},
		{"a migration of the module", "contrib/identity/migrations/1.sql", "internal/affected internal/engine internal/explorer internal/generate internal/mcp internal/memstore internal/migrate internal/model internal/outbox internal/postgres internal/rest internal/storetest . cmd/z0 internal/probe internal/xprobe", "contrib/identity examples/identity"},
		{"the example alone", "examples/identity/e2e_test.go", "internal/affected internal/engine internal/explorer internal/generate internal/mcp internal/memstore internal/migrate internal/model internal/outbox internal/postgres internal/rest internal/storetest . cmd/z0 internal/probe internal/xprobe", "examples/identity"},
		{"identity runs cmd/z0 generate", "cmd/z0/main.go", ". internal/engine internal/explorer internal/memstore internal/outbox internal/postgres internal/storetest internal/probe internal/xprobe", "contrib/identity"},
		{"identity runs the generator", "internal/generate/g.go", "internal/engine internal/explorer internal/memstore internal/outbox internal/postgres internal/storetest internal/probe internal/xprobe", "contrib/identity"},
		{"a module's go.mod stays in the module", "contrib/oidc/go.mod", "internal/affected internal/engine internal/explorer internal/generate internal/mcp internal/memstore internal/migrate internal/model internal/outbox internal/postgres internal/rest internal/storetest . cmd/z0 internal/probe internal/xprobe", "contrib/oidc"},
		{"a deleted file counts", "internal/rest/gone.go", "internal/engine internal/explorer internal/memstore internal/outbox internal/postgres internal/storetest internal/probe internal/xprobe", allMods},
		{"go.mod", "go.mod", "", allMods},
		{"go.sum", "go.sum", "", allMods},
		{"the gate", "bin/check", "", allMods},
		{"a compose file", "examples/identity/compose.yaml", "", allMods},
		{"the lint config (read by every module)", ".golangci.yml", "", allMods},
	} {
		t.Run(c.name, func(t *testing.T) {
			runP, skipP, runM, skipM := Select(strings.Fields(c.changed), fakePkgs, fakeMods)
			want := strings.Fields(c.skipPkgs)
			slices.Sort(want)
			if got := rels(skipP); !slices.Equal(got, want) {
				t.Errorf("skipped packages: got %v, want %v (ran %v)", got, want, rels(runP))
			}
			if len(runP)+len(skipP) != len(fakePkgs) || len(runM)+len(skipM) != len(fakeMods) {
				t.Errorf("run and skip do not add up: %d+%d packages, %d+%d modules", len(runP), len(skipP), len(runM), len(skipM))
			}
			slices.Sort(runM)
			if w := strings.Fields(c.runMods); !slices.Equal(runM, w) {
				t.Errorf("modules run: got %v, want %v", runM, w)
			}
		})
	}
}

// TestLocalDeps: the standard library, the module cache and the module's own packages are not dependencies; a package of another
// nested module is.
func TestLocalDeps(t *testing.T) {
	listed := []Pkg{
		{Dir: "contrib/identity"}, {Dir: "contrib/identity/internal/x"}, {Dir: "contrib/identity"}, // its own
		{Dir: "."}, {Dir: "internal/rest"}, {Dir: "contrib/oidc"}, // the root and another module
		{Dir: "../../../go/src/fmt"}, {Dir: "/usr/local/go/src/os"}, // the standard library, relative and absolute
		{Dir: "examples/identity/other"}, // a sibling directory with a longer name sharing no prefix with the dir
	}
	want := []string{".", "internal/rest", "contrib/oidc", "examples/identity/other"}
	if got := localDeps("contrib/identity", listed); !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
	if got := localDeps("contrib/ident", []Pkg{{Dir: "contrib/identity"}}); !slices.Equal(got, []string{"contrib/identity"}) {
		t.Errorf("a directory that only shares a name prefix is not inside the module: %v", got)
	}
}

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false"}, args...)...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

func write(t *testing.T, dir, name string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte(name), 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestChangedFiles runs the git half on a repository of its own: a rename is the old path and the new one, a name with a space or a
// letter outside ASCII comes back whole, a file that is not tracked yet counts, and what the base gained after the branch left it does not.
func TestChangedFiles(t *testing.T) {
	dir := t.TempDir()
	git(t, dir, "init", "-q", "-b", "main")
	for _, f := range []string{"internal/engine/expand.go", "internal/engine/keep.go", "a.txt"} {
		write(t, dir, f)
	}
	git(t, dir, "add", "-A")
	git(t, dir, "commit", "-q", "-m", "one")
	git(t, dir, "checkout", "-q", "-b", "work")
	git(t, dir, "checkout", "-q", "main")
	write(t, dir, "only-on-base.txt")
	git(t, dir, "add", "-A")
	git(t, dir, "commit", "-q", "-m", "two")
	git(t, dir, "checkout", "-q", "work")
	if err := os.MkdirAll(filepath.Join(dir, "internal/rest"), 0o755); err != nil {
		t.Fatal(err)
	}
	git(t, dir, "mv", "internal/engine/expand.go", "internal/rest/x.go") // staged
	write(t, dir, "internal/engine/é.txt")                               // not tracked
	write(t, dir, "internal/engine/with space.txt")                      // not tracked
	got, err := changedFiles(dir, "main")
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(got)
	want := []string{"internal/engine/expand.go", "internal/engine/with space.txt", "internal/engine/é.txt", "internal/rest/x.go"}
	if !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

// TestTreeReadersAreListed fails when a package that is not in treeReaders has a test file that reads outside its directory or runs
// the go command (a test that runs its own binary again is no such test): such a test can break on a change in a package it does not import, so it belongs to the list.
func TestTreeReadersAreListed(t *testing.T) {
	out, err := output("../..", "go", "list", "-json=ImportPath,Dir,TestGoFiles,XTestGoFiles,TestImports,XTestImports", "./...")
	if err != nil {
		t.Fatal(err)
	}
	top, _ := filepath.Abs("../..")
	var checked int
	for d := json.NewDecoder(bytes.NewReader(out)); ; {
		var p struct {
			ImportPath, Dir           string
			TestGoFiles, XTestGoFiles []string
			TestImports, XTestImports []string
		}
		if err := d.Decode(&p); err != nil {
			break
		}
		rel, _ := filepath.Rel(top, p.Dir)
		if slices.Contains(treeReaders, filepath.ToSlash(rel)) {
			continue
		}
		checked++
		runs := slices.Contains(p.TestImports, "os/exec") || slices.Contains(p.XTestImports, "os/exec")
		reads := false
		for _, f := range slices.Concat(p.TestGoFiles, p.XTestGoFiles) {
			b, err := os.ReadFile(filepath.Join(p.Dir, f))
			if err != nil {
				t.Fatal(err)
			}
			reads = reads || bytes.Contains(b, []byte(`"../`)) || runs && bytes.Contains(b, []byte(`"go"`)) // the test binary run again is no go command
		}
		if reads {
			t.Errorf("%s: a test reads \"../\" or runs the go command but the package is not in treeReaders", rel)
		}
	}
	if checked < 5 {
		t.Errorf("only %d packages checked: go list gave too little", checked)
	}
}
