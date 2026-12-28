// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRun(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	src := "package shop\n\nimport \"github.com/agentum-cloud/z0\"\n\ntype A struct{ z0.Schema }\n"
	if err := os.WriteFile(filepath.Join(dir, "a.go"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	do := func(args ...string) (int, string, string) {
		var out, errb bytes.Buffer
		code := run(t.Context(), args, &out, &errb)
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

// dir/... reaches the tool: it writes the file of the module packages under dir, and refuses a seed even with -check.
func TestRunWalksModules(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	files := map[string]string{
		"go.mod":         "module example.com/shop\n",
		"app/sales/a.go": "package sales\n\nimport \"github.com/agentum-cloud/z0\"\n\ntype Order struct{ z0.Schema }\n",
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
	if code := run(t.Context(), []string{"generate", arg}, &out, &errb); code != 0 || out.String() != "schemas_gen.go: 1 schemas\n" {
		t.Fatalf("generate: %d %q %q", code, out.String(), errb.String())
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "app", "schemas_gen.go")); !strings.Contains(string(b), "sales.Order{}") || strings.Contains(string(b), "Seed") {
		t.Fatalf("file:\n%s", b)
	}
	if err := os.Mkdir(filepath.Join(dir, "app", "sales", "seed"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "app", "sales", "seed", "a.json"), []byte(`[{"name":"x"}]`), 0o644); err != nil {
		t.Fatal(err)
	}
	if code := run(t.Context(), []string{"generate", "-check", arg}, io.Discard, io.Discard); code != 1 {
		t.Fatalf("-check after a seed change: %d", code)
	}
}

// TestAFlagMistakePrintsTheUsageOnce: `z0 generate -bogus` says what is wrong and prints the usage text once, exit 2.
func TestAFlagMistakePrintsTheUsageOnce(t *testing.T) {
	t.Parallel()
	var out, errb bytes.Buffer
	if code := run(t.Context(), []string{"generate", "-bogus"}, &out, &errb); code != 2 || strings.Count(errb.String(), "usage:") != 1 || !strings.Contains(errb.String(), "-bogus") {
		t.Fatalf("exit %d: %q", code, errb.String())
	}
}
