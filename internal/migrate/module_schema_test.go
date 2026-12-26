// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package migrate_test

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/migrate"
	"github.com/agentum-cloud/z0/internal/model"
)

var sqlBlock = regexp.MustCompile("(?s)```sql\n(CREATE SCHEMA identity;.*?)```")

// Hand-written tables go in a schema of their own (docs/schema.md, "An app's own hand-written tables go in a schema of their
// own"): the SQL of the doc, as a hand-written file beside the generated ones, survives Check, Diff and Lint, also
// when a resource it points to changes later and when the module adds a file in a later version; the same table in
// `public` is dropped.
func TestAModuleShipsItsTablesInASchemaOfItsOwn(t *testing.T) {
	t.Parallel()
	doc, err := os.ReadFile("../../docs/schema.md")
	if err != nil {
		t.Fatal(err)
	}
	m := sqlBlock.FindSubmatch(doc)
	if m == nil {
		t.Fatal("docs/schema.md has no sql block starting CREATE SCHEMA identity;")
	}
	rs := []model.Resource{{Name: "account", Plural: "accounts", Fields: []model.Field{{Name: "name", Type: model.String, MaxLength: 100}}}}
	_, devURL := scratch(t)
	cfg := migrate.Config{Dir: t.TempDir(), DevURL: devURL}
	ctx := context.Background()
	if _, err := migrate.Diff(ctx, cfg, rs, "a_accounts"); err != nil {
		t.Fatal(err)
	}
	put := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(cfg.Dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := migrate.Hash(cfg.Dir); err != nil {
			t.Fatal(err)
		}
	}
	clean := func(rs []model.Resource, when string) {
		t.Helper()
		if err := migrate.Check(ctx, cfg, rs); err != nil {
			t.Fatalf("%s: Check: %v", when, err)
		}
		if f, err := migrate.Diff(ctx, cfg, rs, "noop"); err != nil || f != "" {
			t.Fatalf("%s: Diff wrote %q, %v", when, f, err)
		}
		if ds, err := migrate.Lint(ctx, cfg, 0); err != nil || len(ds) != 0 {
			t.Fatalf("%s: Lint: %v, %v", when, ds, err)
		}
	}
	put("20990101000000_identity.sql", string(m[1]))
	clean(rs, "module file")

	// a later version of the module adds a file; a resource it points to gains a field
	put("20990101000100_identity_otp.sql", "CREATE TABLE identity.otp (id uuid PRIMARY KEY, user_id uuid NOT NULL REFERENCES identity.password (account_id), expires_at timestamptz NOT NULL);\n")
	clean(rs, "module upgrade")
	rs[0].Fields = append(rs[0].Fields, model.Field{Name: "nick", Type: model.String, MaxLength: 100, Optional: true})
	f, err := migrate.Diff(ctx, cfg, rs, "b_nick")
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(cfg.Dir, f)); strings.Contains(string(b), "identity") || strings.Contains(string(b), "DROP") || !strings.Contains(string(b), "ADD COLUMN") {
		t.Errorf("the diff of the resource touches the module:\n%s", b)
	}
	clean(rs, "resource change")

	// the files make a database where one SERIALIZABLE transaction reads the resource and the module table together
	db, _ := scratch(t)
	for _, f := range sqlFiles(t, cfg.Dir) {
		b, _ := os.ReadFile(f)
		if _, err := db.ExecContext(ctx, string(b)); err != nil {
			t.Fatalf("%s: %v", f, err)
		}
	}
	tx, err := db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	id := "11111111-1111-4111-8111-111111111111"
	for _, q := range []string{
		"INSERT INTO accounts (id, version, name, created_at, updated_at) VALUES ('" + id + "', 1, 'Ann', now(), now())",
		"INSERT INTO identity.password (account_id, hash) VALUES ('" + id + "', 'x')",
	} {
		if _, err := tx.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	var name string
	if err := tx.QueryRowContext(ctx, "SELECT a.name FROM accounts a JOIN identity.password p ON p.account_id = a.id").Scan(&name); err != nil || name != "Ann" {
		t.Errorf("%q, %v", name, err)
	}

	// the same table in public is dropped
	pub := migrate.Config{Dir: t.TempDir(), DevURL: devURL}
	if _, err := migrate.Diff(ctx, pub, rs, "a_accounts"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pub.Dir, "20990101000000_identity.sql"), []byte("CREATE TABLE identity_password (account_id uuid PRIMARY KEY, hash text NOT NULL);\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := migrate.Hash(pub.Dir); err != nil {
		t.Fatal(err)
	}
	if err := migrate.Check(ctx, pub, rs); err == nil || !strings.Contains(err.Error(), `drop "identity_password" table`) {
		t.Errorf("a table in public: Check said %v", err)
	}
}
