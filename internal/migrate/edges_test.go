// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package migrate_test

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/migrate"
	"github.com/agentum-cloud/z0/internal/model"
)

// edges is an order that names a customer, listed before it is declared, so the DDL must put the tables in order.
var edges = model.Link([]model.Resource{
	{Name: "order", Plural: "orders", Fields: []model.Field{{Name: "customer_id", Type: model.Ref, Target: "customer", Filter: true}}},
	{Name: "customer", Plural: "customers", Fields: []model.Field{{Name: "name", Type: model.String, MaxLength: 100}}},
})

// TestTheDDLHasTheForeignKey: the golden file holds the key and the index of the column, the DDL runs on PostgreSQL, and the
// database it makes has no difference to the Realm.
func TestTheDDLHasTheForeignKey(t *testing.T) {
	t.Parallel()
	ddl, err := migrate.DDL(edges)
	if err != nil {
		t.Fatal(err)
	}
	const golden = "testdata/edges.sql"
	if os.Getenv("Z0_UPDATE") != "" {
		if err := os.WriteFile(golden, []byte(ddl), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}
	if ddl != string(want) {
		t.Errorf("the DDL differs from %s (Z0_UPDATE=1 rewrites it):\n%s", golden, ddl)
	}
	if !strings.Contains(ddl, `FOREIGN KEY ("customer_id") REFERENCES "customers" ("id")`) || !strings.Contains(ddl, `"orders_customer_id_created_at_id_idx"`) {
		t.Errorf("no foreign key or no index in\n%s", ddl)
	}
	db, _ := scratch(t)
	if _, err := db.ExecContext(context.Background(), ddl); err != nil {
		t.Fatalf("%v\n%s", err, ddl)
	}
	sameAsRealm(t, db, edges)

	// a database that lost the key is told so, and it is no reason to stop the start
	if _, err := db.ExecContext(context.Background(), `ALTER TABLE orders DROP CONSTRAINT orders_customer_id_fkey`); err != nil {
		t.Fatal(err)
	}
	ds, err := migrate.Drift(context.Background(), db, edges)
	if err != nil {
		t.Fatal(err)
	}
	if len(ds) != 1 || ds[0].Kind != migrate.ForeignKeyMissing || ds[0].Kind.Blocking() {
		t.Errorf("drift of a missing foreign key: %v", ds)
	}
}

// TestAReferenceAddedToATableWithRows: a required edge is a NOT NULL column, which rows that name no customer cannot take (Lint
// says so before it is run); an Optional edge is a nullable one, which they take. Once the rows are filled with live customers,
// the declaration may become required, and Drift names what the database still lacks.
func TestAReferenceAddedToATableWithRows(t *testing.T) {
	t.Parallel()
	customers := model.Resource{Name: "customer", Plural: "customers", Fields: []model.Field{{Name: "name", Type: model.String, MaxLength: 100}}}
	before := []model.Resource{customers, {Name: "order", Plural: "orders", Fields: []model.Field{{Name: "number", Type: model.String, MaxLength: 100}}}}
	withEdge := func(optional bool) []model.Resource {
		o := before[1]
		o.Fields = append(slices.Clone(o.Fields), model.Field{Name: "customer_id", Type: model.Ref, Target: "customer", Optional: optional, Filter: true})
		return model.Link([]model.Resource{customers, o})
	}
	ctx := context.Background()
	for _, optional := range []bool{false, true} {
		db, _ := scratch(t)
		_, devURL := scratch(t) // the development database is replayed and wiped, so it is not the one with rows
		ddl, err := migrate.DDL(before)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.ExecContext(ctx, ddl); err != nil {
			t.Fatal(err)
		}
		if _, err := db.ExecContext(ctx, `INSERT INTO orders (id, version, created_at, updated_at, number) VALUES (gen_random_uuid(), 1, now(), now(), 'A')`); err != nil {
			t.Fatal(err)
		}
		cfg := migrate.Config{Dir: filepath.Join(t.TempDir(), "migrations"), DevURL: devURL}
		if _, err := migrate.Diff(ctx, cfg, before, "a_before"); err != nil {
			t.Fatal(err)
		}
		file, err := migrate.Diff(ctx, cfg, withEdge(optional), "b_edge")
		if err != nil || file == "" {
			t.Fatalf("%q, %v", file, err)
		}
		ds, err := migrate.Lint(ctx, cfg, 1)
		if err != nil {
			t.Fatal(err)
		}
		text, _ := os.ReadFile(filepath.Join(cfg.Dir, file))
		for _, stmt := range strings.SplitAfter(string(text), ";\n") { // the index is built CONCURRENTLY, outside a transaction block
			if strings.TrimSpace(stmt) != "" {
				if _, err = db.ExecContext(ctx, stmt); err != nil {
					break
				}
			}
		}
		if optional {
			if len(ds) != 0 || err != nil {
				t.Errorf("an optional edge on a table with rows: lint %v, run %v\n%s", ds, err, text)
			}
			if got, err := migrate.Drift(ctx, db, withEdge(true)); err != nil || len(got) != 0 {
				t.Errorf("drift after the optional edge: %v, %v", got, err)
			}
			// the second step: fill the column with a live customer; then it is NOT NULL, as the required declaration says
			for _, q := range []string{
				`INSERT INTO customers (id, version, created_at, updated_at, name) VALUES ('00000000-0000-4000-8000-000000000001', 1, now(), now(), 'C')`,
				`UPDATE orders SET customer_id = '00000000-0000-4000-8000-000000000001'`,
				`ALTER TABLE orders ALTER COLUMN customer_id SET NOT NULL`,
			} {
				if _, err := db.ExecContext(ctx, q); err != nil {
					t.Fatalf("%s: %v", q, err)
				}
			}
			if got, err := migrate.Drift(ctx, db, withEdge(false)); err != nil || len(got) != 0 {
				t.Errorf("drift after the fill and NOT NULL: %v, %v", got, err)
			}
			continue
		}
		if len(ds) == 0 || !strings.Contains(ds[0].Code, "MF103") || err == nil || !strings.Contains(err.Error(), "23502") {
			t.Errorf("a required edge on a table with rows: lint %v, run %v\n%s", ds, err, text)
		}
		got, err := migrate.Drift(ctx, db, withEdge(false))
		var kinds []migrate.Kind
		for _, d := range got {
			kinds = append(kinds, d.Kind)
		}
		if err != nil || !slices.Equal(kinds, []migrate.Kind{migrate.ColumnMissing, migrate.IndexMissing, migrate.ForeignKeyMissing}) || !got[0].Kind.Blocking() {
			t.Errorf("drift of the table that lacks the edge: %v, %v", got, err)
		}
	}
}
