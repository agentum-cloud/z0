// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package migrate_test

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/migrate"
	"github.com/agentum-cloud/z0/internal/model"
)

// The two file tables are in the DDL only when they are passed (an app with a File field passes them): the status is a CHECK, the chunks
// carry the foreign key that cascades, and a File field's column has a key to the files.
func TestFileTablesExistOnlyWhenAskedFor(t *testing.T) {
	t.Parallel()
	plain, err := migrate.DDL(fixture)
	if err != nil {
		t.Fatal(err)
	}
	with, err := migrate.DDL(fixture, model.FilesTable, model.FileChunksTable)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(plain, "z0_file") {
		t.Errorf("the DDL of an app with no File field has the file tables:\n%s", plain)
	}
	for _, want := range []string{`CREATE TABLE "z0_files"`, `CREATE TABLE "z0_file_chunks"`, `"status" text NOT NULL`, `"created_by" text NOT NULL`,
		`CHECK (status = ANY (ARRAY['pending'::text, 'stored'::text, 'doomed'::text]))`, `ON DELETE CASCADE`, `"z0_files_status_created_at_idx"`} {
		if !strings.Contains(with, want) {
			t.Errorf("no %q in\n%s", want, with)
		}
	}
}

// a database made from the DDL of the file tables has no drift (the check and the cascade read back as written)
func TestDriftOfTheFileTables(t *testing.T) {
	t.Parallel()
	db, u := scratch(t)
	ddl, err := migrate.DDL(fixture, model.FilesTable, model.FileChunksTable)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ddl); err != nil {
		t.Fatal(err)
	}
	if got, err := migrate.Drift(context.Background(), readOnly(t, u), fixture, model.FilesTable, model.FileChunksTable); err != nil || len(got) != 0 {
		t.Errorf("drift of the file tables: %v, %v", got, err)
	}
	// the names before 0.5.0 (state) are refused at the start, and the two renames of the CHANGELOG bring them level
	old := `ALTER TABLE z0_files RENAME COLUMN status TO state; ALTER INDEX z0_files_status_created_at_idx RENAME TO z0_files_state_created_at_idx`
	if _, err := db.Exec(old); err != nil {
		t.Fatal(err)
	}
	got, err := migrate.Drift(context.Background(), readOnly(t, u), fixture, model.FilesTable, model.FileChunksTable)
	if err != nil || !slices.ContainsFunc(got, func(d migrate.Difference) bool { return d.Name == "status" && d.Kind.Blocking() }) {
		t.Errorf("z0_files with the column state: %v, %v; want a blocking difference on status", got, err)
	}
	if _, err := db.Exec(`ALTER TABLE z0_files RENAME COLUMN state TO status; ALTER INDEX z0_files_state_created_at_idx RENAME TO z0_files_status_created_at_idx`); err != nil {
		t.Fatal(err)
	}
	if got, err := migrate.Drift(context.Background(), readOnly(t, u), fixture, model.FilesTable, model.FileChunksTable); err != nil || len(got) != 0 {
		t.Errorf("after the renames of the CHANGELOG: %v, %v", got, err)
	}
}
