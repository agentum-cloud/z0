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
}

// Mod is a nested module: its directory and the directories of the packages outside it that its code or its tests import.
type Mod struct {
	Dir  string
	Deps []string
}

// repoTests is the package that reads the whole tree (the layers, the headers of every file, the Go of the documents): any change
// can break it, so every plan runs it.
const repoTests = "internal/repo"

// all reports a change that can alter every test: the module files of the root, the gate itself, and the compose files that start the
// PostgreSQL and the PgBouncer of the tests.
func all(f string) bool {
	b := path.Base(f)
	return f == "go.mod" || f == "go.sum" || f == "bin/check" || strings.HasPrefix(b, "compose.") || strings.HasPrefix(b, "docker-compose.")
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
	everything := false
	hitMod := map[string]bool{}
	hitPkg := map[string]bool{}
	for _, f := range changed {
		everything = everything || all(f)
		if m := moduleOf(f); m != "" {
			hitMod[m] = true
			continue
		}
		if d := owner(f, dirs, true); d != "" {
			hitPkg[byDir[d]] = true
		}
	}
	for _, m := range mods {
		md := map[string]bool{m.Dir: true}
		for _, d := range m.Deps {
			md[d] = true
		}
		for _, f := range changed {
			if d := owner(f, md, false); d != "" && d != m.Dir {
				hitMod[m.Dir] = true
			}
		}
	}
	if len(changed) > 0 {
		hitPkg[byDir[repoTests]] = true
	}
	for _, p := range pkgs {
		run := everything || hitPkg[p.ImportPath]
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
	cmd := exec.Command(name, args...)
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
	out, err := output(dir, "go", append([]string{"list", "-json=ImportPath,Dir,Imports,TestImports,XTestImports,Deps"}, args...)...)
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
		pkgs = append(pkgs, p)
	}
}

func lines(b []byte) []string {
	return strings.Fields(string(b)) // ponytail: a file name with a space splits; none in this repository
}

func plan(top, base string) ([]string, error) {
	mb, err := output(top, "git", "merge-base", base, "HEAD")
	if err != nil {
		return nil, err
	}
	var changed []string
	for _, args := range [][]string{{"diff", "--name-only", strings.TrimSpace(string(mb))}, {"ls-files", "--others", "--exclude-standard"}} {
		out, err := output(top, "git", args...)
		if err != nil {
			return nil, err
		}
		changed = append(changed, lines(out)...)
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
			m := Mod{Dir: dir}
			for _, d := range deps {
				if !strings.HasPrefix(d.Dir, "..") && !strings.HasPrefix(d.Dir+"/", dir+"/") && !filepath.IsAbs(d.Dir) {
					m.Deps = append(m.Deps, d.Dir)
				}
			}
			mods = append(mods, m)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(mods, func(i, j int) bool { return len(mods[i].Dir) > len(mods[j].Dir) }) // the deepest first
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
