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
	embeds(pkg("internal/storetest", []string{"internal/engine", "internal/model"}, nil, nil), "internal/storetest/testdata/f.sql"),
	pkg("internal/memstore", []string{"internal/engine", "internal/model"}, []string{"internal/storetest"}, nil),
	embeds(pkg("internal/postgres", []string{"internal/engine", "internal/model"}, nil, nil), "internal/postgres/q.sql"),
	pkg("internal/migrate", []string{"internal/model"}, nil, nil),
	pkg("internal/generate", []string{"internal/model"}, nil, nil),
	pkg("internal/mcp", []string{"internal/model", "internal/engine"}, nil, []string{"internal/storetest"}),
	pkg("internal/outbox", []string{"internal/model"}, nil, nil),
	embeds(pkg("internal/explorer", nil, nil, nil), "internal/explorer/e.html"),
	pkg("internal/affected", nil, nil, nil),
	pkg("internal/probe", nil, []string{"internal/storetest"}, nil),  // imports nothing, its tests import the suite
	pkg("internal/xprobe", nil, nil, []string{"internal/storetest"}), // the same through an external test
	pkg(".", []string{"internal/rest", "internal/engine", "internal/model", "internal/postgres", "internal/memstore", "internal/migrate", "internal/generate", "internal/mcp", "internal/outbox", "internal/explorer"}, nil, nil),
	pkg("cmd/z0", []string{".", "internal/rest", "internal/engine", "internal/model", "internal/generate"}, nil, nil),
	pkg("internal/repo", []string{".", "internal/rest", "internal/engine", "internal/model", "internal/postgres", "internal/memstore", "internal/explorer"}, nil, nil),
}

// embeds marks files (relative to the root of the repository) that the code of p embeds.
func embeds(p Pkg, files ...string) Pkg {
	p.EmbedFiles = files
	return p
}

var fakeMods = []Mod{
	{Dir: "contrib/oidc", Deps: []string{".", "internal/rest", "internal/engine", "internal/model", "internal/postgres", "internal/explorer"}},
	{Dir: "contrib/identity", Deps: []string{".", "internal/rest", "internal/engine", "internal/model", "internal/postgres", "internal/explorer"}, Embed: []string{"contrib/identity/migrations/1.sql"}},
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
		{"a test file of a module runs that module only: not rest, not the modules that import it", "contrib/identity/account_test.go", "internal/affected internal/engine internal/explorer internal/generate internal/mcp internal/memstore internal/migrate internal/model internal/outbox internal/postgres internal/rest internal/storetest . cmd/z0 internal/probe internal/xprobe", "contrib/identity"},
		{"a file of a module that its code does not embed runs that module only", "contrib/identity/notes.md", "internal/affected internal/engine internal/explorer internal/generate internal/mcp internal/memstore internal/migrate internal/model internal/outbox internal/postgres internal/rest internal/storetest . cmd/z0 internal/probe internal/xprobe", "contrib/identity"},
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
		{"the lint config in its other spellings", ".golangci.yaml", "", allMods},
		{"go.work", "go.work", "", allMods},
		{"go.work.sum", "go.work.sum", "", allMods},
		{"a test file at the root reads the tree readers and no module", "allow_test.go", "internal/engine internal/explorer internal/memstore internal/outbox internal/postgres internal/storetest internal/probe internal/xprobe", ""},
		{"the README of the root runs no module", "README.md", "internal/engine internal/explorer internal/memstore internal/outbox internal/postgres internal/storetest internal/probe internal/xprobe", ""},
	} {
		t.Run(c.name, func(t *testing.T) { checkSelect(t, fakePkgs, c.changed, c.skipPkgs, c.runMods) })
	}
}

func checkSelect(t *testing.T, pkgs []Pkg, changed, skipPkgs, runMods string) {
	t.Helper()
	runP, skipP, runM, skipM := Select(strings.Fields(changed), pkgs, fakeMods)
	want := strings.Fields(skipPkgs)
	slices.Sort(want)
	if got := rels(skipP); !slices.Equal(got, want) {
		t.Errorf("skipped packages: got %v, want %v (ran %v)", got, want, rels(runP))
	}
	if len(runP)+len(skipP) != len(pkgs) || len(runM)+len(skipM) != len(fakeMods) {
		t.Errorf("run and skip do not add up: %d+%d packages, %d+%d modules", len(runP), len(skipP), len(runM), len(skipM))
	}
	slices.Sort(runM)
	if w := strings.Fields(runMods); !slices.Equal(runM, w) {
		t.Errorf("modules run: got %v, want %v", runM, w)
	}
}

// TestSelectNonCode: a test file, a file under testdata and a file that no code embeds is read by the tests of its own package and
// of the tree readers only, so its importers and the nested modules do not run; a file that the code embeds, or any code, still does.
// internal/host imports the root and the engine and is no tree reader.
func TestSelectNonCode(t *testing.T) {
	pkgs := append(slices.Clone(fakePkgs), pkg("internal/host", []string{".", "internal/rest", "internal/engine", "internal/model", "internal/postgres", "internal/memstore", "internal/migrate", "internal/generate", "internal/mcp", "internal/outbox", "internal/explorer"}, nil, nil))
	const (
		rootOnly = "internal/engine internal/explorer internal/memstore internal/outbox internal/postgres internal/storetest internal/probe internal/xprobe internal/host"
		allMods  = "contrib/identity contrib/oidc examples/identity"
	)
	for _, c := range []struct{ name, changed, skipPkgs, runMods string }{
		{"a test file at the root", "allow_test.go", rootOnly, ""},
		{"a document", "docs/policy.md", rootOnly, ""},
		{"the README of the root", "README.md", rootOnly, ""},
		{"testdata of a package: itself and the readers", "internal/postgres/testdata/x.sql", "internal/engine internal/explorer internal/memstore internal/outbox internal/storetest internal/probe internal/xprobe . internal/host", ""},
		{"a file of a package that its code does not embed", "internal/postgres/q2.sql", "internal/engine internal/explorer internal/memstore internal/outbox internal/storetest internal/probe internal/xprobe . internal/host", ""},
		{"a test file of a package", "internal/engine/x_test.go", "internal/explorer internal/memstore internal/outbox internal/postgres internal/storetest internal/probe internal/xprobe . internal/host", ""},
		{"a Go file under testdata is no code", "internal/engine/testdata/g.go", "internal/explorer internal/memstore internal/outbox internal/postgres internal/storetest internal/probe internal/xprobe . internal/host", ""},
		{"testdata that the code embeds is code: the importers and the tests that import it run", "internal/storetest/testdata/f.sql", "internal/engine internal/explorer internal/outbox internal/postgres . internal/host", ""},
		{"an embedded file of the root-module reaches the modules that import its package", "internal/explorer/e.html", "internal/engine internal/memstore internal/outbox internal/postgres internal/storetest internal/probe internal/xprobe", allMods},
		{"code of the root is as before", "options.go", "internal/engine internal/explorer internal/memstore internal/outbox internal/postgres internal/storetest internal/probe internal/xprobe", allMods},
		{"code of a package is as before", "internal/engine/x.go", "internal/explorer internal/outbox", allMods},
		{"an assembly file counts as code", "internal/engine/asm_amd64.s", "internal/explorer internal/outbox", allMods},
	} {
		t.Run(c.name, func(t *testing.T) { checkSelect(t, pkgs, c.changed, c.skipPkgs, c.runMods) })
	}
}

// TestMarkDeleted: a changed path that is gone from the tree may have been embedded by code the tree no longer shows, so it counts as
// code (its importers and the modules that import them run); the same path while it exists is the non-code file it looks like.
func TestMarkDeleted(t *testing.T) {
	top := t.TempDir()
	write(t, top, "contrib/identity/migrations/kept.sql")
	write(t, top, "internal/postgres/kept.sql")
	for _, c := range []struct{ name, file, runMods string }{
		{"a deleted migration of a module", "contrib/identity/migrations/2.sql", "contrib/identity examples/identity"},
		{"a migration of the module that is still there", "contrib/identity/migrations/kept.sql", "contrib/identity"},
		{"a deleted file of a root package", "internal/postgres/gone.sql", "contrib/identity contrib/oidc examples/identity"},
		{"a file of a root package that is still there", "internal/postgres/kept.sql", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			pkgs, mods := slices.Clone(fakePkgs), slices.Clone(fakeMods)
			markDeleted(top, []string{c.file}, pkgs, mods)
			_, _, runM, _ := Select([]string{c.file}, pkgs, mods)
			slices.Sort(runM)
			if want := strings.Fields(c.runMods); !slices.Equal(runM, want) {
				t.Errorf("modules run: got %v, want %v", runM, want)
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
			reads = reads || bytes.Contains(b, []byte(`"../`)) || bytes.Contains(b, []byte(`".."`)) || runs && bytes.Contains(b, []byte(`"go"`)) // the test binary run again is no go command
		}
		if reads {
			t.Errorf("%s: a test reads \"../\" or \"..\" or runs the go command but the package is not in treeReaders", rel)
		}
	}
	if checked < 5 {
		t.Errorf("only %d packages checked: go list gave too little", checked)
	}
}
