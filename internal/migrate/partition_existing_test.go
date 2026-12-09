// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package migrate_test

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/migrate"
	"github.com/agentum-cloud/z0/internal/model"
)

// existingResources is a root (firm), the users and the seats that say who may enter a firm, and two resources the app partitions by the
// firm: a bill and its lines. With partitioned false the app does not say so yet, so the tables are the plain ones of the app before.
func existingResources(partitioned bool) []model.Resource {
	rs := []model.Resource{
		{Name: "firm", Plural: "firms", Fields: []model.Field{{Name: "name", Type: model.String, MaxLength: 100}}},
		{Name: "user", Plural: "users", Fields: []model.Field{{Name: "name", Type: model.String, MaxLength: 100}}},
		{Name: "seat", Plural: "seats", Fields: []model.Field{
			{Name: "user_id", Type: model.Ref, Target: "user"}, {Name: "firm_id", Type: model.Ref, Target: "firm"},
		}},
		{Name: "bill", Plural: "bills", Fields: []model.Field{{Name: "number", Type: model.String, MaxLength: 100}}},
		{Name: "line", Plural: "lines", Fields: []model.Field{{Name: "bill_id", Type: model.Ref, Target: "bill", Filter: true}}},
	}
	if !partitioned {
		return model.Link(rs)
	}
	return model.AddPartitionEdges(model.Link(rs), &model.Entitlement{Resource: "seat", User: "user", Root: "firm"})
}

// applyEach runs the statements of a migration file one by one, as a tool does for a file that says it runs outside a transaction
// (CONCURRENTLY is refused inside one), and stops at the first that fails.
func applyEach(db *sql.DB, text string) error {
	for _, stmt := range strings.Split(text, ";\n") {
		var lines []string
		for _, l := range strings.Split(stmt, "\n") {
			if !strings.HasPrefix(l, "--") {
				lines = append(lines, l)
			}
		}
		s := strings.TrimSpace(strings.Join(lines, "\n"))
		if s == "" {
			continue
		}
		if _, err := db.ExecContext(context.Background(), s); err != nil {
			return fmt.Errorf("%w\n%s", err, s)
		}
	}
	return nil
}

func applyFiles(t *testing.T, db *sql.DB, dir string) {
	t.Helper()
	for _, f := range sqlFiles(t, dir) {
		b, _ := os.ReadFile(f)
		if err := applyEach(db, string(b)); err != nil {
			t.Fatalf("%s: %v", filepath.Base(f), err)
		}
	}
}

// insertRow inserts a row that sets the columns in set (SQL literals) and gives every other column the database needs a plain value.
func insertRow(t *testing.T, db *sql.DB, table string, set map[string]string) {
	t.Helper()
	rows, err := db.Query(`SELECT column_name, data_type FROM information_schema.columns WHERE table_name = $1 AND is_nullable = 'NO' AND column_default IS NULL ORDER BY ordinal_position`, table)
	if err != nil {
		t.Fatal(err)
	}
	var names, vals []string
	for rows.Next() {
		var name, typ string
		if err := rows.Scan(&name, &typ); err != nil {
			t.Fatal(err)
		}
		v, ok := set[name]
		if !ok {
			switch typ {
			case "uuid":
				v = "gen_random_uuid()"
			case "timestamp with time zone":
				v = "now()"
			case "bigint", "integer":
				v = "1"
			case "boolean":
				v = "false"
			case "jsonb":
				v = "'{}'"
			default:
				v = "'x'"
			}
		}
		names, vals = append(names, `"`+name+`"`), append(vals, v)
	}
	_ = rows.Close()
	if _, err := db.Exec(`INSERT INTO "` + table + `" (` + strings.Join(names, ", ") + `) VALUES (` + strings.Join(vals, ", ") + `)`); err != nil {
		t.Fatalf("insert into %s: %v", table, err)
	}
}

// An app that holds rows turns partitioning on. The partition column is declared required, but the rows that exist have no value for
// it, and the diff runs on a scratch database, so it cannot see them: the first file adds the column NULLABLE, before the keys and
// indexes that name it (a unique index on a column that is not there yet failed the file), and the next diff writes the contract, the
// NOT NULL, as a file of its own. The database refuses that file, and the start check blocks, while a NULL remains.
func TestTurningPartitioningOnOverRowsAddsTheColumnNullableFirstAndTheContractWaitsForTheValues(t *testing.T) {
	ctx := context.Background()
	plain, keyed := existingResources(false), existingResources(true)
	_, devURL := scratch(t)
	cfg := migrate.Config{Dir: filepath.Join(t.TempDir(), "migrations"), DevURL: devURL}
	if _, err := migrate.Diff(ctx, cfg, plain, "a_plain"); err != nil {
		t.Fatal(err)
	}
	live, _ := scratch(t)
	applyFiles(t, live, cfg.Dir)
	const firm, bill = "'00000000-0000-4000-8000-000000000001'", "'00000000-0000-4000-8000-000000000002'"
	insertRow(t, live, "firms", map[string]string{"id": firm})
	insertRow(t, live, "bills", map[string]string{"id": bill})
	insertRow(t, live, "lines", map[string]string{"bill_id": bill})

	expand, err := migrate.Diff(ctx, cfg, keyed, "b_expand")
	if err != nil || expand == "" {
		t.Fatalf("%q, %v", expand, err)
	}
	b, _ := os.ReadFile(filepath.Join(cfg.Dir, expand))
	text := string(b)
	t.Logf("the expand file:\n%s", text)
	col := strings.Index(text, `ADD COLUMN "firm_id" uuid NULL`)
	key := strings.Index(text, `CREATE UNIQUE INDEX CONCURRENTLY "bills_firm_id_id_key"`)
	if col < 0 || key < 0 || col > key || strings.Contains(text, `"firm_id" uuid NOT NULL`) {
		t.Errorf("the column must be added nullable before the key unique that names it (column at %d, key at %d):\n%s", col, key, text)
	}
	if err := applyEach(live, text); err != nil {
		t.Fatalf("the expand file does not run over rows: %v", err)
	}

	// the app does not start: the column of the old rows holds NULL
	ds, err := migrate.Drift(ctx, live, keyed)
	if err != nil {
		t.Fatal(err)
	}
	var blocked bool
	for _, d := range ds {
		if d.Table == "bills" && d.Name == "firm_id" && d.Kind == migrate.ColumnNulls && d.Kind.Blocking() && strings.Contains(d.Text, "partition column") {
			blocked = true
		}
	}
	if !blocked {
		t.Errorf("the start check does not block on the NULL partition column of the old rows: %v", ds)
	}
	if err := migrate.Check(ctx, cfg, keyed); err == nil {
		t.Error("the migrations reach the declarations before the contract is written")
	}

	// the contract is a file of its own, and the database refuses it until the rows have their value
	contract, err := migrate.Diff(ctx, cfg, keyed, "c_contract")
	if err != nil || contract == "" {
		t.Fatalf("%q, %v", contract, err)
	}
	b, _ = os.ReadFile(filepath.Join(cfg.Dir, contract))
	if !strings.Contains(string(b), `ALTER COLUMN "firm_id" SET NOT NULL`) || strings.Contains(string(b), "ADD COLUMN") {
		t.Errorf("the contract file:\n%s", b)
	}
	if err := applyEach(live, string(b)); err == nil || !strings.Contains(err.Error(), "null") {
		t.Errorf("the contract was applied over NULL rows: %v", err)
	}
	for _, table := range []string{"bills", "lines"} {
		if _, err := live.Exec(`UPDATE "` + table + `" SET firm_id = ` + firm); err != nil {
			t.Fatal(err)
		}
	}
	if err := applyEach(live, string(b)); err != nil {
		t.Fatalf("the contract does not run once the rows have a value: %v", err)
	}
	if err := migrate.Check(ctx, cfg, keyed); err != nil {
		t.Error(err)
	}
	sameAsRealm(t, live, keyed)
	ds, err = migrate.Drift(ctx, live, keyed)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range ds {
		if d.Kind.Blocking() {
			t.Errorf("a filled and migrated database blocks the start: %v", d)
		}
	}
}

// With no rows the same files, applied in order, make the tables of the partitioned app.
func TestTurningPartitioningOnOverEmptyTablesRunsEveryFile(t *testing.T) {
	ctx := context.Background()
	plain, keyed := existingResources(false), existingResources(true)
	_, devURL := scratch(t)
	cfg := migrate.Config{Dir: filepath.Join(t.TempDir(), "migrations"), DevURL: devURL}
	for _, step := range []struct {
		name string
		rs   []model.Resource
	}{{"a_plain", plain}, {"b_expand", keyed}, {"c_contract", keyed}} {
		if f, err := migrate.Diff(ctx, cfg, step.rs, step.name); err != nil || f == "" {
			t.Fatalf("%s: %q, %v", step.name, f, err)
		}
	}
	if f, err := migrate.Diff(ctx, cfg, keyed, "d_nothing"); err != nil || f != "" {
		t.Fatalf("a fourth diff finds more to do: %q, %v", f, err)
	}
	live, _ := scratch(t)
	applyFiles(t, live, cfg.Dir)
	sameAsRealm(t, live, keyed)
	ds, err := migrate.Drift(ctx, live, keyed)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range ds {
		if d.Kind.Blocking() {
			t.Errorf("the migrated database blocks the start: %v", d)
		}
	}
}
