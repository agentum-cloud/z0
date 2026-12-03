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

// stubExpand replaces the offline command of the policy module by one that records the spec it was given and returns a small document.
func stubExpand(t *testing.T) *[]byte {
	t.Helper()
	var got []byte
	old := expand
	expand = func(_ string, spec []byte) ([]byte, error) { got = spec; return []byte(`{"schema":1}`), nil }
	t.Cleanup(func() { expand = old })
	return &got
}

// TestInitWritesTheSeedAsTheExpansionOfTheTemplates: the seed is what the offline command printed for owner-only on the generated
// resource plus the meta template chosen (person-only by default), and the generated code holds no rule and no devNoLogin.
func TestInitWritesTheSeedAsTheExpansionOfTheTemplates(t *testing.T) {
	t.Setenv("Z0_OWNER", "ann")
	spec := stubExpand(t)
	for meta, want := range map[string]string{"": "z0/person-only", "four-eyes": "z0/four-eyes", "policy-admin": "z0/policy-admin"} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/shop\n\ngo 1.27\n\nrequire github.com/agentum-cloud/z0/contrib/policy v0.0.0\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		args := []string{"init", dir}
		if meta != "" {
			args = []string{"init", "-meta", meta, "-owner", "ann", "-owner", "bob", "-owner", "cat", dir}
		}
		var out bytes.Buffer
		if code := run(args, &out, io.Discard); code != 0 {
			t.Fatalf("%q: exit %d", meta, code)
		}
		if !strings.Contains(string(*spec), `"z0/owner-only"`) || !strings.Contains(string(*spec), want) {
			t.Errorf("%q: the spec was %s", meta, *spec)
		}
		if seed, err := os.ReadFile(filepath.Join(dir, "policy", "seed.json")); err != nil || string(seed) != "{\"schema\":1}\n" {
			t.Errorf("%q: seed %q, %v", meta, seed, err)
		}
		if _, err := os.Stat(filepath.Join(dir, "z0", "schema", "owned.go")); err == nil {
			t.Errorf("%q: init still writes owned.go", meta)
		}
		if !strings.Contains(out.String(), "a trial with no sign-in is not available until a later release") {
			t.Errorf("%q: no line about the trial: %q", meta, out.String())
		}
		if src, _ := os.ReadFile(filepath.Join(dir, "z0", "schema", "invoice.go")); strings.Contains(string(src), "Policy") || strings.Contains(string(src), "devNoLogin") {
			t.Errorf("%q: the schema holds a rule", meta)
		}
	}
}

// TestInitWritesNothingWhenTheSeedCannotBeMade: an unknown -meta (exit 2), a failing expansion (exit 1) and an existing policy directory
// (exit 2) leave the directory as it was.
func TestInitWritesNothingWhenTheSeedCannotBeMade(t *testing.T) {
	t.Setenv("Z0_OWNER", "ann")
	stubExpand(t)
	for name, c := range map[string]struct {
		args []string
		pre  func(dir string)
		code int
	}{
		"unknown meta":    {[]string{"init", "-meta", "open"}, func(string) {}, 2},
		"policy exists":   {[]string{"init"}, func(d string) { _ = os.Mkdir(filepath.Join(d, "policy"), 0o755) }, 2},
		"expand fails":    {[]string{"init"}, func(string) { expand = func(string, []byte) ([]byte, error) { return nil, io.EOF } }, 1},
		"flag after args": {[]string{"init", "-nope"}, func(string) {}, 2},
	} {
		dir := t.TempDir()
		_ = os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/shop\n\nrequire github.com/agentum-cloud/z0/contrib/policy v0.0.0\n"), 0o644)
		c.pre(dir)
		before := countFiles(t, dir)
		if code := run(append(c.args, dir), io.Discard, io.Discard); code != c.code || countFiles(t, dir) != before {
			t.Errorf("%s: exit %d, %d files (was %d)", name, code, countFiles(t, dir), before)
		}
	}
}

// TestInitRefusesAModuleThatDoesNotRequireThePolicyModule: nothing is downloaded or run, exit 2, the exact go get line, nothing written.
func TestInitRefusesAModuleThatDoesNotRequireThePolicyModule(t *testing.T) {
	t.Setenv("Z0_OWNER", "ann")
	ran := false
	old := expand
	expand = func(string, []byte) ([]byte, error) { ran = true; return nil, nil }
	t.Cleanup(func() { expand = old })
	dir := t.TempDir()
	// a comment and a longer module path that merely starts with the name do not count
	gomod := "module example.com/shop\n\n// require github.com/agentum-cloud/z0/contrib/policy v0.0.0\nrequire github.com/agentum-cloud/z0/contrib/policy-x v0.0.0\n"
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte(gomod), 0o644); err != nil {
		t.Fatal(err)
	}
	var errb bytes.Buffer
	if code := run([]string{"init", dir}, io.Discard, &errb); code != 2 || ran || countFiles(t, dir) != 1 ||
		!strings.Contains(errb.String(), "run `go get github.com/agentum-cloud/z0/contrib/policy` first") {
		t.Fatalf("exit %d, expand ran %v, %q", code, ran, errb.String())
	}
}

// TestPolicyExpandPrintsWhatTheCommandPrints: `z0 policy expand FILE` writes the bytes of the offline command and nothing else.
func TestPolicyExpandPrintsWhatTheCommandPrints(t *testing.T) {
	spec := stubExpand(t)
	mod := t.TempDir()
	if err := os.WriteFile(filepath.Join(mod, "go.mod"), []byte("module example.com/shop\n\nrequire github.com/agentum-cloud/z0/contrib/policy v0.0.0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(mod)
	file := filepath.Join(t.TempDir(), "spec.json")
	if err := os.WriteFile(file, []byte(`{"templates":[]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if code := run([]string{"policy", "expand", file}, &out, io.Discard); code != 0 || out.String() != `{"schema":1}` || string(*spec) != `{"templates":[]}` {
		t.Fatalf("exit %d, out %q, spec %q", code, out.String(), *spec)
	}
	if code := run([]string{"policy", "expand"}, io.Discard, io.Discard); code != 2 {
		t.Errorf("no file: exit %d", code)
	}
	if code := run([]string{"policy", "expand", file + ".missing"}, io.Discard, io.Discard); code != 1 {
		t.Errorf("missing file: exit %d", code)
	}
}

func TestInitExitCodes(t *testing.T) {
	t.Setenv("Z0_OWNER", "ann")
	stubExpand(t)
	write := func(dir, name, content string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	const gomod = "module example.com/shop\n\ngo 1.27\n\nrequire github.com/agentum-cloud/z0/contrib/policy v0.0.0\n"
	for _, c := range []struct {
		name  string
		setup func(dir string)
		args  func(dir string) []string
		code  int
		say   string // a part of the line printed
		files int    // regular files in the directory afterwards
	}{
		{"ok", func(d string) { write(d, "go.mod", gomod) }, func(d string) []string { return []string{"init", d} }, 0, "wrote main.go", 6},
		{"comment after module", func(d string) {
			write(d, "go.mod", "module example.com/a/v2 // the shop\n\ngo 1.27\n\nrequire github.com/agentum-cloud/z0/contrib/policy v0.0.0\n")
		}, func(d string) []string { return []string{"init", d} }, 0, "wrote main.go", 6},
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
	t.Setenv("Z0_OWNER", "ann")
	stubExpand(t)
	for _, mod := range []string{"example.com/a/v2", `a"b`, `a\b`, "a`b", `a";import"os`} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module "+mod+" // c\n\nrequire github.com/agentum-cloud/z0/contrib/policy v0.0.0\n"), 0o644); err != nil {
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
	var out, errb bytes.Buffer
	if code := run([]string{"generate", "-bogus"}, &out, &errb); code != 2 || strings.Count(errb.String(), "usage:") != 1 || !strings.Contains(errb.String(), "-bogus") {
		t.Fatalf("exit %d: %q", code, errb.String())
	}
}

// TestInitRequiresPolicyReadsRequireLinesOnly: a require line or block counts; an exclude, a replace, a retract and a comment do not.
func TestInitRequiresPolicyReadsRequireLinesOnly(t *testing.T) {
	const m = "github.com/agentum-cloud/z0/contrib/policy"
	for gomod, want := range map[string]bool{
		"module x\n\nrequire " + m + " v0.1.0\n":                                              true,
		"module x\n\nrequire (\n\tgithub.com/a/b v1.0.0\n\t" + m + " v0.1.0 // indirect\n)\n": true,
		"module x\n\nexclude (\n\t" + m + " v0.9.0\n)\n":                                      false,
		"module x\n\nreplace " + m + " => ../policy\n":                                        false,
		"module x\n\nretract " + m + " v0.1.0\n":                                              false,
		"module x\n\n// require " + m + " v0.1.0\n":                                           false,
		"module x\n\nrequire " + m + "-x v0.1.0\n":                                            false,
	} {
		file := filepath.Join(t.TempDir(), "go.mod")
		if err := os.WriteFile(file, []byte(gomod), 0o644); err != nil {
			t.Fatal(err)
		}
		if got := requiresPolicy(file); got != want {
			t.Errorf("%q: %v, want %v", gomod, got, want)
		}
	}
	t.Chdir(t.TempDir())
	if code := run([]string{"policy", "expand", "-"}, io.Discard, io.Discard); code != 2 {
		t.Errorf("policy expand in a module without the require: exit %d", code)
	}
}

// TestInitSeveralAdmins: -owner repeats; the seed names all of them, the generated main.go lists the others for the first start, and a template
// whose rule needs more admins than were named (four-eyes: 2 approvers apart from the writer = 3) is exit 2 with nothing written and the way out.
func TestInitSeveralAdmins(t *testing.T) {
	t.Setenv("Z0_OWNER", "")
	spec := stubExpand(t)
	mk := func() string {
		dir := t.TempDir()
		_ = os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/shop\n\nrequire github.com/agentum-cloud/z0/contrib/policy v0.0.0\n"), 0o644)
		return dir
	}
	for name, args := range map[string][]string{
		"one": {"-meta", "four-eyes", "-owner", "ann"}, "two": {"-meta", "four-eyes", "-owner", "ann", "-owner", "bob"},
		"env only": {"-meta", "four-eyes"}, "twice": {"-owner", "ann", "-owner", "ann"}, "bad second": {"-owner", "ann", "-owner", "b b"},
	} {
		dir := mk()
		var errb bytes.Buffer
		if code := run(append(append([]string{"init"}, args...), dir), io.Discard, &errb); code != 2 || countFiles(t, dir) != 1 {
			t.Errorf("%s: exit %d, %q, %d files", name, code, errb.String(), countFiles(t, dir))
		}
		if name == "one" && (!strings.Contains(errb.String(), "at least 3 admins") || !strings.Contains(errb.String(), "add another -owner, or use -meta person-only")) {
			t.Errorf("one: the refusal names no number or way out: %q", errb.String())
		}
	}
	t.Setenv("Z0_OWNER", "ann")
	dir := mk()
	var out bytes.Buffer
	if code := run([]string{"init", "-meta", "four-eyes", "-owner", "ann", "-owner", "bob", "-owner", "cat", dir}, &out, io.Discard); code != 0 ||
		!strings.Contains(string(*spec), `"admins":["ann","bob","cat"]`) || !strings.Contains(out.String(), "changed by: ann, bob, cat") {
		t.Fatalf("three: exit %d, spec %s, out %q", code, *spec, out.String())
	}
	if src, _ := os.ReadFile(filepath.Join(dir, "main.go")); !strings.Contains(string(src), `var admins = []string{"bob", "cat"}`) {
		t.Errorf("main.go does not list the other admins")
	} else if !strings.Contains(string(src), "the lock-out check counts %d in all") || strings.Contains(string(src), "counts this one person") {
		t.Errorf("the start line of main.go does not count every admin")
	}
	if !strings.Contains(out.String(), "the first start counts 3 in all") || strings.Contains(out.String(), "the one person") {
		t.Errorf("the init message does not say the real count of the admins: %q", out.String())
	}
	// -anyone does not lift the need: four-eyes with one owner could never start (the lock-out counts three admins), so init refuses it as it
	// refuses the one-owner case, and names the way out
	dir = mk()
	var errb bytes.Buffer
	if code := run([]string{"init", "-meta", "four-eyes", "-anyone", dir}, io.Discard, &errb); code != 2 || countFiles(t, dir) != 1 ||
		!strings.Contains(errb.String(), "at least 3 admins") || !strings.Contains(errb.String(), "-meta person-only") {
		t.Errorf("-anyone with four-eyes: exit %d, %q, %d files", code, errb.String(), countFiles(t, dir))
	}
	if code := run([]string{"init", "-meta", "person-only", "-anyone", mk()}, io.Discard, io.Discard); code != 0 {
		t.Errorf("-anyone with person-only: exit %d", code)
	}
}

// TestInitRequiresTheOwner: no owner (neither -owner nor Z0_OWNER), or one that is not a plain actor id, is exit 2 and nothing is written; -owner
// wins over Z0_OWNER; -anyone names every person in the spec and in the start line, and still needs the owner.
func TestInitRequiresTheOwner(t *testing.T) {
	t.Setenv("Z0_OWNER", "")
	spec := stubExpand(t)
	mk := func() string {
		dir := t.TempDir()
		_ = os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/shop\n\nrequire github.com/agentum-cloud/z0/contrib/policy v0.0.0\n"), 0o644)
		return dir
	}
	for name, args := range map[string][]string{"none": {"init"}, "a space": {"init", "-owner", "ann smith"}, "anyone only": {"init", "-anyone"}} {
		dir := mk()
		var errb bytes.Buffer
		if code := run(append(args, dir), io.Discard, &errb); code != 2 || !strings.Contains(errb.String(), "the owner is required") || countFiles(t, dir) != 1 {
			t.Errorf("%s: exit %d, %q, %d files", name, code, errb.String(), countFiles(t, dir))
		}
	}
	t.Setenv("Z0_OWNER", "env")
	var out bytes.Buffer
	if code := run([]string{"init", "-owner", "flag", mk()}, &out, io.Discard); code != 0 || !strings.Contains(string(*spec), `"admins":["flag"]`) {
		t.Fatalf("-owner: exit %d, spec %s", code, *spec)
	}
	out.Reset()
	if code := run([]string{"init", "-anyone", mk()}, &out, io.Discard); code != 0 || !strings.Contains(string(*spec), `"anyone":true`) || strings.Contains(string(*spec), "admins") || !strings.Contains(out.String(), "-anyone: EVERY person who signs in") {
		t.Fatalf("-anyone: exit %d, spec %s, out %q", code, *spec, out.String())
	}
}
