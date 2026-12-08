// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package migrate_test

import (
	"context"
	"testing"

	"github.com/agentum-cloud/z0/internal/migrate"
)

// A table of a partitioned resource with no index that leads with the partition column blocks the start (every read of a partition would
// scan the table), and Z0_SCHEMA_CHECK=warn, the one switch of the schema check, lets it go on: it is no unwaivable kind. The unique of
// a key target, (firm_id, id), leads with the column too, so the invoices (a target) need no other index.
func TestAMissingPartitionIndexStopsTheStart(t *testing.T) {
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
	gone := func() (out []migrate.Difference) {
		ds, err := migrate.Drift(ctx, db, rs)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range ds {
			if d.Kind == migrate.PartitionIndexGone {
				out = append(out, d)
			}
		}
		return out
	}
	if ds := gone(); len(ds) != 0 {
		t.Fatalf("a database made by the DDL lacks a partition index: %v", ds)
	}

	// the lines keep no index on the column but the one of the edge: drop it
	rows, err := db.QueryContext(ctx, `SELECT indexname FROM pg_indexes WHERE tablename = 'lines' AND indexdef LIKE '%(firm_id%'`)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			t.Fatal(err)
		}
		names = append(names, n)
	}
	if err := rows.Close(); err != nil || len(names) == 0 {
		t.Fatalf("the index of lines on firm_id: %v, %v", names, err)
	}
	for _, n := range names {
		if _, err := db.ExecContext(ctx, `DROP INDEX "`+n+`"`); err != nil {
			t.Fatal(err)
		}
	}
	ds := gone()
	if len(ds) != 1 || ds[0].Table != "lines" || ds[0].Name != "firm_id" || !ds[0].Kind.Blocking() || ds[0].Kind.Unwaivable() {
		t.Errorf("drift of lines with no partition index: %v", ds)
	}
}
