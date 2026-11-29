// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package migrate_test

import (
	"context"
	"crypto/rand"
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	amigrate "ariga.io/atlas/sql/migrate"
	"ariga.io/atlas/sql/postgres"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"

	"github.com/agentum-cloud/z0/internal/migrate"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/storetest"
)

// scratch makes a database of its own on the PostgreSQL of Z0_TEST_PG (the test
// is skipped when none answers), drops it with the test, and returns a handle
// and its URL.
func scratch(t *testing.T) (*sql.DB, string) {
	t.Helper()
	dsn := os.Getenv("Z0_TEST_PG")
	if dsn == "" {
		dsn = "postgres://z0:z0@127.0.0.1:5464/postgres"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	open := func(u string) (*sql.DB, error) {
		cfg, err := pgx.ParseConfig(u)
		if err != nil {
			return nil, err
		}
		d := stdlib.OpenDB(*cfg)
		return d, d.PingContext(ctx)
	}
	admin, err := open(dsn)
	if err != nil {
		storetest.NoPostgres(t, dsn, err)
	}
	t.Cleanup(func() { _ = admin.Close() })
	var b [6]byte
	_, _ = rand.Read(b[:])
	name := fmt.Sprintf("z0_test_%x", b)
	if _, err := admin.ExecContext(ctx, "CREATE DATABASE "+name); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = admin.Exec("DROP DATABASE " + name + " WITH (FORCE)") })
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	u.Path = "/" + name
	db, err := open(u.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db, u.String()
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

func TestAnIndexOnAnExistingTableIsBuiltConcurrently(t *testing.T) {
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
