// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package migrate_test

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ariga.io/atlas/sql/postgres"

	"github.com/agentum-cloud/z0/internal/migrate"
)

// downDir writes the files (name, SQL; in order) into a directory, blesses it with Hash and returns the Config over a scratch database.
func downDir(t *testing.T, files ...string) (migrate.Config, *sql.DB) {
	t.Helper()
	db, url := scratch(t)
	dir := t.TempDir()
	for i := 0; i < len(files); i += 2 {
		if err := os.WriteFile(filepath.Join(dir, files[i]), []byte(files[i+1]), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := migrate.Hash(dir); err != nil {
		t.Fatal(err)
	}
	return migrate.Config{Dir: dir, DevURL: url}, db
}

const (
	createT = "CREATE TABLE t (id uuid PRIMARY KEY);\n"
	addNote = "ALTER TABLE t ADD COLUMN note text;\n"
	addIdx  = "CREATE INDEX t_id_idx ON t (id);\n"
)

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestDownTheUndoOfATableIsRefusedUntilAllowed: a dropped table loses data, so nothing is written without the flag; with it the
// statement carries its mark.
func TestDownTheUndoOfATableIsRefusedUntilAllowed(t *testing.T) {
	t.Parallel()
	cfg, _ := downDir(t, "20261201000000_a.sql", createT)
	path, found, err := migrate.Down(context.Background(), cfg, "back", 1, false)
	if err != nil || path != "" || len(found) != 1 || !strings.Contains(found[0].Text, "DS102") {
		t.Fatalf("refused: %q %v %v", path, found, err)
	}
	if _, err := os.Stat(filepath.Join(cfg.Dir, "down")); err == nil {
		t.Fatal("a refused undo wrote something")
	}
	path, found, err = migrate.Down(context.Background(), cfg, "back", 1, true)
	if err != nil || len(found) != 0 || !strings.HasSuffix(path, "_back.down.sql") || filepath.Dir(path) != filepath.Join(cfg.Dir, "down") {
		t.Fatalf("allowed: %q %v %v", path, found, err)
	}
	text := readFile(t, path)
	mark := strings.Index(text, "-- DESTRUCTIVE: DS102")
	drop := strings.Index(text, "DROP TABLE")
	if mark < 0 || drop < mark || !strings.Contains(text, "-- undoes: 20261201000000_a.sql") {
		t.Errorf("the file:\n%s", text)
	}
}

// TestDownTheUndoOfAColumnIsDestructive: the data in an added nullable column is lost by dropping it.
func TestDownTheUndoOfAColumnIsDestructive(t *testing.T) {
	t.Parallel()
	cfg, _ := downDir(t, "20261201000000_a.sql", createT, "20261201000001_b.sql", addNote)
	_, found, err := migrate.Down(context.Background(), cfg, "back", 1, false)
	if err != nil || len(found) != 1 || !strings.Contains(found[0].Text, "DS103") {
		t.Fatalf("found %v %v", found, err)
	}
}

// TestDownTheUndoOfAnIndexIsWrittenWithoutTheFlag: dropping an index loses no data.
func TestDownTheUndoOfAnIndexIsWrittenWithoutTheFlag(t *testing.T) {
	t.Parallel()
	cfg, _ := downDir(t, "20261201000000_a.sql", createT, "20261201000001_b.sql", addIdx)
	path, found, err := migrate.Down(context.Background(), cfg, "back", 1, false)
	if err != nil || len(found) != 0 || path == "" {
		t.Fatalf("%q %v %v", path, found, err)
	}
	if text := readFile(t, path); !strings.Contains(text, `DROP INDEX "t_id_idx"`) || strings.Contains(text, "DESTRUCTIVE") {
		t.Errorf("the file:\n%s", text)
	}
}

// TestDownTwoFilesAtOnce: -n 2 goes back over both, and names them newest first.
func TestDownTwoFilesAtOnce(t *testing.T) {
	t.Parallel()
	cfg, _ := downDir(t, "20261201000000_a.sql", createT, "20261201000001_b.sql", addNote, "20261201000002_c.sql", addIdx)
	path, _, err := migrate.Down(context.Background(), cfg, "back", 2, true)
	if err != nil {
		t.Fatal(err)
	}
	text := readFile(t, path)
	if !strings.Contains(text, "-- undoes: 20261201000002_c.sql, 20261201000001_b.sql\n") || !strings.Contains(text, "DROP COLUMN") || !strings.Contains(text, "DROP INDEX") || strings.Contains(text, "DROP TABLE") {
		t.Errorf("the file:\n%s", text)
	}
}

// TestDownLeavesTheDirectoryAndTheDevelopmentDatabaseAsFound: the files, atlas.sum and the hash check are unchanged, and the
// development database holds no table afterwards.
func TestDownLeavesTheDirectoryAndTheDevelopmentDatabaseAsFound(t *testing.T) {
	t.Parallel()
	cfg, db := downDir(t, "20261201000000_a.sql", createT, "20261201000001_b.sql", addNote)
	before := map[string]string{}
	for _, n := range []string{"20261201000000_a.sql", "20261201000001_b.sql", "atlas.sum"} {
		before[n] = readFile(t, filepath.Join(cfg.Dir, n))
	}
	if _, _, err := migrate.Down(context.Background(), cfg, "back", 1, true); err != nil {
		t.Fatal(err)
	}
	for n, want := range before {
		if got := readFile(t, filepath.Join(cfg.Dir, n)); got != want {
			t.Errorf("%s changed", n)
		}
	}
	if err := migrate.Check(context.Background(), cfg, nil); err != nil && strings.Contains(err.Error(), "checksum") {
		t.Errorf("the hash: %v", err)
	}
	var n int
	if err := db.QueryRow(`SELECT count(*) FROM information_schema.tables WHERE table_schema = 'public'`).Scan(&n); err != nil || n != 0 {
		t.Errorf("the development database holds %d tables (%v)", n, err)
	}
}

// TestDownApplyingTheFileGoesBack: the file applied to a database at the state of all files gives the state of the files before the
// undone one.
func TestDownApplyingTheFileGoesBack(t *testing.T) {
	t.Parallel()
	cfg, _ := downDir(t, "20261201000000_a.sql", createT, "20261201000001_b.sql", addNote, "20261201000002_c.sql", addIdx)
	path, _, err := migrate.Down(context.Background(), cfg, "back", 2, true)
	if err != nil {
		t.Fatal(err)
	}
	full, _ := scratch(t)
	want, _ := scratch(t)
	for _, q := range []string{createT, addNote, addIdx, readFile(t, path)} {
		if _, err := full.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := want.Exec(createT); err != nil {
		t.Fatal(err)
	}
	a, err := postgres.Open(full)
	if err != nil {
		t.Fatal(err)
	}
	b, err := postgres.Open(want)
	if err != nil {
		t.Fatal(err)
	}
	sa, err := a.InspectSchema(context.Background(), "public", nil)
	if err != nil {
		t.Fatal(err)
	}
	sb, err := b.InspectSchema(context.Background(), "public", nil)
	if err != nil {
		t.Fatal(err)
	}
	if ch, err := a.SchemaDiff(sa, sb); err != nil || len(ch) != 0 {
		t.Errorf("the states differ: %v %v", ch, err)
	}
}

// TestDownRefusesAWrongCount: -n 0 and -n above the number of files are setup errors, as is a directory whose atlas.sum is wrong.
func TestDownRefusesAWrongCount(t *testing.T) {
	t.Parallel()
	cfg, _ := downDir(t, "20261201000000_a.sql", createT)
	for _, n := range []int{0, -1, 2} {
		if _, _, err := migrate.Down(context.Background(), cfg, "back", n, true); !errors.Is(err, migrate.ErrSetup) {
			t.Errorf("-n %d: %v", n, err)
		}
	}
	if err := os.WriteFile(filepath.Join(cfg.Dir, "20261201000001_x.sql"), []byte(addNote), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := migrate.Down(context.Background(), cfg, "back", 1, true); !errors.Is(err, migrate.ErrSetup) {
		t.Errorf("a file atlas.sum does not know: %v", err)
	}
}

// TestDownNoChangeAtlasSeesIsAnError: a file that changes no table, or only what Atlas does not inspect (a trigger, a grant, a
// sequence, a domain, an extension), is not "no changes" at exit 0: the operator would believe it is undone.
func TestDownNoChangeAtlasSeesIsAnError(t *testing.T) {
	t.Parallel()
	for what, up := range map[string]string{
		"select":    "SELECT 1;\n",
		"trigger":   "CREATE TRIGGER tg BEFORE INSERT ON t FOR EACH ROW EXECUTE FUNCTION tf();\n",
		"grant":     "GRANT SELECT ON t TO PUBLIC;\n",
		"sequence":  "CREATE SEQUENCE sq;\n",
		"domain":    "CREATE DOMAIN dm AS text;\n",
		"extension": "CREATE EXTENSION IF NOT EXISTS pgcrypto;\n",
		"policy":    "CREATE POLICY pl ON t USING (true);\n",
	} {
		t.Run(what, func(t *testing.T) {
			cfg, _ := downDir(t, "20261201000000_a.sql", createT+"CREATE FUNCTION tf() RETURNS trigger LANGUAGE plpgsql AS 'BEGIN RETURN NEW; END';\n", "20261201000001_b.sql", up)
			path, found, err := migrate.Down(context.Background(), cfg, "back", 1, true)
			if err == nil || !strings.Contains(err.Error(), "Atlas has no statement") || errors.Is(err, migrate.ErrSetup) || path != "" || len(found) != 0 {
				t.Fatalf("%q %v %v", path, found, err)
			}
			if _, err := os.Stat(filepath.Join(cfg.Dir, "down")); err == nil {
				t.Error("a refused undo wrote something")
			}
		})
	}
}

// TestDownEveryTypeChangeIsMarked: Atlas's analyzers see no type change, so Down marks each one and refuses it without the flag:
// the undo of a widening is a narrowing that rounds (numeric), rejects (bigint, varchar) or reinterprets (timestamp) the data.
func TestDownEveryTypeChangeIsMarked(t *testing.T) {
	t.Parallel()
	for _, c := range [][2]string{{"numeric(12,4)", "numeric(20,8)"}, {"integer", "bigint"}, {"varchar(10)", "varchar(255)"}, {"timestamp", "timestamptz"}} {
		t.Run(c[0]+" to "+c[1], func(t *testing.T) {
			cfg, _ := downDir(t, "20261201000000_a.sql", "CREATE TABLE t (id uuid PRIMARY KEY, v "+c[0]+");\n",
				"20261201000001_b.sql", "ALTER TABLE t ALTER COLUMN v TYPE "+c[1]+";\n")
			path, found, err := migrate.Down(context.Background(), cfg, "back", 1, false)
			if err != nil || path != "" || len(found) != 1 || !strings.Contains(found[0].Text, "TC101") {
				t.Fatalf("refused: %q %v %v", path, found, err)
			}
			path, _, err = migrate.Down(context.Background(), cfg, "back", 1, true)
			if err != nil {
				t.Fatal(err)
			}
			text := readFile(t, path)
			if _, after, ok := strings.Cut(text, "-- DESTRUCTIVE: TC101 "); !ok || !strings.HasPrefix(after[strings.Index(after, "\n")+1:], "ALTER TABLE") {
				t.Errorf("the mark is not directly above its statement:\n%s", text)
			}
		})
	}
}

// TestDownMarksSitOnTheirOwnStatements: the analyzers report by kind (drop, then may-fail), not by line; the marks must still land
// on the statement each is about.
func TestDownMarksSitOnTheirOwnStatements(t *testing.T) {
	t.Parallel()
	cfg, _ := downDir(t, "20261201000000_a.sql", "CREATE TABLE t (id uuid PRIMARY KEY, n text NOT NULL, CONSTRAINT t_n_key UNIQUE (n));\n",
		"20261201000001_b.sql", "ALTER TABLE t ALTER COLUMN n DROP NOT NULL;\nCREATE TABLE u (id uuid PRIMARY KEY);\nALTER TABLE t ADD COLUMN z text;\nALTER TABLE t DROP CONSTRAINT t_n_key;\n")
	path, _, err := migrate.Down(context.Background(), cfg, "back", 1, true)
	if err != nil {
		t.Fatal(err)
	}
	// the planner joins the three changes of t into one ALTER TABLE: three marks above it, then the one DROP TABLE has its own
	want := map[string]string{"DS102": "DROP TABLE", "DS103": "ALTER TABLE", "MF101": "ALTER TABLE", "MF104": "ALTER TABLE"}
	lines := strings.Split(readFile(t, path), "\n")
	seen := 0
	for i, l := range lines {
		code, ok := strings.CutPrefix(l, "-- DESTRUCTIVE: ")
		if !ok {
			continue
		}
		seen++
		code = code[:5]
		j := i + 1
		for strings.HasPrefix(lines[j], "-- DESTRUCTIVE: ") {
			j++
		}
		if !strings.HasPrefix(lines[j], want[code]) {
			t.Errorf("the mark %s is above %q, want %s:\n%s", code, lines[j], want[code], strings.Join(lines, "\n"))
		}
	}
	if seen != 4 {
		t.Errorf("%d marks, want 4:\n%s", seen, strings.Join(lines, "\n"))
	}
}

// TestDownDoesNotOverwrite: a second undo in the same second under the same name is an error, and the first file is as it was.
func TestDownDoesNotOverwrite(t *testing.T) {
	t.Parallel()
	cfg, _ := downDir(t, "20261201000000_a.sql", createT, "20261201000001_b.sql", addIdx)
	down := filepath.Join(cfg.Dir, "down")
	if err := os.MkdirAll(down, 0o755); err != nil {
		t.Fatal(err)
	}
	var made []string
	for s := range 4 { // every second the run can fall in
		p := filepath.Join(down, time.Now().UTC().Add(time.Duration(s)*time.Second).Format("20060102150405")+"_back.down.sql")
		made = append(made, p)
		if err := os.WriteFile(p, []byte("mine"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if path, _, err := migrate.Down(context.Background(), cfg, "back", 1, true); err == nil || !strings.Contains(err.Error(), "_back.down.sql exists") {
		t.Fatalf("%q %v", path, err)
	}
	for _, p := range made {
		if readFile(t, p) != "mine" {
			t.Errorf("%s was overwritten", p)
		}
	}
}

// TestDownRefusesWhatAtlasCannotUndo: a view, a function, an enum value and data are not in the plan, so no file is written that looks
// complete: it is an error (exit 1), not a header with no statement or `no changes`.
func TestDownRefusesWhatAtlasCannotUndo(t *testing.T) {
	t.Parallel()
	for what, up := range map[string]string{
		"enum value": "ALTER TYPE e ADD VALUE 'c';\n",
		"view":       "CREATE VIEW v AS SELECT 1 AS x;\n",
		"function":   "CREATE FUNCTION f() RETURNS int LANGUAGE sql AS 'SELECT 1';\n",
		"data":       "INSERT INTO t (id) VALUES (gen_random_uuid());\n",
		"with":       "WITH x AS (SELECT 1) UPDATE t SET id = id;\n",
		"do":         "DO $$ BEGIN PERFORM 1; END $$;\n",
		"temp view":  "CREATE TEMP VIEW tv AS SELECT 1 AS x;\n",
	} {
		t.Run(what, func(t *testing.T) {
			cfg, _ := downDir(t, "20261201000000_a.sql", "CREATE TYPE e AS ENUM ('a','b');\n"+createT, "20261201000001_b.sql", up)
			path, found, err := migrate.Down(context.Background(), cfg, "back", 1, true)
			if err == nil || errors.Is(err, migrate.ErrSetup) || !strings.Contains(err.Error(), "cannot undo 20261201000001_b.sql") || path != "" || len(found) != 0 {
				t.Fatalf("%q %v %v", path, found, err)
			}
			if _, err := os.Stat(filepath.Join(cfg.Dir, "down")); err == nil {
				t.Error("a refused undo wrote something")
			}
		})
	}
}
