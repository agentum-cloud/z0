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

// keyResources is a root (firm) and three resources partitioned by it: an invoice, a line of an invoice and a node of a tree of its own
// kind. With partitioned false the same resources say nothing, so their edges have the plain key.
func keyResources(partitioned bool) []model.Resource {
	part := func(r model.Resource) model.Resource {
		if partitioned {
			r.Partition = model.Partition{Kind: model.PartitionPath, Path: "firm"}
		}
		return r
	}
	firm := model.Field{Name: "firm_id", Type: model.Ref, Target: "firm", Filter: true, Immutable: true}
	return model.Link([]model.Resource{
		{Name: "firm", Plural: "firms", Fields: []model.Field{{Name: "name", Type: model.String, MaxLength: 100}}},
		part(model.Resource{Name: "invoice", Plural: "invoices", Fields: []model.Field{{Name: "number", Type: model.String, MaxLength: 100}, firm}}),
		part(model.Resource{Name: "line", Plural: "lines", Fields: []model.Field{{Name: "invoice_id", Type: model.Ref, Target: "invoice", Filter: true}, firm}}),
		part(model.Resource{Name: "node", Plural: "nodes", Fields: []model.Field{{Name: "parent_id", Type: model.Ref, Target: "node", Optional: true}, firm}}),
	})
}

// An edge between two partitioned resources has the composite key (firm_id, edge) over (firm_id, id) in place of the plain key, the target
// has the unique index PostgreSQL needs for it (not partial), and an edge to the root keeps the plain key. The first DDL builds on an empty
// database, a self edge included (its unique index must exist before its key); the diff goes both ways and its files make the Realm.
func TestThePartitionedEdgesHaveCompositeKeysAndTheDiffGoesBothWays(t *testing.T) {
	plain, keyed := keyResources(false), keyResources(true)
	ctx := context.Background()

	ddl, err := migrate.DDL(keyed)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`CONSTRAINT "lines_invoice_id_fkey" FOREIGN KEY ("firm_id", "invoice_id") REFERENCES "invoices" ("firm_id", "id")`,
		`CONSTRAINT "lines_firm_id_fkey" FOREIGN KEY ("firm_id") REFERENCES "firms" ("id")`,
		`CREATE UNIQUE INDEX "invoices_firm_id_id_key" ON "invoices" ("firm_id", "id");`,
		`CREATE UNIQUE INDEX "nodes_firm_id_id_key" ON "nodes" ("firm_id", "id");`,
	} {
		if !strings.Contains(ddl, want) {
			t.Errorf("the DDL lacks %s:\n%s", want, ddl)
		}
	}
	if strings.Contains(ddl, `ON "lines" ("firm_id", "id")`) || strings.Contains(ddl, `"firms_firm_id_id_key"`) {
		t.Errorf("a key unique on a table that no partitioned edge names, or on the root:\n%s", ddl)
	}
	fresh, _ := scratch(t)
	if _, err := fresh.ExecContext(ctx, ddl); err != nil {
		t.Fatalf("the first DDL of the partitioned tables does not run: %v", err)
	}
	sameAsRealm(t, fresh, keyed)

	_, devURL := scratch(t)
	cfg := migrate.Config{Dir: filepath.Join(t.TempDir(), "migrations"), DevURL: devURL}
	if _, err := migrate.Diff(ctx, cfg, plain, "a_plain"); err != nil {
		t.Fatal(err)
	}
	expand, err := migrate.Diff(ctx, cfg, keyed, "b_composite")
	if err != nil || expand == "" {
		t.Fatalf("%q, %v", expand, err)
	}
	text, _ := os.ReadFile(filepath.Join(cfg.Dir, expand))
	if !strings.Contains(string(text), `CREATE UNIQUE INDEX CONCURRENTLY "invoices_firm_id_id_key"`) || !strings.Contains(string(text), `FOREIGN KEY ("firm_id", "invoice_id") REFERENCES "invoices" ("firm_id", "id")`) {
		t.Errorf("the change to composite keys:\n%s", text)
	}
	if err := migrate.Check(ctx, cfg, keyed); err != nil {
		t.Error(err)
	}
	other, _ := scratch(t)
	for _, f := range sqlFiles(t, cfg.Dir) {
		b, _ := os.ReadFile(f)
		// the file runs outside a transaction (several statements, one of them CONCURRENTLY); here it is one string, so without the word
		if _, err := other.ExecContext(ctx, strings.ReplaceAll(string(b), " CONCURRENTLY", "")); err != nil {
			t.Fatalf("%s: %v", f, err)
		}
	}
	sameAsRealm(t, other, keyed)

	// a database with the composite keys is told when it is declared with the plain ones: the keys differ, the unique index is extra
	ds, err := migrate.Drift(ctx, other, plain)
	if err != nil {
		t.Fatal(err)
	}
	kinds := map[migrate.Kind]bool{}
	for _, d := range ds {
		kinds[d.Kind] = true
		if d.Kind.Blocking() {
			t.Errorf("a database with the stronger keys blocks the start: %v", d)
		}
	}
	if !kinds[migrate.ForeignKeyMissing] || !kinds[migrate.IndexExtra] {
		t.Errorf("drift of composite keys declared plain: %v", ds)
	}

	contract, err := migrate.Diff(ctx, cfg, plain, "c_plain")
	if err != nil || contract == "" {
		t.Fatalf("%q, %v", contract, err)
	}
	text, _ = os.ReadFile(filepath.Join(cfg.Dir, contract))
	if !strings.Contains(string(text), `DROP INDEX "invoices_firm_id_id_key"`) || !strings.Contains(string(text), `FOREIGN KEY ("invoice_id") REFERENCES "invoices" ("id")`) {
		t.Errorf("the change back to plain keys:\n%s", text)
	}
	if _, err := other.ExecContext(ctx, strings.ReplaceAll(string(text), " CONCURRENTLY", "")); err != nil {
		t.Fatalf("the change back to plain keys does not run: %v\n%s", err, text)
	}
	sameAsRealm(t, other, plain)
}

// A database with the plain keys, declared with the composite ones, lacks the unique index: that blocks the start, as every unique does,
// and the key itself is only a warning.
func TestADatabaseWithoutTheKeyUniqueBlocksTheStart(t *testing.T) {
	ctx := context.Background()
	db, _ := scratch(t)
	ddl, err := migrate.DDL(keyResources(false))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, ddl); err != nil {
		t.Fatal(err)
	}
	ds, err := migrate.Drift(ctx, db, keyResources(true))
	if err != nil {
		t.Fatal(err)
	}
	var blocked, warned bool
	for _, d := range ds {
		blocked = blocked || d.Kind == migrate.UniqueMissing && d.Name == "invoices_firm_id_id_key" && d.Kind.Blocking()
		warned = warned || d.Kind == migrate.ForeignKeyMissing && d.Name == "lines_invoice_id_fkey" && !d.Kind.Blocking()
	}
	if !blocked || !warned {
		t.Errorf("drift of plain keys declared composite: %v", ds)
	}
}
