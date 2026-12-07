// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// Command affected is the planner of `bin/check --fast <base>`: from what git says changed since the base and what go list says
// imports what, it prints the packages of the root module and the nested modules whose tests that change can break, one line each:
//
//	run pkg <import path>    skip pkg <import path>    run mod <dir>    skip mod <dir>
//
// It never replaces the full gate (bin/check): it only chooses what the quick loop between two full gates tests.
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"
)

// Pkg is a package of the root module as go list -json prints it, with Dir relative to the root of the repository ("." for the root).
type Pkg struct {
	ImportPath, Dir                    string
	Imports, TestImports, XTestImports []string
	Deps                               []string
	EmbedFiles                         []string // the files its code embeds (//go:embed), relative to the root of the repository
}

// Mod is a nested module: its directory, the directories of the packages outside it that its code or its tests import, and the files
// (relative to the root of the repository) that the code of its packages embeds.
type Mod struct {
	Dir   string
	Deps  []string
	Embed []string
}

// treeReaders are the packages of the root module whose tests read files outside their own directory (a document, the Go files of
// other packages, the whole tree) or compile code with the go command (go build, go vet, go run), so an edit of a package they do
// not import can break them. Any change to a file of the root module plans all of them; a change to a nested module plans only
// internal/repo and, for a non-test Go file, internal/rest, which parses every such file of the tree. TestTreeReadersAreListed fails
// when a test file of another package reads "../" or ".." or imports os/exec, so the list cannot drift.
var treeReaders = []string{"cmd/z0", "internal/affected", "internal/generate", "internal/mcp", "internal/migrate", "internal/model", "internal/repo", "internal/rest"}

// moduleRuns lists, for a nested module, packages whose code its tests run through the go command (contrib/identity runs
// cmd/z0 generate), which go list cannot see as imports.
var moduleRuns = map[string][]string{"contrib/identity": {"cmd/z0", "internal/generate"}}

// all reports a change that can alter every test or every lint: the module files of the root, the gate itself, the lint config (one file
// for every module), and the compose files that start the PostgreSQL and the PgBouncer of the tests.
func all(f string) bool {
	b := path.Base(f)
	return f == "go.mod" || f == "go.sum" || f == "go.work" || f == "go.work.sum" || f == "bin/check" || strings.HasPrefix(b, ".golangci") ||
		strings.HasPrefix(b, "compose.") || strings.HasPrefix(b, "docker-compose.")
}

// sourceExt are the extensions of the files the go command compiles into a package besides Go: assembly, C and its headers, SWIG and
// the object files.
var sourceExt = []string{".go", ".s", ".S", ".c", ".h", ".cc", ".cpp", ".cxx", ".hh", ".hpp", ".hxx", ".m", ".f", ".F", ".for", ".f90", ".syso", ".swig", ".swigcxx"}

// code reports whether f can change what another package compiles or embeds: a source file that is not a test and not under testdata
// (the go command ignores that directory), or a file that the code of a package embeds. Any other file (a test, testdata, a document,
// a script) is read only by the tests of its own package and of the tree readers, never compiled into one.
func code(f string, embedded map[string][]string) bool {
	if _, ok := embedded[f]; ok {
		return true
	}
	return !strings.HasSuffix(f, "_test.go") && !slices.Contains(strings.Split(f, "/"), "testdata") && slices.Contains(sourceExt, path.Ext(f))
}

// owner is the longest directory of dirs that holds f (a file of a directory that is not a package belongs to the package above it);
// the root "." owns only what no other package does, and only when root is true (the root module: a document or a README is read by the
// tests of the root package and of internal/repo, but no nested module reads it).
func owner(f string, dirs map[string]bool, root bool) string {
	for d := path.Dir(f); d != "."; d = path.Dir(d) {
		if dirs[d] {
			return d
		}
	}
	if root || path.Dir(f) == "." {
		if dirs["."] {
			return "."
		}
	}
	return ""
}

// Select splits the packages of the root module and the nested modules into those to run and those to skip, given the changed files
// (paths relative to the root of the repository, deleted files included).
func Select(changed []string, pkgs []Pkg, mods []Mod) (runP, skipP, runM, skipM []string) {
	byDir := map[string]string{}
	for _, p := range pkgs {
		byDir[p.Dir] = p.ImportPath
	}
	dirs := map[string]bool{}
	for d := range byDir {
		dirs[d] = true
	}
	moduleOf := func(f string) string { // the nested module that holds f, "" for the root module
		for _, m := range mods {
			if strings.HasPrefix(f, m.Dir+"/") {
				return m.Dir
			}
		}
		return ""
	}
	embedded := map[string][]string{} // an embedded file: the packages whose code embeds it
	for _, p := range pkgs {
		for _, f := range p.EmbedFiles {
			embedded[f] = append(embedded[f], p.ImportPath)
		}
	}
	for _, m := range mods {
		for _, f := range m.Embed {
			embedded[f] = append(embedded[f], "")
		}
	}
	everything := false
	hitMod := map[string]bool{}
	hitPkg := map[string]bool{} // the packages that own a changed file of code (or embed it): they and their importers run
	must := map[string]bool{}   // the packages that run whatever they import
	for _, f := range changed {
		everything = everything || all(f)
		if m := moduleOf(f); m != "" {
			hitMod[m] = true
			if strings.HasSuffix(f, ".go") && !strings.HasSuffix(f, "_test.go") {
				must[byDir["internal/rest"]] = true
			}
			continue
		}
		if d := owner(f, dirs, true); d != "" {
			if code(f, embedded) {
				hitPkg[byDir[d]] = true
			} else {
				must[byDir[d]] = true // only the tests of its own package read it, besides the tree readers below
			}
		}
		for _, q := range embedded[f] {
			hitPkg[q] = true
		}
		for _, r := range treeReaders {
			must[byDir[r]] = true
		}
	}
	for _, m := range mods {
		md := map[string]bool{m.Dir: true}
		for _, d := range slices.Concat(m.Deps, moduleRuns[m.Dir]) {
			md[d] = true
		}
		for _, f := range changed {
			if d := owner(f, md, false); d != "" && d != m.Dir && code(f, embedded) {
				hitMod[m.Dir] = true
			}
		}
	}
	if len(changed) > 0 { // it reads the whole tree
		must[byDir["internal/repo"]] = true
	}
	for _, p := range pkgs {
		run := everything || must[p.ImportPath]
		// the package, what it imports, and what its own tests import (with what those import): not what the tests of a dependency import
		for _, q := range slices.Concat([]string{p.ImportPath}, p.Deps, p.TestImports, p.XTestImports) {
			run = run || hitPkg[q]
		}
		for _, q := range slices.Concat(p.TestImports, p.XTestImports) {
			for _, r := range pkgs {
				if r.ImportPath == q {
					for _, s := range r.Deps {
						run = run || hitPkg[s]
					}
				}
			}
		}
		if run {
			runP = append(runP, p.ImportPath)
		} else {
			skipP = append(skipP, p.ImportPath)
		}
	}
	for _, m := range mods {
		if everything || hitMod[m.Dir] {
			runM = append(runM, m.Dir)
		} else {
			skipM = append(skipM, m.Dir)
		}
	}
	return runP, skipP, runM, skipM
}

func output(dir, name string, args ...string) ([]byte, error) {
	cmd := exec.Command(name, args...) // #nosec G204 G702 -- name is "go" or "git" at every call
	cmd.Dir = dir
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("%s %s: %w\n%s", name, strings.Join(args, " "), err, stderr.String())
	}
	return out, nil
}

// goList decodes the stream of objects of go list -json in dir; Dir comes back relative to top.
func goList(dir, top string, args ...string) ([]Pkg, error) {
	out, err := output(dir, "go", append([]string{"list", "-json=ImportPath,Dir,Imports,TestImports,XTestImports,Deps,EmbedFiles"}, args...)...)
	if err != nil {
		return nil, err
	}
	var pkgs []Pkg
	for d := json.NewDecoder(bytes.NewReader(out)); ; {
		var p Pkg
		if err := d.Decode(&p); err == io.EOF {
			return pkgs, nil
		} else if err != nil {
			return nil, err
		}
		if rel, err := filepath.Rel(top, p.Dir); err == nil {
			p.Dir = filepath.ToSlash(rel)
		}
		for i, f := range p.EmbedFiles { // go list gives them relative to the package
			p.EmbedFiles[i] = path.Join(p.Dir, f)
		}
		pkgs = append(pkgs, p)
	}
}

// localDeps are the directories of the packages that a nested module's code or tests import and that are in this repository but
// outside the module (the root module's packages, another nested module): not the standard library, not a module of the cache, not
// the module's own packages. Dir is relative to the top of the repository when it lies inside it, absolute or "../" otherwise.
func localDeps(dir string, listed []Pkg) []string {
	var deps []string
	for _, d := range listed {
		if !strings.HasPrefix(d.Dir, "..") && !filepath.IsAbs(d.Dir) && d.Dir != dir && !strings.HasPrefix(d.Dir, dir+"/") {
			deps = append(deps, d.Dir)
		}
	}
	return deps
}

// embedOf are the files that the code of the packages of the nested module in dir embeds.
func embedOf(dir string, listed []Pkg) []string {
	var files []string
	for _, p := range listed {
		if p.Dir == dir || strings.HasPrefix(p.Dir, dir+"/") {
			files = append(files, p.EmbedFiles...)
		}
	}
	return files
}

// changedFiles are the files that differ from the merge base of base and HEAD in the working tree, plus the untracked ones, as paths
// relative to the top; a renamed file counts as a deleted one and a new one. The names are NUL-separated, so a space or a non-ASCII
// letter in one is safe.
func changedFiles(top, base string) ([]string, error) {
	mb, err := output(top, "git", "merge-base", base, "HEAD")
	if err != nil {
		return nil, err
	}
	var changed []string
	for _, args := range [][]string{{"diff", "-z", "--name-only", "--no-renames", strings.TrimSpace(string(mb))}, {"ls-files", "-z", "--others", "--exclude-standard"}} {
		out, err := output(top, "git", args...)
		if err != nil {
			return nil, err
		}
		for _, f := range strings.Split(string(out), "\x00") {
			if f != "" {
				changed = append(changed, f)
			}
		}
	}
	return changed, nil
}

// markDeleted makes each changed path that no longer exists count as code: the tree no longer shows whether code embedded it, so it is
// listed as embedded by the package that owns it (or by the nested module that holds it).
func markDeleted(top string, changed []string, pkgs []Pkg, mods []Mod) {
	dirs := map[string]bool{}
	for _, p := range pkgs {
		dirs[p.Dir] = true
	}
	for _, f := range changed {
		if _, err := os.Stat(filepath.Join(top, f)); !errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if i := slices.IndexFunc(mods, func(m Mod) bool { return strings.HasPrefix(f, m.Dir+"/") }); i >= 0 {
			mods[i].Embed = append(mods[i].Embed, f)
		} else if i := slices.IndexFunc(pkgs, func(p Pkg) bool { return p.Dir == owner(f, dirs, true) }); i >= 0 {
			pkgs[i].EmbedFiles = append(pkgs[i].EmbedFiles, f)
		}
	}
}

func plan(top, base string) ([]string, error) {
	changed, err := changedFiles(top, base)
	if err != nil {
		return nil, err
	}
	pkgs, err := goList(top, top, "./...")
	if err != nil {
		return nil, err
	}
	var mods []Mod
	err = filepath.WalkDir(top, func(p string, e fs.DirEntry, err error) error {
		if err != nil || (e.IsDir() && (e.Name() == ".git" || e.Name() == "testdata")) {
			return fs.SkipDir
		}
		if rel, _ := filepath.Rel(top, p); e.Name() == "go.mod" && rel != "go.mod" {
			dir := filepath.ToSlash(filepath.Dir(rel))
			deps, err := goList(filepath.Join(top, dir), top, "-deps", "-test", "./...")
			if err != nil {
				return err
			}
			mods = append(mods, Mod{Dir: dir, Deps: localDeps(dir, deps), Embed: embedOf(dir, deps)})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(mods, func(i, j int) bool { return len(mods[i].Dir) > len(mods[j].Dir) }) // the deepest first
	markDeleted(top, changed, pkgs, mods)
	runP, skipP, runM, skipM := Select(changed, pkgs, mods)
	var out []string
	for _, g := range []struct {
		verb, kind string
		list       []string
	}{{"run", "pkg", runP}, {"skip", "pkg", skipP}, {"run", "mod", runM}, {"skip", "mod", skipM}} {
		slices.Sort(g.list)
		for _, x := range g.list {
			out = append(out, g.verb+" "+g.kind+" "+x)
		}
	}
	return out, nil
}

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: go run ./internal/affected <base>")
		os.Exit(2)
	}
	top, err := output(".", "git", "rev-parse", "--show-toplevel")
	if err == nil {
		var out []string
		if out, err = plan(strings.TrimSpace(string(top)), os.Args[1]); err == nil {
			fmt.Println(strings.Join(out, "\n"))
			return
		}
	}
	fmt.Fprintln(os.Stderr, "affected:", err)
	os.Exit(1)
}
