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

// The outbox table is part of the DDL, the diff and the drift check only when it is passed: an app with no handler
// has no table and its DDL is what it was.
func TestOutboxTableExistsOnlyWhenAskedFor(t *testing.T) {
	t.Parallel()
	plain, err := migrate.DDL(fixture)
	if err != nil {
		t.Fatal(err)
	}
	with, err := migrate.DDL(fixture, model.OutboxTable)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(plain, "z0_outbox") {
		t.Errorf("the DDL of an app with no handler has the outbox:\n%s", plain)
	}
	for _, want := range []string{`CREATE TABLE "z0_outbox"`, `"status" text NOT NULL`, `"attempts" integer NOT NULL`, `"due_at" timestamptz NOT NULL`, `"claimed_by" text NULL`, `"claimed_until" timestamptz NULL`, `CREATE INDEX "z0_outbox_due_idx" ON "z0_outbox" ("handler", "due_at", "id") WHERE (status = ANY (ARRAY['pending'::text, 'claimed'::text]))`} {
		if !strings.Contains(with, want) {
			t.Errorf("no %q in\n%s", want, with)
		}
	}
}

func TestDriftOfTheOutbox(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db, u := scratch(t)
	plain, _ := migrate.DDL(fixture)
	if _, err := db.Exec(plain); err != nil {
		t.Fatal(err)
	}
	// no handler: the database without the table is fine
	if got, err := migrate.Drift(ctx, readOnly(t, u), fixture); err != nil || len(got) != 0 {
		t.Errorf("without a handler: %v, %v", got, err)
	}
	// a handler and no table: the start check refuses
	got, err := migrate.Drift(ctx, readOnly(t, u), fixture, model.OutboxTable)
	if err != nil || len(got) != 1 || got[0].Kind != migrate.TableMissing || got[0].Table != "z0_outbox" || !got[0].Kind.Blocking() {
		t.Fatalf("with a handler and no table: %v, %v", got, err)
	}
	// the table made from the DDL: no difference, the partial index included
	with, _ := migrate.DDL(fixture, model.OutboxTable)
	rest := with[strings.Index(with, `CREATE TABLE "z0_outbox"`):]
	if _, err := db.Exec(rest); err != nil {
		t.Fatal(err)
	}
	if got, err := migrate.Drift(ctx, readOnly(t, u), fixture, model.OutboxTable); err != nil || len(got) != 0 {
		t.Errorf("with the table: %v, %v", got, err)
	}
	// a handler removed: the table stays, and nothing is reported
	if got, err := migrate.Drift(ctx, readOnly(t, u), fixture); err != nil || len(got) != 0 {
		t.Errorf("table without a handler: %v, %v", got, err)
	}
	// an outbox made before the index held the id: the index is the old one, and the check says so
	for _, s := range []string{`DROP INDEX z0_outbox_due_idx`, `CREATE INDEX z0_outbox_due_idx ON z0_outbox (due_at) WHERE (status = ANY (ARRAY['pending'::text, 'claimed'::text]))`} {
		if _, err := db.Exec(s); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := migrate.Drift(ctx, readOnly(t, u), fixture, model.OutboxTable); err != nil || len(got) == 0 {
		t.Errorf("the old index (due_at) alone went unseen: %v, %v", got, err)
	}
	// a column of another type and a missing index
	for _, s := range []string{`DROP VIEW outbox_messages`, `ALTER TABLE z0_outbox ALTER COLUMN attempts TYPE text`, `DROP INDEX z0_outbox_due_idx`} {
		if _, err := db.Exec(s); err != nil {
			t.Fatal(err)
		}
	}
	got, err = migrate.Drift(ctx, readOnly(t, u), fixture, model.OutboxTable)
	kinds := ""
	for _, d := range got {
		kinds += string(d.Kind) + ":" + d.Name + " "
	}
	if err != nil || len(got) != 2 {
		t.Errorf("a changed outbox: %v, %v", kinds, err)
	}
}

func TestDiffWritesTheOutbox(t *testing.T) {
	t.Parallel()
	_, u := scratch(t)
	cfg := migrate.Config{Dir: filepath.Join(t.TempDir(), "migrations"), DevURL: u}
	ctx := context.Background()
	if _, err := migrate.Diff(ctx, cfg, fixture, "start"); err != nil {
		t.Fatal(err)
	}
	if err := migrate.Check(ctx, cfg, fixture, model.OutboxTable); err == nil || !strings.Contains(err.Error(), "z0_outbox") {
		t.Fatalf("a directory without the outbox reaches the declarations of an app with a handler: %v", err)
	}
	file, err := migrate.Diff(ctx, cfg, fixture, "outbox", model.OutboxTable)
	if err != nil || file == "" {
		t.Fatal(file, err)
	}
	text, _ := os.ReadFile(filepath.Join(cfg.Dir, file))
	if !strings.Contains(string(text), `CREATE TABLE "z0_outbox"`) || strings.Contains(string(text), `"orders"`) {
		t.Errorf("the migration is not the outbox alone:\n%s", text)
	}
	if err := migrate.Check(ctx, cfg, fixture, model.OutboxTable); err != nil {
		t.Errorf("after the diff: %v", err)
	}
}
