// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package migrate_test

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/migrate"
	"github.com/agentum-cloud/z0/internal/model"
)

// TestDiffMakesTheTrigramIndex: a directory that made the btree an older release searched by gets one file that makes the extension first, then
// the new index CONCURRENTLY, outside a transaction, and drops the old one; the directory then reaches the declarations, lint has nothing
// to say, a second diff writes nothing, and the way back makes the old index again.
func TestDiffMakesTheTrigramIndex(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	plain := []model.Resource{{Name: "book", Plural: "books", Fields: []model.Field{{Name: "title", Type: model.String, MaxLength: 100, Filter: true}}}}
	searched := []model.Resource{{Name: "book", Plural: "books", Fields: []model.Field{{Name: "title", Type: model.String, MaxLength: 100, Filter: true, Search: true}}}}
	ddl, err := migrate.DDL(plain)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(ddl, "EXTENSION") {
		t.Errorf("an app that searches nothing gets an extension:\n%s", ddl)
	}
	cfg, _ := downDir(t, "20261201000000_a.sql", ddl+"ALTER TABLE books ADD COLUMN title_fold text;\n"+
		"CREATE INDEX books_title_fold_idx ON books (title_fold text_pattern_ops) WHERE deleted_at IS NULL;\n")
	if err := migrate.Check(ctx, cfg, searched); err == nil {
		t.Error("the btree of an older release reaches the declarations")
	}
	file, err := migrate.Diff(ctx, cfg, searched, "search")
	if err != nil || file == "" {
		t.Fatalf("%q, %v", file, err)
	}
	text := readFile(t, filepath.Join(cfg.Dir, file))
	at := -1
	for _, want := range []string{"-- atlas:txmode none", "CREATE EXTENSION IF NOT EXISTS pg_trgm;", `INDEX CONCURRENTLY "books_title_fold_trgm_idx" ON "books" USING GIN ("title_fold" gin_trgm_ops) WHERE (deleted_at IS NULL);`} {
		i := strings.Index(text, want)
		if i <= at {
			t.Errorf("no %q, or not in its place, in\n%s", want, text)
		}
		at = i
	}
	if !strings.Contains(text, `DROP INDEX "books_title_fold_idx"`) || strings.Contains(text, "ALTER TABLE") {
		t.Errorf("the file does not replace the index alone:\n%s", text)
	}
	if err := migrate.Check(ctx, cfg, searched); err != nil {
		t.Errorf("check: %v", err)
	}
	if ds, err := migrate.Lint(ctx, cfg, 1); err != nil || len(ds) != 0 {
		t.Errorf("lint: %v, %v", ds, err)
	}
	if again, err := migrate.Diff(ctx, cfg, searched, "again"); err != nil || again != "" {
		t.Errorf("a second diff wrote %q, %v", again, err)
	}
	path, found, err := migrate.Down(ctx, cfg, "back", 1, false)
	if err != nil || len(found) != 0 {
		t.Fatalf("down: %v %v", found, err)
	}
	if back := readFile(t, path); !strings.Contains(back, `"books_title_fold_idx" ON "books" ("title_fold" text_pattern_ops)`) || !strings.Contains(back, `DROP INDEX "books_title_fold_trgm_idx"`) || strings.Contains(back, "EXTENSION") {
		t.Errorf("the way back:\n%s", back)
	}

	// the extension in a schema of its own, made by a file written by hand, as some hosts keep it: the operator class is the same one
	aside, _ := downDir(t, "20261201000000_a.sql", "CREATE SCHEMA extensions;\nCREATE EXTENSION pg_trgm SCHEMA extensions;\n"+ddl)
	aside.DevURL += map[bool]string{true: "&", false: "?"}[strings.Contains(aside.DevURL, "?")] + "search_path=public,extensions"
	if file, err = migrate.Diff(ctx, aside, searched, "search"); err != nil || file == "" {
		t.Fatalf("the extension in a schema of its own: %q, %v", file, err)
	}
	if err := migrate.Check(ctx, aside, searched); err != nil {
		t.Errorf("check, the extension in a schema of its own: %v", err)
	}
	if again, err := migrate.Diff(ctx, aside, searched, "again"); err != nil || again != "" {
		t.Errorf("a second diff, the extension in a schema of its own, wrote %q, %v", again, err)
	}

	// an index of a hand that a later file drops is made again by the way back, though the schema of its class is on no search_path
	hand, _ := downDir(t, "20261201000000_a.sql", "CREATE SCHEMA extensions;\nCREATE EXTENSION pg_trgm SCHEMA extensions;\nCREATE TABLE t (n text);\nCREATE INDEX t_n ON t USING gin (n extensions.gin_trgm_ops);\n",
		"20261202000000_b.sql", "DROP INDEX t_n;\n")
	if path, _, err = migrate.Down(ctx, hand, "back", 1, true); err != nil {
		t.Errorf("the way back of a dropped index whose class is in another schema: %v", err)
	} else if back := readFile(t, path); !strings.Contains(back, "extensions") {
		t.Errorf("the class lost its schema:\n%s", back)
	}

	// the DDL of a new database: the extension comes before the table whose index needs it
	if ddl, err = migrate.DDL(searched); err != nil {
		t.Fatal(err)
	}
	if e, i := strings.Index(ddl, "CREATE EXTENSION"), strings.Index(ddl, "gin_trgm_ops"); e < 0 || i < e {
		t.Errorf("the DDL does not make the extension first:\n%s", ddl)
	}
	db, _ := scratch(t)
	if _, err := db.ExecContext(ctx, ddl); err != nil {
		t.Fatal(err)
	}
	sameAsRealm(t, db, searched)
}
