// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package migrate_test

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/migrate"
	"github.com/agentum-cloud/z0/internal/model"
)

// edges is an order that names a customer, listed before it is declared, so the DDL must put the tables in order.
var edges = model.Link([]model.Resource{
	{Name: "order", Plural: "orders", Fields: []model.Field{{Name: "customer_id", Type: model.Ref, Target: "customer", Filter: true}}},
	{Name: "customer", Plural: "customers", Fields: []model.Field{{Name: "name", Type: model.String, MaxLength: 100}}},
})

// TestTheDDLHasTheForeignKey: the golden file holds the key and the index of the column, the DDL runs on PostgreSQL, and the
// database it makes has no difference to the Realm.
func TestTheDDLHasTheForeignKey(t *testing.T) {
	ddl, err := migrate.DDL(edges)
	if err != nil {
		t.Fatal(err)
	}
	const golden = "testdata/edges.sql"
	if os.Getenv("Z0_UPDATE") != "" {
		if err := os.WriteFile(golden, []byte(ddl), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}
	if ddl != string(want) {
		t.Errorf("the DDL differs from %s (Z0_UPDATE=1 rewrites it):\n%s", golden, ddl)
	}
	if !strings.Contains(ddl, `FOREIGN KEY ("customer_id") REFERENCES "customers" ("id")`) || !strings.Contains(ddl, `"orders_customer_id_created_at_id_idx"`) {
		t.Errorf("no foreign key or no index in\n%s", ddl)
	}
	db, _ := scratch(t)
	if _, err := db.ExecContext(context.Background(), ddl); err != nil {
		t.Fatalf("%v\n%s", err, ddl)
	}
	sameAsRealm(t, db, edges)

	// a database that lost the key is told so, and it is no reason to stop the start
	if _, err := db.ExecContext(context.Background(), `ALTER TABLE orders DROP CONSTRAINT orders_customer_id_fkey`); err != nil {
		t.Fatal(err)
	}
	ds, err := migrate.Drift(context.Background(), db, edges)
	if err != nil {
		t.Fatal(err)
	}
	if len(ds) != 1 || ds[0].Kind != migrate.ForeignKeyMissing || ds[0].Kind.Blocking() {
		t.Errorf("drift of a missing foreign key: %v", ds)
	}
}
