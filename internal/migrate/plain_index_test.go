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
