// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestMigrateDownWritesTheWayBack runs the command over the directory two diffs made: the undo of the second (a table back) is written;
// the undo of both drops tables, so it is exit 1 and writes nothing until -allow-destructive.
func TestMigrateDownWritesTheWayBack(t *testing.T) {
	t.Parallel()
	dev := scratch(t)
	dir := filepath.Join(t.TempDir(), "migrations")
	g := envOf("Z0_DEV_DATABASE_URL", dev)
	if code, _, errs := do(t, g, []Interface{Order{}, Product{}}, "migrate", "diff", "-dir", dir, "a_create"); code != 0 {
		t.Fatalf("diff: %d %s", code, errs)
	}
	one := []Interface{Order{}}
	if code, _, errs := do(t, g, one, "migrate", "diff", "-dir", dir, "b_drop"); code != 0 {
		t.Fatalf("diff drop: %d %s", code, errs)
	}
	code, out, errs := do(t, g, one, "migrate", "down", "-dir", dir, "back")
	if code != 0 || !strings.HasSuffix(strings.TrimSpace(out), "_back.down.sql") || !strings.Contains(readSQL(t, filepath.Join(dir, "down"))[filepath.Base(strings.TrimSpace(out))], "CREATE TABLE") {
		t.Fatalf("down: %d %q %s", code, out, errs)
	}
	code, out, errs = do(t, g, one, "migrate", "down", "-dir", dir, "-n", "2", "both")
	if code != 1 || out != "" || !strings.Contains(errs, "DS102") {
		t.Errorf("down of both: %d %q %s", code, out, errs)
	}
	if files, _ := filepath.Glob(filepath.Join(dir, "down", "*_both.down.sql")); len(files) != 0 {
		t.Errorf("a refused undo wrote %v", files)
	}
	code, out, errs = do(t, g, one, "migrate", "down", "-dir", dir, "-n", "2", "-allow-destructive", "both")
	if code != 0 {
		t.Fatalf("down of both, allowed: %d %q %s", code, out, errs)
	}
	b, err := os.ReadFile(strings.TrimSpace(out))
	if err != nil || !strings.Contains(string(b), "-- DESTRUCTIVE: DS102") {
		t.Errorf("the file: %v\n%s", err, b)
	}
	// every app has the flow handler, so the first file holds the view of the outbox: the undo drops it before the table it reads
	if v, tbl := strings.Index(string(b), "DROP VIEW IF EXISTS outbox_messages"), strings.Index(string(b), `DROP TABLE "z0_outbox"`); v < 0 || tbl < v {
		t.Errorf("the undo of the first file does not drop the view before the outbox:\n%s", b)
	}
	for _, n := range []string{"0", "-1", "3"} { // a real directory, so the exit 2 is the -n
		if code, _, errs := do(t, g, one, "migrate", "down", "-dir", dir, "-n", n, "x"); code != 2 {
			t.Errorf("-n %s: %d %s", n, code, errs)
		}
	}
	if code, _, errs := do(t, g, one, "migrate", "check", "-dir", dir); code != 0 {
		t.Errorf("check after down: %d %s", code, errs)
	}
}
