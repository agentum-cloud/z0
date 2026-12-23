// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"go/format"
	"go/parser"
	"go/token"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/pgtest"
)

// TestMain drops the databases of pgtest's pool when the tests end.
func TestMain(m *testing.M) { os.Exit(pgtest.Run(m)) }

func TestRun(t *testing.T) {
	t.Parallel()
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

// dir/... reaches the tool: it writes the file of the module packages under dir, with Seed, and -check sees a seed file change.
func TestRunWalksModules(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	files := map[string]string{
		"go.mod":                "module example.com/shop\n",
		"app/sales/a.go":        "package sales\n\nimport \"github.com/agentum-cloud/z0\"\n\ntype Order struct{ z0.Schema }\n",
		"app/sales/seed/a.json": "[]",
	}
	for name, src := range files {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	arg := filepath.Join(dir, "app") + "/..."
	var out, errb bytes.Buffer
	if code := run([]string{"generate", arg}, &out, &errb); code != 0 || out.String() != "schemas_gen.go: 1 schemas\n" {
		t.Fatalf("generate: %d %q %q", code, out.String(), errb.String())
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "app", "schemas_gen.go")); !strings.Contains(string(b), "sales.Order{}") || !strings.Contains(string(b), `// "sales/seed/a.json"`) {
		t.Fatalf("file:\n%s", b)
	}
	if err := os.WriteFile(filepath.Join(dir, "app", "sales", "seed", "a.json"), []byte(`[{"name":"x"}]`), 0o644); err != nil {
		t.Fatal(err)
	}
	if code := run([]string{"generate", "-check", arg}, io.Discard, io.Discard); code != 1 {
		t.Fatalf("-check after a seed change: %d", code)
	}
}

// TestInitSaysHowToTurnTheTrialLoginOn: init says that a request is refused until there is a sign-in, how to turn the trial login on and
// that it is for a trial only; the policy is the one table of policy/seed.json, none in the schema; the Go files are as gofmt writes them.
func TestInitSaysHowToTurnTheTrialLoginOn(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/shop\n\ngo 1.27\n\nrequire github.com/agentum-cloud/z0 v0.0.0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if code := run([]string{"init", dir}, &out, io.Discard); code != 0 {
		t.Fatalf("exit %d", code)
	}
	for _, want := range []string{"every request is refused until there is a sign-in", "For a TRIAL only", "DEV_LOGIN=1 go run .", "go run . init --owner ann"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("init does not say %q: %q", want, out.String())
		}
	}
	for _, name := range []string{"main.go", "dev.go", "z0/schema/invoice.go"} {
		src, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		if want, err := format.Source(src); err != nil || !bytes.Equal(want, src) {
			t.Errorf("%s is not as gofmt writes it (%v)", name, err)
		}
	}
	if src, _ := os.ReadFile(filepath.Join(dir, "z0", "schema", "invoice.go")); strings.Contains(string(src), "Policy") {
		t.Error("the schema holds a rule")
	}
}

// TestInitWritesNothingWhenItCannotStart: an existing z0 directory and an unknown flag (each exit 2) leave the directory as it was.
func TestInitWritesNothingWhenItCannotStart(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		args []string
		pre  func(dir string)
		code int
	}{
		"z0 exists":        {[]string{"init"}, func(d string) { _ = os.Mkdir(filepath.Join(d, "z0"), 0o755) }, 2},
		"policy exists":    {[]string{"init"}, func(d string) { _ = os.Mkdir(filepath.Join(d, "policy"), 0o755) }, 2},
		"dev.go exists":    {[]string{"init"}, func(d string) { _ = os.WriteFile(filepath.Join(d, "dev.go"), nil, 0o644) }, 2},
		"AGENTS.md exists": {[]string{"init"}, func(d string) { _ = os.WriteFile(filepath.Join(d, "AGENTS.md"), nil, 0o644) }, 2},
		"flag after args":  {[]string{"init", "-nope"}, func(string) {}, 2},
		"old meta flag":    {[]string{"init", "-meta", "person-only"}, func(string) {}, 2},
		"old owner flag":   {[]string{"init", "-owner", "ann"}, func(string) {}, 2},
	} {
		dir := t.TempDir()
		_ = os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/shop\n\nrequire github.com/agentum-cloud/z0 v0.0.0\n"), 0o644)
		c.pre(dir)
		before := countFiles(t, dir)
		if code := run(append(c.args, dir), io.Discard, io.Discard); code != c.code || countFiles(t, dir) != before {
			t.Errorf("%s: exit %d, %d files (was %d)", name, code, countFiles(t, dir), before)
		}
	}
}

func TestInitExitCodes(t *testing.T) {
	t.Parallel()
	write := func(dir, name, content string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	const gomod = "module example.com/shop\n\ngo 1.27\n\nrequire github.com/agentum-cloud/z0 v0.0.0\n"
	for _, c := range []struct {
		name  string
		setup func(dir string)
		args  func(dir string) []string
		code  int
		say   string // a part of the line printed
		files int    // regular files in the directory afterwards
	}{
		{"ok", func(d string) { write(d, "go.mod", gomod) }, func(d string) []string { return []string{"init", d} }, 0, "wrote main.go", 8},
		{"comment after module", func(d string) {
			write(d, "go.mod", "module example.com/a/v2 // the shop\n\ngo 1.27\n\nrequire github.com/agentum-cloud/z0 v0.0.0\n")
		}, func(d string) []string { return []string{"init", d} }, 0, "wrote main.go", 8},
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
	t.Parallel()
	for _, mod := range []string{"example.com/a/v2", `a"b`, `a\b`, "a`b", `a";import"os`} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module "+mod+" // c\n\nrequire github.com/agentum-cloud/z0 v0.0.0\n"), 0o644); err != nil {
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
		if got, _ := strconv.Unquote(f.Imports[len(f.Imports)-1].Path.Value); got != mod+"/z0/schema" {
			t.Errorf("%q: the import is %s", mod, f.Imports[len(f.Imports)-1].Path.Value)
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
	t.Parallel()
	var out, errb bytes.Buffer
	if code := run([]string{"generate", "-bogus"}, &out, &errb); code != 2 || strings.Count(errb.String(), "usage:") != 1 || !strings.Contains(errb.String(), "-bogus") {
		t.Fatalf("exit %d: %q", code, errb.String())
	}
}
