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

// TestAPlainIndexIsDiffedAndBuiltAndItsAbsenceOnlyWarns: z0.Fields adds an index to a table that has rows; `diff` writes only it,
// the files make the Realm, and a database that lacks it is told so without a reason to stop.
func TestAPlainIndexIsDiffedAndBuiltAndItsAbsenceOnlyWarns(t *testing.T) {
	t.Parallel()
	base := model.Resource{Name: "order", Plural: "orders", Fields: []model.Field{
		{Name: "owner", Type: model.String, MaxLength: 100}, {Name: "number", Type: model.String, MaxLength: 100},
	}}
	with := base
	with.Plain = [][]string{{"owner", "number"}}
	before, after := []model.Resource{base}, []model.Resource{with}

	_, devURL := scratch(t)
	cfg := migrate.Config{Dir: filepath.Join(t.TempDir(), "migrations"), DevURL: devURL}
	ctx := context.Background()
	if _, err := migrate.Diff(ctx, cfg, before, "a_orders"); err != nil {
		t.Fatal(err)
	}
	file, err := migrate.Diff(ctx, cfg, after, "b_index")
	if err != nil || file == "" {
		t.Fatalf("%q, %v", file, err)
	}
	text, _ := os.ReadFile(filepath.Join(cfg.Dir, file))
	if strings.Contains(string(text), "CREATE TABLE") || !strings.Contains(string(text), `"orders_owner_number_idx" ON "orders" ("owner", "number") WHERE (deleted_at IS NULL)`) {
		t.Errorf("the change is not only the index:\n%s", text)
	}
	if err := migrate.Check(ctx, cfg, after); err != nil {
		t.Error(err)
	}
	other, _ := scratch(t)
	for _, f := range sqlFiles(t, cfg.Dir) {
		b, _ := os.ReadFile(f)
		if _, err := other.ExecContext(ctx, string(b)); err != nil {
			t.Fatalf("%s: %v", f, err)
		}
	}
	sameAsRealm(t, other, after)

	if _, err := other.ExecContext(ctx, `DROP INDEX orders_owner_number_idx`); err != nil {
		t.Fatal(err)
	}
	ds, err := migrate.Drift(ctx, other, after)
	if err != nil {
		t.Fatal(err)
	}
	if len(ds) != 1 || ds[0].Kind != migrate.IndexMissing || ds[0].Kind.Blocking() {
		t.Errorf("drift of a missing plain index: %v", ds)
	}
}

// A self edge gets a full index (no WHERE: a walk reads deleted rows), diffed onto a table made before it; a database that lacks it, or
// holds the live one in its place, is told so without a reason to stop (15.B S4).
func TestTheFullIndexOfASelfEdgeIsDiffedAndItsAbsenceOnlyWarns(t *testing.T) {
	t.Parallel()
	folder := model.Resource{Name: "folder", Plural: "folders", Fields: []model.Field{{Name: "parent", Type: model.Ref, Target: "folder", Optional: true}}}
	_, devURL := scratch(t)
	cfg := migrate.Config{Dir: filepath.Join(t.TempDir(), "migrations"), DevURL: devURL}
	ctx := context.Background()
	file, err := migrate.Diff(ctx, cfg, []model.Resource{folder}, "a_folders")
	if err != nil || file == "" {
		t.Fatalf("%q, %v", file, err)
	}
	text, _ := os.ReadFile(filepath.Join(cfg.Dir, file))
	if !strings.Contains(string(text), `CREATE INDEX "folders_parent_idx" ON "folders" ("parent");`) {
		t.Errorf("no full index of the edge:\n%s", text)
	}
	other, _ := scratch(t)
	for _, f := range sqlFiles(t, cfg.Dir) {
		b, _ := os.ReadFile(f)
		if _, err := other.ExecContext(ctx, string(b)); err != nil {
			t.Fatalf("%s: %v", f, err)
		}
	}
	sameAsRealm(t, other, []model.Resource{folder})
	if _, err := other.ExecContext(ctx, `DROP INDEX folders_parent_idx; CREATE INDEX folders_parent_idx ON folders (parent) WHERE deleted_at IS NULL`); err != nil {
		t.Fatal(err)
	}
	ds, err := migrate.Drift(ctx, other, []model.Resource{folder})
	if err != nil {
		t.Fatal(err)
	}
	if len(ds) == 0 || ds[0].Kind.Blocking() {
		t.Errorf("drift of a live index in place of the full one: %v", ds)
	}
}
