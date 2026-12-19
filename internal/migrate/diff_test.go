// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package migrate_test

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	amigrate "ariga.io/atlas/sql/migrate"
	"ariga.io/atlas/sql/postgres"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"

	"github.com/agentum-cloud/z0/internal/migrate"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/pgtest"
)

// scratch is pgtest.Scratch with a database/sql handle: it returns the handle and the URL of a database of its own.
func scratch(t *testing.T) (*sql.DB, string) {
	t.Helper()
	u := pgtest.Scratch(t, "")
	cfg, err := pgx.ParseConfig(u)
	if err != nil {
		t.Fatal(err)
	}
	db := stdlib.OpenDB(*cfg)
	t.Cleanup(func() { _ = db.Close() })
	if err := db.PingContext(t.Context()); err != nil {
		t.Fatal(err)
	}
	return db, u
}

// sameAsRealm has Atlas inspect db and expects no difference to the Realm of rs.
func sameAsRealm(t *testing.T, db *sql.DB, rs []model.Resource) {
	t.Helper()
	drv, err := postgres.Open(db)
	if err != nil {
		t.Fatal(err)
	}
	got, err := drv.InspectSchema(context.Background(), "public", nil)
	if err != nil {
		t.Fatal(err)
	}
	realm, err := migrate.Realm(rs)
	if err != nil {
		t.Fatal(err)
	}
	changes, err := drv.SchemaDiff(got, realm.Schemas[0])
	if err != nil {
		t.Fatal(err)
	}
	if len(changes) != 0 {
		t.Errorf("the database differs from the Realm: %v", changes)
	}
}

// changed is the fixture with a required field more and the Filter of number dropped.
func changed() []model.Resource {
	rs := slices.Clone(fixture)
	o := rs[0]
	o.Fields = slices.Clone(o.Fields)
	o.Fields[0].Filter = false
	o.Fields = append(o.Fields, model.Field{Name: "note", Type: model.String})
	rs[0] = o
	return rs
}

func sqlFiles(t *testing.T, dir string) []string {
	t.Helper()
	fs, err := filepath.Glob(filepath.Join(dir, "*.sql"))
	if err != nil {
		t.Fatal(err)
	}
	return fs
}

func TestDiffThenCheck(t *testing.T) {
	t.Parallel()
	_, devURL := scratch(t)
	cfg := migrate.Config{Dir: filepath.Join(t.TempDir(), "migrations"), DevURL: devURL}
	ctx := context.Background()
	if err := os.MkdirAll(cfg.Dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := migrate.Check(ctx, cfg, fixture); err == nil || !strings.Contains(err.Error(), "run diff") {
		t.Fatalf("an empty directory reaches nothing, Check said %v", err)
	}
	file, err := migrate.Diff(ctx, cfg, fixture, "a_orders")
	if err != nil {
		t.Fatal(err)
	}
	text, err := os.ReadFile(filepath.Join(cfg.Dir, file))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(file, "_a_orders.sql") || !strings.Contains(string(text), `CREATE TABLE "orders"`) {
		t.Errorf("file %q:\n%s", file, text)
	}
	if _, err := os.Stat(filepath.Join(cfg.Dir, "atlas.sum")); err != nil {
		t.Error(err)
	}
	if err := migrate.Check(ctx, cfg, fixture); err != nil {
		t.Errorf("Check after Diff: %v", err)
	}
	// c: nothing changed, nothing written
	if again, err := migrate.Diff(ctx, cfg, fixture, "b_again"); err != nil || again != "" {
		t.Errorf("a second Diff wrote %q, %v", again, err)
	}
	if n := len(sqlFiles(t, cfg.Dir)); n != 1 {
		t.Errorf("%d files", n)
	}
}

func TestDiffWritesOnlyTheChange(t *testing.T) {
	t.Parallel()
	_, devURL := scratch(t)
	cfg := migrate.Config{Dir: filepath.Join(t.TempDir(), "migrations"), DevURL: devURL}
	ctx := context.Background()
	if _, err := migrate.Diff(ctx, cfg, fixture, "a_orders"); err != nil {
		t.Fatal(err)
	}
	file, err := migrate.Diff(ctx, cfg, changed(), "b_more")
	if err != nil || file == "" {
		t.Fatalf("%q, %v", file, err)
	}
	text, _ := os.ReadFile(filepath.Join(cfg.Dir, file))
	if strings.Contains(string(text), "CREATE TABLE") || !strings.Contains(string(text), "ADD COLUMN") || !strings.Contains(string(text), "DROP INDEX") {
		t.Errorf("the change is not only an ALTER and a DROP:\n%s", text)
	}
	if err := migrate.Check(ctx, cfg, changed()); err != nil {
		t.Error(err)
	}
	// the files, applied in order to a database of their own, make the Realm
	other, _ := scratch(t)
	for _, f := range sqlFiles(t, cfg.Dir) {
		b, _ := os.ReadFile(f)
		if _, err := other.ExecContext(ctx, string(b)); err != nil {
			t.Fatalf("%s: %v", f, err)
		}
	}
	sameAsRealm(t, other, changed())
}

func TestCheckRefusesAHandEditedFile(t *testing.T) {
	t.Parallel()
	_, devURL := scratch(t)
	cfg := migrate.Config{Dir: filepath.Join(t.TempDir(), "migrations"), DevURL: devURL}
	ctx := context.Background()
	file, err := migrate.Diff(ctx, cfg, fixture, "a_orders")
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(cfg.Dir, file)
	b, _ := os.ReadFile(p)
	if err := os.WriteFile(p, append(b, "-- edited\n"...), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := migrate.Check(ctx, cfg, fixture); err == nil || !strings.Contains(err.Error(), "checksum") {
		t.Errorf("Check said %v", err)
	}
}

func tables(t *testing.T, db *sql.DB) []string {
	t.Helper()
	rows, err := db.Query(`SELECT tablename FROM pg_tables WHERE schemaname = 'public'`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		out = append(out, s)
	}
	return out
}

func TestTheDevelopmentDatabaseIsRefusedWhenItHoldsATable(t *testing.T) {
	t.Parallel()
	db, devURL := scratch(t)
	if _, err := db.Exec(`CREATE TABLE mine (a int)`); err != nil {
		t.Fatal(err)
	}
	cfg := migrate.Config{Dir: filepath.Join(t.TempDir(), "migrations"), DevURL: devURL}
	_, err := migrate.Diff(context.Background(), cfg, fixture, "a_orders")
	if err == nil || !strings.Contains(err.Error(), "tables of its own") {
		t.Fatalf("Diff said %v", err)
	}
	if got := tables(t, db); !slices.Equal(got, []string{"mine"}) {
		t.Errorf("the database now holds %v", got)
	}
	if n := len(sqlFiles(t, cfg.Dir)); n != 0 {
		t.Errorf("%d files written", n)
	}
}

func TestABrokenFileNamesItselfAndLeavesTheDatabaseClean(t *testing.T) {
	t.Parallel()
	db, devURL := scratch(t)
	dir := t.TempDir()
	cfg := migrate.Config{Dir: dir, DevURL: devURL}
	bad := "20260101000000_bad.sql"
	if err := os.WriteFile(filepath.Join(dir, bad), []byte("CREATE TABLE half (a int);\nSELECT * FROM nowhere;\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// a valid atlas.sum of the broken file, so only the replay fails
	ld, err := amigrate.NewLocalDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	sum, err := ld.Checksum()
	if err != nil {
		t.Fatal(err)
	}
	if err := amigrate.WriteSumFile(ld, sum); err != nil {
		t.Fatal(err)
	}
	file, err := migrate.Diff(context.Background(), cfg, fixture, "a_orders")
	if err == nil || !strings.Contains(err.Error(), bad) {
		t.Fatalf("Diff said %q, %v", file, err)
	}
	if got := tables(t, db); len(got) != 0 {
		t.Errorf("the database holds %v", got)
	}
}

// fillRow inserts one row into table, each NOT NULL column given a value of its type: a table that has rows.
func fillRow(t *testing.T, db *sql.DB, table string) {
	t.Helper()
	rows, err := db.Query(`SELECT column_name, data_type FROM information_schema.columns WHERE table_schema = 'public' AND table_name = $1 AND is_nullable = 'NO'`, table)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var cols, vals []string
	for rows.Next() {
		var c, typ string
		if err := rows.Scan(&c, &typ); err != nil {
			t.Fatal(err)
		}
		v := "'1'"
		switch typ {
		case "uuid":
			v = "gen_random_uuid()"
		case "timestamp with time zone":
			v = "now()"
		case "jsonb":
			v = "'{}'"
		}
		cols, vals = append(cols, `"`+c+`"`), append(vals, v)
	}
	if _, err := db.Exec(`INSERT INTO "` + table + `" (` + strings.Join(cols, ", ") + `) VALUES (` + strings.Join(vals, ", ") + `)`); err != nil {
		t.Fatal(err)
	}
}

// D189: a NOT NULL field with a Default, added to a table that has rows, is added filled with the Default, which is then dropped, so the
// table holds the Realm (no default at rest); a NOT NULL field with no Default is still refused by a table with rows.
func TestARequiredFieldWithADefaultIsAddedToATableWithRows(t *testing.T) {
	t.Parallel()
	_, devURL := scratch(t)
	cfg := migrate.Config{Dir: filepath.Join(t.TempDir(), "migrations"), DevURL: devURL}
	ctx := context.Background()
	if _, err := migrate.Diff(ctx, cfg, fixture, "a_orders"); err != nil {
		t.Fatal(err)
	}
	more := func(fs ...model.Field) []model.Resource {
		rs := slices.Clone(fixture)
		rs[1].Fields = append(slices.Clone(rs[1].Fields), fs...)
		return rs
	}
	defaults := more(
		model.Field{Name: "kind", Type: model.String, MaxLength: 20, Default: "it's"},
		model.Field{Name: "stock", Type: model.Int, Default: 7},
		model.Field{Name: "open", Type: model.Bool, Default: true},
	)
	file, err := migrate.Diff(ctx, cfg, defaults, "b_defaults")
	if err != nil || file == "" {
		t.Fatalf("%q, %v", file, err)
	}
	text, _ := os.ReadFile(filepath.Join(cfg.Dir, file))
	if !strings.Contains(string(text), `DEFAULT 'it''s'`) || strings.Count(string(text), "DROP DEFAULT") != 3 {
		t.Errorf("the columns are not added with their default, then dropped:\n%s", text)
	}
	if err := migrate.Check(ctx, cfg, defaults); err != nil {
		t.Error(err)
	}
	other, _ := scratch(t)
	files := sqlFiles(t, cfg.Dir)
	first, _ := os.ReadFile(files[0])
	if _, err := other.ExecContext(ctx, string(first)); err != nil {
		t.Fatal(err)
	}
	fillRow(t, other, "products")
	if _, err := other.ExecContext(ctx, string(text)); err != nil {
		t.Fatalf("a table with a row: %v", err)
	}
	var kind string
	var stock int
	var open bool
	if err := other.QueryRowContext(ctx, `SELECT kind, stock, open FROM products`).Scan(&kind, &stock, &open); err != nil || kind != "it's" || stock != 7 || !open {
		t.Errorf("the row that was there: %q %d %v, %v", kind, stock, open, err)
	}
	sameAsRealm(t, other, defaults)

	required := more(append(slices.Clone(defaults[1].Fields[2:]), model.Field{Name: "must", Type: model.String, MaxLength: 20})...) // the three, and one required field with no Default
	file, err = migrate.Diff(ctx, cfg, required, "c_required")
	if err != nil || file == "" {
		t.Fatalf("%q, %v", file, err)
	}
	text, _ = os.ReadFile(filepath.Join(cfg.Dir, file))
	if _, err := other.ExecContext(ctx, string(text)); err == nil || strings.Contains(string(text), "DEFAULT") {
		t.Errorf("a required field with no Default was added to a table with rows:\n%s", text)
	}
}

func TestAnIndexOnAnExistingTableIsBuiltConcurrently(t *testing.T) {
	t.Parallel()
	_, devURL := scratch(t)
	cfg := migrate.Config{Dir: filepath.Join(t.TempDir(), "migrations"), DevURL: devURL}
	ctx := context.Background()
	first, err := migrate.Diff(ctx, cfg, changed(), "a_orders") // no index on field 0 yet
	if err != nil {
		t.Fatal(err)
	}
	if text, _ := os.ReadFile(filepath.Join(cfg.Dir, first)); strings.Contains(string(text), "CONCURRENTLY") || strings.Contains(string(text), "txmode") {
		t.Errorf("the indexes of a new table are plain, in a file that runs in a transaction:\n%s", text)
	}
	file, err := migrate.Diff(ctx, cfg, fixture, "b_filter") // the Filter comes back: an index on a table that exists
	if err != nil || file == "" {
		t.Fatalf("%q, %v", file, err)
	}
	text, _ := os.ReadFile(filepath.Join(cfg.Dir, file))
	if !strings.Contains(string(text), "CREATE INDEX CONCURRENTLY") || !strings.Contains(string(text), "-- atlas:txmode none") {
		t.Errorf("the index of an existing table must be concurrent, outside a transaction:\n%s", text)
	}
	if err := migrate.Check(ctx, cfg, fixture); err != nil { // the file replays with the directive
		t.Error(err)
	}
}
