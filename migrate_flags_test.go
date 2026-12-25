// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestTheMigrateDirIsZ0MigrationsFromTheWorkingDirectory fixes the meaning of -dir alone: its default is z0/migrations, taken
// from the working directory, and the four migrate subcommands take it and no other command does.
//
//testhygiene:serial t.Chdir: the working directory is the process's
func TestTheMigrateDirIsZ0MigrationsFromTheWorkingDirectory(t *testing.T) {
	schemas := []Interface{Order{}}
	if code, _, errs := do(t, envOf(), schemas, "nope"); code != 2 || !strings.Contains(errs, "-dir (default z0/migrations)") {
		t.Errorf("the usage: %d %q", code, errs)
	}
	work := func(name string) string { // a working directory with a z0/migrations of one file
		root := t.TempDir()
		dir := filepath.Join(root, "z0", "migrations")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "20260101000000_"+name+".sql"), []byte("SELECT 1;\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		return root
	}
	a, b := work("a"), work("b")
	t.Chdir(a)
	if code, out, errs := do(t, envOf(), schemas, "migrate", "hash"); code != 0 || strings.TrimSpace(out) != "atlas.sum: written" {
		t.Fatalf("hash with no -dir: %d %q %s", code, out, errs)
	}
	sum := filepath.Join("z0", "migrations", "atlas.sum")
	if _, err := os.Stat(sum); err != nil {
		t.Errorf("the default directory is not z0/migrations of the working directory: %v", err)
	}
	if _, err := os.Stat(filepath.Join(b, sum)); err == nil {
		t.Error("hash wrote in another working directory")
	}
	t.Chdir(b) // relative to the working directory, not to where the process began
	if code, _, errs := do(t, envOf(), schemas, "migrate", "hash"); code != 0 {
		t.Fatalf("hash in another directory: %d %s", code, errs)
	}
	if _, err := os.Stat(filepath.Join(b, sum)); err != nil {
		t.Errorf("hash did not write in the working directory: %v", err)
	}
	other := filepath.Join(t.TempDir(), "elsewhere")
	if err := os.Mkdir(other, 0o755); err != nil {
		t.Fatal(err)
	}
	if code, _, errs := do(t, envOf(), schemas, "migrate", "hash", "-dir", other); code != 0 {
		t.Fatalf("hash -dir: %d %s", code, errs)
	}
	if _, err := os.Stat(filepath.Join(other, "atlas.sum")); err != nil {
		t.Errorf("-dir was not used: %v", err)
	}

	// the four subcommands parse -dir (the refusal that follows is the missing scratch database, not a usage error); no other command does
	for _, args := range [][]string{{"migrate", "diff", "-dir", other, "x"}, {"migrate", "lint", "-dir", other}, {"migrate", "check", "-dir", other}} {
		if code, _, errs := do(t, envOf(), schemas, args...); code != 2 || strings.Contains(errs, "usage:") || !strings.Contains(errs, "Z0_DEV_DATABASE_URL") {
			t.Errorf("%v: %d %q, want the refusal of the missing scratch database", args, code, errs)
		}
	}
	for _, args := range [][]string{{"serve", "-dir", other}, {"ddl", "-dir", other}, {"mcp", "-dir", other}} {
		if code, _, errs := do(t, envOf(), schemas, args...); code != 2 || !strings.Contains(errs, "usage:") {
			t.Errorf("%v: %d %q, want a usage error: only migrate takes -dir", args, code, errs)
		}
	}
}

// TestTheScratchDatabaseIsZ0DevDatabaseURLAlone: migrate diff, lint and check read Z0_DEV_DATABASE_URL and no other variable
// (never DATABASE_URL: they wipe the database); without it they exit 2 with a message that names it. hash needs none.
func TestTheScratchDatabaseIsZ0DevDatabaseURLAlone(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	env := envOf("DATABASE_URL", "postgres://prod.invalid/app", "Z0_TEST_PG", "postgres://prod.invalid/app")
	for _, args := range [][]string{{"migrate", "diff", "-dir", dir, "x"}, {"migrate", "lint", "-dir", dir}, {"migrate", "check", "-dir", dir}} {
		code, out, errs := do(t, env, []Interface{Order{}}, args...)
		if code != 2 || out != "" || !strings.Contains(errs, "Z0_DEV_DATABASE_URL is not set") || !strings.Contains(errs, "never DATABASE_URL") {
			t.Errorf("%v: %d %q %q", args, code, out, errs)
		}
	}
	if code, _, errs := do(t, env, []Interface{Order{}}, "migrate", "hash", "-dir", dir); code != 0 {
		t.Errorf("hash needs no database: %d %s", code, errs)
	}
}
