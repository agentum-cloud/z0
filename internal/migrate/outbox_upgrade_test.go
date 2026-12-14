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

// An app of the previous release has an outbox without internal_by. The start check blocks on it (not a 500 on every write), the one
// ADD COLUMN that migrate diff writes over the old migrations brings it level, and after it the start check is clean.
func TestAnOutboxOfThePreviousReleaseIsBlockedUntilInternalByIsAdded(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db, u := scratch(t)
	with, _ := migrate.DDL(fixture, model.OutboxTable)
	if _, err := db.Exec(with); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`ALTER TABLE z0_outbox DROP COLUMN internal_by`); err != nil {
		t.Fatal(err)
	}
	got, err := migrate.Drift(ctx, readOnly(t, u), fixture, model.OutboxTable)
	if err != nil || len(got) != 1 || got[0].Name != "internal_by" || !got[0].Kind.Blocking() {
		t.Fatalf("an outbox of the previous release: %v, %v; want one blocking difference on internal_by", got, err)
	}

	_, u2 := scratch(t)
	dir := filepath.Join(t.TempDir(), "migrations")
	cfg := migrate.Config{Dir: dir, DevURL: u2}
	if _, err := migrate.Diff(ctx, cfg, fixture, "start", model.OutboxTable); err != nil {
		t.Fatal(err)
	}
	// rewrite the first migration as the previous release wrote it: no internal_by
	files, _ := filepath.Glob(filepath.Join(dir, "*.sql"))
	if len(files) == 0 {
		t.Fatal("no migration was written")
	}
	for _, f := range files {
		b, _ := os.ReadFile(f)
		s := strings.Replace(string(b), `, "internal_by" text NULL`, "", 1)
		s = strings.Replace(s, ",\n  \"internal_by\" text NULL", "", 1)
		if s != string(b) {
			if err := os.WriteFile(f, []byte(s), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	if b, _ := os.ReadFile(files[0]); strings.Contains(string(b), "internal_by") {
		t.Fatalf("the fixture still holds internal_by:\n%s", b)
	}
	_ = os.Remove(filepath.Join(dir, "atlas.sum"))
	if err := migrate.Hash(dir); err != nil {
		t.Fatalf("cannot rehash the directory: %v", err)
	}
	file, err := migrate.Diff(ctx, cfg, fixture, "a2", model.OutboxTable)
	if err != nil || file == "" {
		t.Fatalf("diff after the upgrade: %q %v", file, err)
	}
	text, _ := os.ReadFile(filepath.Join(dir, file))
	if !strings.Contains(string(text), `ADD COLUMN "internal_by" text NULL`) || strings.Contains(string(text), "DROP") {
		t.Fatalf("the upgrade migration is not the one column:\n%s", text)
	}
	if _, err := db.Exec(`ALTER TABLE z0_outbox ADD COLUMN "internal_by" text NULL`); err != nil {
		t.Fatal(err)
	}
	if got, err := migrate.Drift(ctx, readOnly(t, u), fixture, model.OutboxTable); err != nil || len(got) != 0 {
		t.Errorf("after the column is added: %v, %v; want no difference", got, err)
	}
}
