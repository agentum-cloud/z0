// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package migrate_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/migrate"
	"github.com/agentum-cloud/z0/internal/model"
)

// TestAnIndexIsMadeBeforeTheOneItReplacesGoes: a file that makes an index CONCURRENTLY commits each statement alone, so a unique field that takes the
// place of another has its index before the old index and the old column are dropped: when two rows hold one value the file stops there, and the old
// column, its index and its values are as they were. The way back is made in the same order.
func TestAnIndexIsMadeBeforeTheOneItReplacesGoes(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	people := func(fs ...model.Field) []model.Resource {
		return model.Link([]model.Resource{{Name: "person", Plural: "people", Fields: fs}})
	}
	email := model.Field{Name: "email", Type: model.String, MaxLength: 100, Filter: true}
	key := model.Field{Name: "email_key", Type: model.String, MaxLength: 100, Unique: true}
	unique := email
	unique.Unique = true
	before, after := people(email, key), people(unique)
	db, _ := scratch(t)
	_, devURL := scratch(t)
	ddl, err := migrate.DDL(before)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, ddl+`INSERT INTO people (id, version, created_at, updated_at, email, email_key)
		SELECT gen_random_uuid(), 1, now(), now(), 'a@example.com', k FROM (VALUES ('a'), ('b')) v(k);`); err != nil {
		t.Fatal(err)
	}
	cfg := migrate.Config{Dir: filepath.Join(t.TempDir(), "migrations"), DevURL: devURL}
	if _, err := migrate.Diff(ctx, cfg, before, "a_init"); err != nil {
		t.Fatal(err)
	}
	file, err := migrate.Diff(ctx, cfg, after, "b_email_once")
	if err != nil || file == "" {
		t.Fatalf("%q, %v", file, err)
	}
	text := readFile(t, filepath.Join(cfg.Dir, file))
	made, index, column := strings.Index(text, `CREATE UNIQUE INDEX CONCURRENTLY "people_email_key"`), strings.Index(text, "DROP INDEX"), strings.Index(text, `DROP COLUMN "email_key"`)
	if made < 0 || index < made || column < made {
		t.Fatalf("the new index is not made first:\n%s", text)
	}
	var failed error
	for stmt := range strings.SplitSeq(text, ";\n") { // each alone, as a tool runs a file outside a transaction
		if _, failed = db.ExecContext(ctx, stmt); failed != nil {
			break
		}
	}
	if failed == nil || !strings.Contains(failed.Error(), "23505") {
		t.Fatalf("two rows of one address: %v, want 23505", failed)
	}
	var keys, indexes int
	if err := db.QueryRowContext(ctx, `SELECT count(DISTINCT email_key), (SELECT count(*) FROM pg_indexes WHERE tablename = 'people' AND indexname = 'people_email_key_key') FROM people`).Scan(&keys, &indexes); err != nil || keys != 2 || indexes != 1 {
		t.Errorf("after the file that failed: %d keys and %d indexes of them, %v", keys, indexes, err)
	}
	if err := migrate.Check(ctx, cfg, after); err != nil {
		t.Error(err)
	}
	path, _, err := migrate.Down(ctx, cfg, "back", 1, true)
	if err != nil {
		t.Fatal(err)
	}
	if back := readFile(t, path); strings.Index(back, `"people_email_key_key"`) > strings.Index(back, `DROP INDEX "people_email_key"`) {
		t.Errorf("the way back drops first:\n%s", back)
	}
}

// TestATupleAddedToATableWithRows: the diff of an app that adds a unique tuple writes one partial CREATE UNIQUE INDEX over its
// columns; Lint flags it as it flags any new unique index over existing rows (MF101), and the file fails (23505) while two live
// rows hold the pair, so the duplicates have to be removed first. A pair with a null member, and a deleted row, are no duplicate.
func TestATupleAddedToATableWithRows(t *testing.T) {
	t.Parallel()
	customers := model.Resource{Name: "customer", Plural: "customers", Fields: []model.Field{{Name: "name", Type: model.String, MaxLength: 100}}}
	link := model.Resource{Name: "link", Plural: "links", Fields: []model.Field{
		{Name: "customer_id", Type: model.Ref, Target: "customer", Filter: true},
		{Name: "kind", Type: model.String, MaxLength: 20, Optional: true},
	}}
	before := model.Link([]model.Resource{customers, link})
	link.Uniques = []model.Unique{{Names: []string{"customer_id", "kind"}}}
	after := model.Link([]model.Resource{customers, link})
	ctx := context.Background()

	for _, duplicate := range []bool{true, false} {
		db, _ := scratch(t)
		_, devURL := scratch(t)
		ddl, err := migrate.DDL(before)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.ExecContext(ctx, ddl); err != nil {
			t.Fatal(err)
		}
		c := `'00000000-0000-4000-8000-000000000001'`
		rows := []string{
			`INSERT INTO customers (id, version, created_at, updated_at, name) VALUES (` + c + `, 1, now(), now(), 'C')`,
			`INSERT INTO links (id, version, created_at, updated_at, customer_id, kind) VALUES (gen_random_uuid(), 1, now(), now(), ` + c + `, 'a')`,
			`INSERT INTO links (id, version, created_at, updated_at, customer_id) VALUES (gen_random_uuid(), 1, now(), now(), ` + c + `)`,
			`INSERT INTO links (id, version, created_at, updated_at, customer_id) VALUES (gen_random_uuid(), 1, now(), now(), ` + c + `)`,
			`INSERT INTO links (id, version, created_at, updated_at, deleted_at, customer_id, kind) VALUES (gen_random_uuid(), 1, now(), now(), now(), ` + c + `, 'a')`,
		}
		if duplicate {
			rows = append(rows, `INSERT INTO links (id, version, created_at, updated_at, customer_id, kind) VALUES (gen_random_uuid(), 1, now(), now(), `+c+`, 'a')`)
		}
		for _, q := range rows {
			if _, err := db.ExecContext(ctx, q); err != nil {
				t.Fatalf("%s: %v", q, err)
			}
		}
		cfg := migrate.Config{Dir: filepath.Join(t.TempDir(), "migrations"), DevURL: devURL}
		if _, err := migrate.Diff(ctx, cfg, before, "a_before"); err != nil {
			t.Fatal(err)
		}
		file, err := migrate.Diff(ctx, cfg, after, "b_tuple")
		if err != nil || file == "" {
			t.Fatalf("%q, %v", file, err)
		}
		text, _ := os.ReadFile(filepath.Join(cfg.Dir, file))
		if !strings.Contains(string(text), `CREATE UNIQUE INDEX CONCURRENTLY "links_customer_id_kind_key" ON "links" ("customer_id", "kind") WHERE (deleted_at IS NULL)`) {
			t.Errorf("the diff has no partial unique index over the tuple:\n%s", text)
		}
		ds, err := migrate.Lint(ctx, cfg, 1)
		if err != nil || len(ds) != 1 || !strings.Contains(ds[0].Code, "MF101") {
			t.Errorf("lint of a new unique index over rows: %v, %v", ds, err)
		}
		var runErr error
		for _, stmt := range strings.SplitAfter(string(text), ";\n") { // built CONCURRENTLY, outside a transaction block
			if strings.TrimSpace(stmt) != "" {
				if _, runErr = db.ExecContext(ctx, stmt); runErr != nil {
					break
				}
			}
		}
		if duplicate != (runErr != nil) || duplicate && !strings.Contains(runErr.Error(), "23505") {
			t.Errorf("duplicate pair %v: running the file gave %v", duplicate, runErr)
		}
	}
}
