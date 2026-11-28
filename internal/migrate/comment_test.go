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

// commented is the fixture with a Comment on number.
func commented(text string) []model.Resource {
	rs := slices.Clone(fixture)
	o := rs[0]
	o.Fields = slices.Clone(o.Fields)
	o.Fields[0].Comment = text
	rs[0] = o
	return rs
}

func TestACommentIsCommentOnColumn(t *testing.T) {
	plain, err := migrate.DDL(fixture)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(plain, "COMMENT") {
		t.Errorf("an app without comments has a COMMENT:\n%s", plain)
	}
	got, err := migrate.DDL(commented("How the customer reads it."))
	if err != nil {
		t.Fatal(err)
	}
	const line = "COMMENT ON COLUMN \"orders\".\"number\" IS 'How the customer reads it.';\n\n"
	if !strings.Contains(got, line) || strings.Replace(got, line, "", 1) != plain {
		t.Errorf("the only difference must be the COMMENT line:\n%s", got)
	}
	db, _ := scratch(t)
	if _, err := db.ExecContext(context.Background(), got); err != nil {
		t.Fatalf("%v\n%s", err, got)
	}
	sameAsRealm(t, db, commented("How the customer reads it.")) // Atlas reads the comment back: no drift
}

func TestChangingACommentWritesOnlyTheComment(t *testing.T) {
	_, devURL := scratch(t)
	cfg := migrate.Config{Dir: filepath.Join(t.TempDir(), "migrations"), DevURL: devURL}
	ctx := context.Background()
	if _, err := migrate.Diff(ctx, cfg, commented("one"), "a_orders"); err != nil {
		t.Fatal(err)
	}
	file, err := migrate.Diff(ctx, cfg, commented("it's two"), "b_comment")
	if err != nil || file == "" {
		t.Fatalf("%q, %v", file, err)
	}
	text, _ := os.ReadFile(filepath.Join(cfg.Dir, file))
	if !strings.Contains(string(text), `COMMENT ON COLUMN "orders"."number" IS 'it''s two'`) || strings.Contains(string(text), "ALTER TABLE") {
		t.Errorf("the change is not only a COMMENT:\n%s", text)
	}
	if err := migrate.Check(ctx, cfg, commented("it's two")); err != nil {
		t.Error(err)
	}
}
