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

// A diff that creates or alters z0_outbox ends with the view outbox_messages: from a directory whose outbox has no message_id the file holds the ALTER
// and then the view, and the database the files make has the view; a diff that leaves the outbox alone does not name it.
func TestADiffOfTheOutboxEndsWithTheView(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db, u := scratch(t)
	_, dev := scratch(t)
	dir := filepath.Join(t.TempDir(), "migrations")
	cfg := migrate.Config{Dir: dir, DevURL: dev}

	old := model.OutboxTable // the table of the previous release: no message_id, no enqueued_at, no unique index on it
	old.Columns = slices.DeleteFunc(slices.Clone(old.Columns), func(c model.Column) bool { return c.Name == "message_id" || c.Name == "enqueued_at" })
	old.Indexes = old.Indexes[:1]
	// the file name is a timestamp of one second and the name: two diffs inside a second sort by name, so the names are in order
	first, err := migrate.Diff(ctx, cfg, fixture, "a_start", old)
	if err != nil {
		t.Fatal(err)
	}
	text, _ := os.ReadFile(filepath.Join(dir, first))
	if !strings.Contains(string(text), "CREATE OR REPLACE VIEW outbox_messages") {
		t.Fatalf("a diff that creates the outbox has no view:\n%s", text)
	}
	// the previous release had no view, and this one cannot be made over a table without message_id: cut it from the first file
	cut, _, _ := strings.Cut(string(text), "CREATE OR REPLACE VIEW") // (the comment line above it stays, and is only a comment)
	if err := os.WriteFile(filepath.Join(dir, first), []byte(cut), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(filepath.Join(dir, "atlas.sum"))
	if err := migrate.Hash(dir); err != nil {
		t.Fatal(err)
	}

	second, err := migrate.Diff(ctx, cfg, fixture, "b_message_id", model.OutboxTable)
	if err != nil || second == "" {
		t.Fatalf("diff to the new outbox: %q %v", second, err)
	}
	text2, _ := os.ReadFile(filepath.Join(dir, second))
	drop, alter, view := strings.Index(string(text2), "DROP VIEW IF EXISTS outbox_messages"), strings.Index(string(text2), `ADD COLUMN "message_id"`), strings.Index(string(text2), "CREATE OR REPLACE VIEW outbox_messages")
	if drop < 0 || alter < drop || view < alter {
		t.Fatalf("the file is not the DROP VIEW, the ALTER and then the view:\n%s", text2)
	}
	if strings.Count(string(text2), "VIEW") != 2 {
		t.Errorf("want one DROP VIEW and one CREATE OR REPLACE VIEW:\n%s", text2)
	}
	// the columns carry their defaults, so PostgreSQL fills the rows that are there (G7 M1): an ADD COLUMN NOT NULL without one fails on a live table
	if !strings.Contains(string(text2), `"message_id" uuid NOT NULL DEFAULT gen_random_uuid()`) || !strings.Contains(string(text2), `"enqueued_at" timestamptz NOT NULL DEFAULT clock_timestamp()`) {
		t.Errorf("the upgrade does not give the columns their defaults:\n%s", text2)
	}
	if err := migrate.Check(ctx, cfg, fixture, model.OutboxTable); err != nil {
		t.Errorf("after the diff: %v\nthe first file:\n%s\nthe second:\n%s", err, cut, text2)
	}

	// the files applied one statement at a time (the concurrent index runs outside a transaction), the second on a table that holds a row of the previous release
	for _, name := range []string{first, second} {
		b, _ := os.ReadFile(filepath.Join(dir, name))
		for _, s := range strings.Split(string(b), ";\n") {
			if strings.TrimSpace(s) == "" {
				continue
			}
			if _, err := db.Exec(s); err != nil {
				t.Fatalf("%s: %v\n%s", name, err, s)
			}
		}
		if name == first {
			if _, err := db.Exec(`INSERT INTO z0_outbox (id, handler, resource, record_id, op, version, created_at, status, attempts, due_at)
				VALUES (gen_random_uuid(), 'h', 'order', gen_random_uuid(), 'create', 1, now(), 'pending', 0, now())`); err != nil {
				t.Fatal(err)
			}
		}
	}
	var keyed, stamped bool
	if err := db.QueryRow(`SELECT message_id IS NOT NULL, enqueued_at IS NOT NULL FROM z0_outbox`).Scan(&keyed, &stamped); err != nil || !keyed || !stamped {
		t.Errorf("the row that was there has a key %v and an instant %v (%v), want both", keyed, stamped, err)
	}
	var n int
	if err := db.QueryRow(`SELECT count(*) FROM outbox_messages`).Scan(&n); err != nil { // what Store.needTable asks of the view
		t.Fatalf("the migrated database has no view: %v", err)
	}
	if got, err := migrate.Drift(ctx, readOnly(t, u), fixture, model.OutboxTable); err != nil || len(got) != 0 {
		t.Errorf("drift of the migrated database: %v %v", got, err)
	}

	// a diff that leaves the outbox alone does not name the view
	more := append(slices.Clone(fixture), model.Resource{Name: "note", Plural: "notes", Fields: []model.Field{{Name: "body", Type: model.String, MaxLength: 100}}})
	third, err := migrate.Diff(ctx, cfg, more, "c_notes", model.OutboxTable)
	if err != nil || third == "" {
		t.Fatalf("diff of another table: %q %v", third, err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, third)); strings.Contains(string(b), "VIEW") {
		t.Errorf("a diff that leaves the outbox alone names the view:\n%s", b)
	}
}

// The view is derived from z0_outbox and has one source, so Down reverses it: an undo that changes the table starts with DROP VIEW and, when
// the table remains, ends with the view as the files before wrote it; one that drops the table ends with the drop and no view.
func TestDownOfTheOutboxDropsTheViewFirstAndRecreatesItWhenTheTableRemains(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	ddl, err := migrate.DDL(fixture, model.OutboxTable)
	if err != nil {
		t.Fatal(err)
	}
	cfg, _ := downDir(t, "20261201000000_a.sql", ddl, "20261201000001_b.sql", "ALTER TABLE z0_outbox ADD COLUMN extra text NULL;\n")

	path, found, err := migrate.Down(ctx, cfg, "partial", 1, true) // the column goes: the view the first file wrote comes back after it
	if err != nil || len(found) != 0 {
		t.Fatalf("partial undo: %q %v %v", path, found, err)
	}
	text := readFile(t, path)
	drop, col, view := strings.Index(text, "DROP VIEW IF EXISTS outbox_messages"), strings.Index(text, `DROP COLUMN "extra"`), strings.LastIndex(text, "CREATE OR REPLACE VIEW outbox_messages")
	if drop < 0 || col < drop || view < col {
		t.Errorf("want DROP VIEW, then the column, then the view:\n%s", text)
	}

	path, _, err = migrate.Down(ctx, cfg, "whole", 2, true) // the table goes: no view after it
	if err != nil {
		t.Fatal(err)
	}
	text = readFile(t, path)
	drop, tbl := strings.Index(text, "DROP VIEW IF EXISTS outbox_messages"), strings.Index(text, `DROP TABLE "z0_outbox"`)
	if drop < 0 || tbl < drop || strings.Contains(text, "CREATE OR REPLACE VIEW") {
		t.Errorf("want DROP VIEW, then the table, and no view:\n%s", text)
	}
}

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
	file, err := migrate.Diff(ctx, cfg, fixture, "z2", model.OutboxTable)
	if err != nil || file == "" {
		t.Fatalf("diff after the upgrade: %q %v", file, err)
	}
	text, _ := os.ReadFile(filepath.Join(dir, file))
	// the one column, between the drop of the view and the view made again (a diff of the outbox ends with it)
	if !strings.Contains(string(text), `ADD COLUMN "internal_by" text NULL`) || strings.Contains(strings.ReplaceAll(string(text), "DROP VIEW IF EXISTS outbox_messages", ""), "DROP") {
		t.Fatalf("the upgrade migration is not the one column:\n%s", text)
	}
	if _, err := db.Exec(`ALTER TABLE z0_outbox ADD COLUMN "internal_by" text NULL`); err != nil {
		t.Fatal(err)
	}
	if got, err := migrate.Drift(ctx, readOnly(t, u), fixture, model.OutboxTable); err != nil || len(got) != 0 {
		t.Errorf("after the column is added: %v, %v; want no difference", got, err)
	}
}
