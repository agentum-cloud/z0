// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"go/parser"
	"go/token"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestRun(t *testing.T) {
	dir := t.TempDir()
	src := "package shop\n\nimport \"github.com/agentum-cloud/z0\"\n\ntype A struct{ z0.Schema }\n"
	if err := os.WriteFile(filepath.Join(dir, "a.go"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	do := func(args ...string) (int, string, string) {
		var out, errb bytes.Buffer
		code := run(args, &out, &errb)
		return code, out.String(), errb.String()
	}
	if code, _, e := do("generate", "-check", dir); code != 1 || !strings.Contains(e, "schemas_gen.go is out of date: run go generate") {
		t.Fatalf("stale -check: %d %q", code, e)
	}
	if _, err := os.Stat(filepath.Join(dir, "schemas_gen.go")); err == nil {
		t.Fatal("-check wrote the file")
	}
	if code, o, _ := do("generate", dir); code != 0 || o != "schemas_gen.go: 1 schemas\n" {
		t.Fatalf("generate: %d %q", code, o)
	}
	if code, o, _ := do("generate", dir); code != 0 || o != "schemas_gen.go: up to date\n" {
		t.Fatalf("again: %d %q", code, o)
	}
	if code, _, _ := do("generate", "-check", dir); code != 0 {
		t.Fatalf("current -check: %d", code)
	}
	if code, _, _ := do(); code != 2 {
		t.Fatalf("no command: %d", code)
	}
	if code, _, _ := do("generate", "-nope"); code != 2 {
		t.Fatalf("bad flag: %d", code)
	}
	if code, _, _ := do("generate", t.TempDir()); code != 1 {
		t.Fatalf("no schema: %d", code)
	}
}

func TestInitExitCodes(t *testing.T) {
	write := func(dir, name, content string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	const gomod = "module example.com/shop\n\ngo 1.27\n"
	for _, c := range []struct {
		name  string
		setup func(dir string)
		args  func(dir string) []string
		code  int
		say   string // a part of the line printed
		files int    // regular files in the directory afterwards
	}{
		{"ok", func(d string) { write(d, "go.mod", gomod) }, func(d string) []string { return []string{"init", d} }, 0, "wrote main.go", 5},
		{"comment after module", func(d string) { write(d, "go.mod", "module example.com/a/v2 // the shop\n\ngo 1.27\n") }, func(d string) []string { return []string{"init", d} }, 0, "wrote main.go", 5},
		{"no go.mod", func(string) {}, func(d string) []string { return []string{"init", d} }, 2, "run go mod init first", 0},
		{"main.go exists", func(d string) { write(d, "go.mod", gomod); write(d, "main.go", "package main\n") }, func(d string) []string { return []string{"init", d} }, 2, "main.go already exists", 2},
		{"z0 exists", func(d string) { write(d, "go.mod", gomod); write(d, "z0/keep", "") }, func(d string) []string { return []string{"init", d} }, 2, "z0 already exists", 2},
		{"two dirs", func(d string) {}, func(d string) []string { return []string{"init", d, d} }, 2, "usage:", 0},
		{"unreadable go.mod", func(d string) { write(d, "go.mod/x", "") }, func(d string) []string { return []string{"init", d} }, 1, "z0:", 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			c.setup(dir)
			var out, errb bytes.Buffer
			code := run(c.args(dir), &out, &errb)
			if code != c.code || !strings.Contains(out.String()+errb.String(), c.say) {
				t.Fatalf("exit %d, want %d: %q %q", code, c.code, out.String(), errb.String())
			}
			if n := countFiles(t, dir); n != c.files {
				t.Fatalf("%d files after, want %d", n, c.files)
			}
		})
	}
}

// TestInitQuotesTheModule: a module path is text from the user's go.mod; main.go keeps it inside its import string.
func TestInitQuotesTheModule(t *testing.T) {
	for _, mod := range []string{"example.com/a/v2", `a"b`, `a\b`, "a`b", `a";import"os`} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module "+mod+" // c\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		run([]string{"init", dir}, io.Discard, io.Discard) // the type listing may fail on a module that is no path; main.go is written first
		src, err := os.ReadFile(filepath.Join(dir, "main.go"))
		if err != nil {
			t.Fatalf("%q: %v", mod, err)
		}
		f, err := parser.ParseFile(token.NewFileSet(), "main.go", src, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("%q: main.go does not parse: %v", mod, err)
		}
		if got, _ := strconv.Unquote(f.Imports[1].Path.Value); got != mod+"/z0/schema" {
			t.Errorf("%q: the import is %s", mod, f.Imports[1].Path.Value)
		}
	}
}

func countFiles(t *testing.T, dir string) (n int) {
	t.Helper()
	err := filepath.WalkDir(dir, func(_ string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			n++
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// TestAFlagMistakePrintsTheUsageOnce: `z0 generate -bogus` says what is wrong and prints the usage text once, exit 2.
func TestAFlagMistakePrintsTheUsageOnce(t *testing.T) {
	var out, errb bytes.Buffer
	if code := run([]string{"generate", "-bogus"}, &out, &errb); code != 2 || strings.Count(errb.String(), "usage:") != 1 || !strings.Contains(errb.String(), "-bogus") {
		t.Fatalf("exit %d: %q", code, errb.String())
	}
}
