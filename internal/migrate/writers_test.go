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

func folios(writers bool) []model.Resource {
	return []model.Resource{{Name: "folio", Plural: "folios", Writers: writers, Fields: []model.Field{{Name: "title", Type: model.String}}}}
}

// A table that opts in to the writers later gets one nullable column from the next migration; the start check says it is missing
// until then and is clean after; a table that opts out again only has a column it does not use (a warning); and one that has not
// opted in has no column in its DDL.
func TestAResourceThatOptsInLaterGetsOneNullableColumn(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_, devURL := scratch(t)
	cfg := migrate.Config{Dir: t.TempDir(), DevURL: devURL}
	if _, err := migrate.Diff(ctx, cfg, folios(false), "first"); err != nil {
		t.Fatal(err)
	}
	if ddl, _ := migrate.DDL(folios(false)); strings.Contains(ddl, model.WritersField) {
		t.Fatalf("a resource that keeps no writers has the column:\n%s", ddl)
	}
	live, _ := scratch(t)
	first, _ := migrate.DDL(folios(false))
	if _, err := live.ExecContext(ctx, first); err != nil {
		t.Fatal(err)
	}
	if err := migrate.Check(ctx, cfg, folios(true)); err == nil {
		t.Fatal("the migrations do not hold the column yet and the check is silent")
	}
	file, err := migrate.Diff(ctx, cfg, folios(true), "writers")
	if err != nil || file == "" {
		t.Fatalf("no migration for the opt-in: %q %v", file, err)
	}
	b, _ := os.ReadFile(filepath.Join(cfg.Dir, file))
	sql := string(b)
	if !strings.Contains(sql, `ADD COLUMN "z0_writers" jsonb`) || strings.Contains(sql, "NOT NULL") || strings.Count(sql, "ALTER TABLE") != 1 {
		t.Fatalf("the migration is one nullable column:\n%s", sql)
	}
	if err := migrate.Check(ctx, cfg, folios(true)); err != nil {
		t.Fatal(err)
	}

	diffs, err := migrate.Drift(ctx, live, folios(true))
	if err != nil || len(diffs) != 1 || diffs[0].Kind != migrate.ColumnMissing || diffs[0].Name != model.WritersField || !diffs[0].Kind.Blocking() {
		t.Fatalf("the database before the migration: %v %v", diffs, err)
	}
	if _, err := live.ExecContext(ctx, sql); err != nil {
		t.Fatal(err)
	}
	if diffs, err = migrate.Drift(ctx, live, folios(true)); err != nil || len(diffs) != 0 {
		t.Fatalf("the database after it: %v %v", diffs, err)
	}
	diffs, err = migrate.Drift(ctx, live, folios(false))
	if err != nil || len(diffs) != 1 || diffs[0].Kind != migrate.ColumnExtra || diffs[0].Kind.Blocking() {
		t.Fatalf("a resource that stopped keeping them leaves a column that warns: %v %v", diffs, err)
	}
	if ds, err := migrate.Lint(ctx, cfg, 0); err != nil || len(ds) != 0 {
		t.Fatalf("lint: %v %v", ds, err)
	}
}
