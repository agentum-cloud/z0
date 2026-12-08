// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package migrate_test

import (
	"context"
	"testing"

	"github.com/agentum-cloud/z0/internal/migrate"
)

// A composite key of a partitioned edge is checked at each statement; one made DEFERRABLE by hand checks at COMMIT only, so the drift check
// reports it, and it blocks the start (the engine's check and the database's agree only per statement). A database made by the DDL has none.
func TestADeferrablePartitionKeyIsDrift(t *testing.T) {
	ctx := context.Background()
	db, _ := scratch(t)
	rs := keyResources(true)
	ddl, err := migrate.DDL(rs)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, ddl); err != nil {
		t.Fatal(err)
	}
	deferred := func() (out []migrate.Difference) {
		ds, err := migrate.Drift(ctx, db, rs)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range ds {
			if d.Kind == migrate.PartitionKeyDeferred {
				out = append(out, d)
			}
		}
		return out
	}
	if ds := deferred(); len(ds) != 0 {
		t.Fatalf("a database made by the DDL has a deferrable partition key: %v", ds)
	}
	var key string
	err = db.QueryRowContext(ctx, `SELECT c.conname FROM pg_constraint c WHERE c.conrelid = 'lines'::regclass AND c.contype = 'f'
		AND EXISTS (SELECT 1 FROM pg_attribute a WHERE a.attrelid = c.conrelid AND a.attnum = ANY(c.conkey) AND a.attname = 'firm_id') LIMIT 1`).Scan(&key)
	if err != nil {
		t.Fatalf("the composite key of lines: %v", err)
	}
	if _, err := db.ExecContext(ctx, `ALTER TABLE lines ALTER CONSTRAINT "`+key+`" DEFERRABLE INITIALLY DEFERRED`); err != nil {
		t.Fatal(err)
	}
	ds := deferred()
	if len(ds) != 1 || ds[0].Table != "lines" || ds[0].Name != key || !ds[0].Kind.Blocking() || ds[0].Kind.Unwaivable() {
		t.Errorf("drift of a deferrable partition key: %v", ds)
	}
}
