// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package migrate_test

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"testing"

	"github.com/agentum-cloud/z0/internal/migrate"
	"github.com/agentum-cloud/z0/internal/model"
)

var ledgerBlock = regexp.MustCompile("(?s)```sql\n(CREATE SCHEMA ledger;.*?)```")

// The trigger and the table with a CHECK of docs/schema.md ("Rules in the database"), as a hand-written file after the migration of
// the resource, leave Check, Diff and Lint clean.
func TestTheRefusalRulesOfTheDocSurviveTheMigrations(t *testing.T) {
	t.Parallel()
	doc, err := os.ReadFile("../../docs/schema.md")
	if err != nil {
		t.Fatal(err)
	}
	m := ledgerBlock.FindSubmatch(doc)
	if m == nil {
		t.Fatal("docs/schema.md has no sql block starting CREATE SCHEMA ledger;")
	}
	rs := []model.Resource{{Name: "posting", Plural: "postings", Fields: []model.Field{
		{Name: "account", Type: model.Int}, {Name: "period", Type: model.Int}, {Name: "amount", Type: model.Int}}}}
	_, devURL := scratch(t)
	cfg := migrate.Config{Dir: t.TempDir(), DevURL: devURL}
	ctx := context.Background()
	if _, err := migrate.Diff(ctx, cfg, rs, "a_postings"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfg.Dir, "20990101000000_ledger.sql"), m[1], 0o644); err != nil {
		t.Fatal(err)
	}
	if err := migrate.Hash(cfg.Dir); err != nil {
		t.Fatal(err)
	}
	if err := migrate.Check(ctx, cfg, rs); err != nil {
		t.Fatalf("Check: %v", err)
	}
	if f, err := migrate.Diff(ctx, cfg, rs, "noop"); err != nil || f != "" {
		t.Fatalf("Diff wrote %q, %v", f, err)
	}
	if ds, err := migrate.Lint(ctx, cfg, 0); err != nil || len(ds) != 0 {
		t.Fatalf("Lint: %v, %v", ds, err)
	}
}
