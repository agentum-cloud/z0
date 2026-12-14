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
