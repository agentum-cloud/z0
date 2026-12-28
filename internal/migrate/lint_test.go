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
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"

	"github.com/agentum-cloud/z0/internal/migrate"
)

// addFile writes a migration file by hand into the directory and re-signs it.
func addFile(t *testing.T, dir, name, text string) {
	t.Helper()
	d, err := amigrate.NewLocalDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.WriteFile(name, []byte(text)); err != nil {
		t.Fatal(err)
	}
	sum, err := d.Checksum()
	if err != nil {
		t.Fatal(err)
	}
	if err := amigrate.WriteSumFile(d, sum); err != nil {
		t.Fatal(err)
	}
}

func codes(ds []migrate.Diagnostic) []string {
	var out []string
	for _, d := range ds {
		out = append(out, d.File+":"+d.Code)
	}
	return out
}

func TestLintFindsWhatAtlasFinds(t *testing.T) {
	t.Parallel()
	dev, devURL := scratch(t)
	cfg := migrate.Config{Dir: filepath.Join(t.TempDir(), "migrations"), DevURL: devURL}
	ctx := context.Background()
	if _, err := migrate.Diff(ctx, cfg, fixture, "a_orders"); err != nil {
		t.Fatal(err)
	}
	// c: the file Diff writes has nothing to say
	if ds, err := migrate.Lint(ctx, cfg, 0); err != nil || len(ds) != 0 {
		t.Fatalf("Lint of the file of Diff: %v, %v", ds, err)
	}
	addFile(t, cfg.Dir, "30000101000000_drop.sql", "-- drop\nALTER TABLE \"orders\" DROP COLUMN \"phone\";\n")
	addFile(t, cfg.Dir, "30000102000000_add.sql", "ALTER TABLE \"products\" ADD COLUMN \"color\" text NOT NULL;\n")
	// a, b: all files
	ds, err := migrate.Lint(ctx, cfg, 0)
	if err != nil {
		t.Fatal(err)
	}
	got := codes(ds)
	if !slices.Contains(got, "30000101000000_drop.sql:DS103") || !slices.Contains(got, "30000102000000_add.sql:MF103") || len(got) != 2 {
		t.Errorf("diagnostics %v", ds)
	}
	if ds[0].Line != 2 {
		t.Errorf("the drop is on line 2 of its file, Lint said %d", ds[0].Line)
	}
	// only the latest file is analyzed, the earlier one still builds the state
	ds, err = migrate.Lint(ctx, cfg, 1)
	if err != nil || !slices.Equal(codes(ds), []string{"30000102000000_add.sql:MF103"}) {
		t.Errorf("the latest file alone: %v, %v", ds, err)
	}
	// e: the development database is clean afterward
	if got := tables(t, dev); len(got) != 0 {
		t.Errorf("the development database holds %v", got)
	}
}

func TestLintRefusesAHandEditedFileAndAnUncleanDatabase(t *testing.T) {
	t.Parallel()
	dev, devURL := scratch(t)
	cfg := migrate.Config{Dir: filepath.Join(t.TempDir(), "migrations"), DevURL: devURL}
	ctx := context.Background()
	file, err := migrate.Diff(ctx, cfg, fixture, "a_orders")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := dev.Exec(`CREATE TABLE mine (a int)`); err != nil {
		t.Fatal(err)
	}
	if _, err := migrate.Lint(ctx, cfg, 0); err == nil || !strings.Contains(err.Error(), "tables of its own") {
		t.Errorf("Lint said %v", err)
	}
	if got := tables(t, dev); !slices.Equal(got, []string{"mine"}) {
		t.Errorf("the database now holds %v", got)
	}
	// d: a failing statement leaves the database clean too
	if _, err := dev.Exec(`DROP TABLE mine`); err != nil {
		t.Fatal(err)
	}
	addFile(t, cfg.Dir, "30000101000000_bad.sql", "ALTER TABLE \"nothing\" DROP COLUMN \"x\";\n")
	if _, err := migrate.Lint(ctx, cfg, 0); err == nil || !strings.Contains(err.Error(), "30000101000000_bad.sql") {
		t.Errorf("Lint said %v", err)
	}
	if got := tables(t, dev); len(got) != 0 {
		t.Errorf("after the error the database holds %v", got)
	}
	p := filepath.Join(cfg.Dir, file)
	b, _ := os.ReadFile(p)
	if err := os.WriteFile(p, append(b, "-- edited\n"...), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := migrate.Lint(ctx, cfg, 0); err == nil || !strings.Contains(err.Error(), "checksum") {
		t.Errorf("Lint said %v", err)
	}
}

// A file that writes a rule is a finding of lint and an error of check, by its line, and before anything is replayed: this one could not run on tables with no row.
func TestAMigrationThatWritesARuleIsNoMigration(t *testing.T) {
	t.Parallel()
	_, devURL := scratch(t)
	cfg := migrate.Config{Dir: filepath.Join(t.TempDir(), "migrations"), DevURL: devURL}
	ctx := context.Background()
	if _, err := migrate.Diff(ctx, cfg, fixture, "a_orders"); err != nil {
		t.Fatal(err)
	}
	addFile(t, cfg.Dir, "30000101000000_rule.sql", "-- open\nUPDATE decisions SET name = 'x';\n")
	addFile(t, cfg.Dir, "30000102000000_drop.sql", "ALTER TABLE \"orders\" DROP COLUMN \"phone\";\n")
	ds, err := migrate.Lint(ctx, cfg, 0)
	if err != nil || len(ds) != 1 || ds[0].File != "30000101000000_rule.sql" || ds[0].Line != 2 || !strings.Contains(ds[0].Text, "UPDATE on decisions") {
		t.Errorf("Lint: %+v, %v", ds, err)
	}
	if err := migrate.Check(ctx, cfg, fixture); err == nil || !strings.Contains(err.Error(), "30000101000000_rule.sql:2 UPDATE on decisions") || !strings.HasSuffix(err.Error(), "\n"+migrate.WayOut) {
		t.Errorf("Check: %v", err)
	}
	// taken out of the file, as the refusal says of one that is applied everywhere, it is in nobody's way
	addFile(t, cfg.Dir, "30000101000000_rule.sql", "-- open\n")
	if ds, err := migrate.Lint(ctx, cfg, 2); err != nil || !slices.Equal(codes(ds), []string{"30000102000000_drop.sql:DS103"}) {
		t.Errorf("Lint without the statement: %+v, %v", ds, err)
	}
}

// ddlDB is a scratch database made from DDL(fixture).
func ddlDB(t *testing.T) (*sql.DB, string) {
	t.Helper()
	db, u := scratch(t)
	ddl, err := migrate.DDL(fixture)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ddl); err != nil {
		t.Fatal(err)
	}
	return db, u
}

// readOnly opens the database at u so that every statement of it must be a read.
func readOnly(t *testing.T, u string) *sql.DB {
	t.Helper()
	cfg, err := pgx.ParseConfig(u)
	if err != nil {
		t.Fatal(err)
	}
	cfg.RuntimeParams["default_transaction_read_only"] = "on"
	db := stdlib.OpenDB(*cfg)
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.Exec(`CREATE TABLE nope (a int)`); err == nil {
		t.Fatal("the connection is not read-only")
	}
	return db
}

func TestDriftOfADatabaseMadeFromTheDDLIsEmpty(t *testing.T) {
	t.Parallel()
	_, u := ddlDB(t)
	// i: a read-only connection is enough
	got, err := migrate.Drift(context.Background(), readOnly(t, u), fixture)
	if err != nil || len(got) != 0 {
		t.Errorf("%v, %v", got, err)
	}
}

func TestDriftNamesWhatDiffers(t *testing.T) {
	t.Parallel()
	db, u := ddlDB(t)
	for _, s := range []string{
		`ALTER TABLE orders DROP COLUMN phone`,
		`ALTER TABLE orders ALTER COLUMN total TYPE text`,
		`ALTER TABLE orders ALTER COLUMN paid SET NOT NULL`,
		`ALTER TABLE orders ALTER COLUMN number DROP NOT NULL`,
		`ALTER TABLE orders ADD COLUMN extra int`,
		`DROP INDEX orders_number_created_at_id_idx`,
		`DROP TABLE products`,
		`CREATE TABLE app_owned (a int)`, // h
	} {
		if _, err := db.Exec(s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	got, err := migrate.Drift(context.Background(), readOnly(t, u), fixture)
	if err != nil {
		t.Fatal(err)
	}
	var texts []string
	kinds := map[migrate.Kind]string{}
	for _, d := range got {
		texts = append(texts, d.Text)
		kinds[d.Kind] += d.Table + "." + d.Name + " "
	}
	all := strings.Join(texts, "\n")
	for k, want := range map[migrate.Kind]string{migrate.ColumnMissing: "orders.phone", migrate.ColumnType: "orders.total", migrate.ColumnNotNull: "orders.paid", migrate.ColumnNullable: "orders.number",
		migrate.ColumnExtra: "orders.extra", migrate.IndexMissing: "orders.orders_number_created_at_id_idx", migrate.TableMissing: "products."} {
		if !strings.Contains(kinds[k], want) {
			t.Errorf("kind %q: %q, want %q", k, kinds[k], want)
		}
	}
	for _, want := range []string{`column "phone" of table "orders" is missing`, `column "total" of table "orders" differs: the type is text, declared`,
		`column "paid" of table "orders" differs: nullable is false`, `column "extra" of table "orders" is not declared`,
		`index "orders_number_created_at_id_idx" of table "orders" is missing`, `table "products" is missing`} {
		if !strings.Contains(all, want) {
			t.Errorf("no %q in\n%s", want, all)
		}
	}
	if strings.Contains(all, "app_owned") || len(got) != 7 {
		t.Errorf("%d findings:\n%s", len(got), all)
	}
}

func TestAMissingUniqueIndexBlocksAndAMissingPlainOneDoesNot(t *testing.T) {
	t.Parallel()
	db, u := ddlDB(t)
	var uniq string
	if err := db.QueryRow(`SELECT indexname FROM pg_indexes WHERE tablename = 'products' AND indexdef LIKE 'CREATE UNIQUE%' AND indexname NOT LIKE '%pkey'`).Scan(&uniq); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`DROP INDEX ` + uniq); err != nil {
		t.Fatal(err)
	}
	got, err := migrate.Drift(context.Background(), readOnly(t, u), fixture)
	if err != nil || len(got) != 1 || got[0].Kind != migrate.UniqueMissing || !got[0].Kind.Blocking() || migrate.IndexMissing.Blocking() {
		t.Errorf("%+v, %v", got, err)
	}
}

// A NOT NULL column the declarations lack refuses every create, unless its domain gives it a default.
func TestAnExtraNotNullColumnOfADomainWithADefaultDoesNotBlock(t *testing.T) {
	t.Parallel()
	db, u := ddlDB(t)
	for _, s := range []string{`CREATE DOMAIN plain_n AS int`, `CREATE DOMAIN dflt_n AS int DEFAULT 7`,
		`ALTER TABLE orders ADD COLUMN a plain_n NOT NULL DEFAULT 1`, // its own default
		`ALTER TABLE orders ADD COLUMN b dflt_n NOT NULL`,
		`ALTER TABLE products ADD COLUMN c plain_n NOT NULL DEFAULT 1`} {
		if _, err := db.Exec(s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	if _, err := db.Exec(`ALTER TABLE products ALTER COLUMN c DROP DEFAULT`); err != nil {
		t.Fatal(err)
	}
	got, err := migrate.Drift(context.Background(), readOnly(t, u), fixture)
	if err != nil {
		t.Fatal(err)
	}
	blocking := map[string]bool{}
	for _, d := range got {
		blocking[d.Name] = d.Kind == migrate.ColumnExtraRequired
	}
	if blocking["a"] || blocking["b"] || !blocking["c"] {
		t.Errorf("a (own default), b (domain default) must not block, c (none) must: %+v", got)
	}
}
