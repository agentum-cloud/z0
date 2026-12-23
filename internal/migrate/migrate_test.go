// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package migrate_test

import (
	"context"
	"strings"
	"testing"

	"ariga.io/atlas/sql/postgres"
	"ariga.io/atlas/sql/schema"

	"github.com/agentum-cloud/z0/internal/migrate"
	"github.com/agentum-cloud/z0/internal/model"
)

// fixture has every kind of index: Filter, Sort, Unique, and a type of each family.
var fixture = []model.Resource{
	{Name: "order", Plural: "orders", Fields: []model.Field{
		{Name: "number", Type: model.String, MaxLength: 100, Filter: true},
		{Name: "total", Type: model.Int, Optional: true, Filter: true},
		{Name: "paid", Type: model.Bool, Optional: true, Filter: true},
		{Name: "placed_at", Type: model.Time, Optional: true, Filter: true},
		{Name: "contact", Type: model.Email, Optional: true, Filter: true},
		{Name: "phone", Type: model.Phone, Optional: true},
	}},
	{Name: "product", Plural: "products", Fields: []model.Field{
		{Name: "sku", Type: model.String, MaxLength: 100, Unique: true},
		{Name: "rank", Type: model.Int, Sort: true},
	}},
}

// A column is "name type NULL|NOT NULL"; an index is "name (cols) [unique] [live]".
func shape(s *schema.Schema, table string) (cols, idx []string, pk string) {
	t, _ := s.Table(table)
	for _, c := range t.Columns {
		typ, _ := postgres.FormatType(c.Type.Type)
		null := "NOT NULL"
		if c.Type.Null {
			null = "NULL"
		}
		cols = append(cols, c.Name+" "+typ+" "+null)
	}
	for _, i := range t.Indexes {
		var parts []string
		for _, p := range i.Parts {
			parts = append(parts, p.C.Name)
		}
		d := i.Name + " (" + strings.Join(parts, ", ") + ")"
		if i.Unique {
			d += " unique"
		}
		for _, a := range i.Attrs {
			if p, ok := a.(*postgres.IndexPredicate); ok {
				d += " WHERE " + p.P
			}
		}
		idx = append(idx, d)
	}
	for _, c := range t.PrimaryKey.Parts {
		pk += c.C.Name + " "
	}
	return cols, idx, pk
}

func TestRealmHasTheColumnsAndIndexesOfTheOldDDL(t *testing.T) {
	t.Parallel()
	realm, err := migrate.Realm(fixture)
	if err != nil {
		t.Fatal(err)
	}
	cols, idx, pk := shape(realm.Schemas[0], "orders")
	wantCols := `id uuid NOT NULL|version bigint NOT NULL|created_at timestamptz NOT NULL|updated_at timestamptz NOT NULL|created_by text NULL|created_kind text NULL|created_via text NULL|updated_by text NULL|deleted_at timestamptz NULL|deleted_by text NULL|number text NOT NULL|total bigint NULL|paid boolean NULL|placed_at timestamptz NULL|contact text NULL|phone text NULL`
	const live = " WHERE (deleted_at IS NULL)"
	wantIdx := "orders_created_at_id_idx (created_at, id)" + live + "|orders_updated_at_id_idx (updated_at, id)" + live +
		"|orders_number_created_at_id_idx (number, created_at, id)" + live + "|orders_total_created_at_id_idx (total, created_at, id)" + live +
		"|orders_paid_created_at_id_idx (paid, created_at, id)" + live + "|orders_placed_at_created_at_id_idx (placed_at, created_at, id)" + live +
		"|orders_contact_created_at_id_idx (contact, created_at, id)" + live
	if got := strings.Join(cols, "|"); got != wantCols {
		t.Errorf("orders columns:\n%s\nwant\n%s", got, wantCols)
	}
	if got := strings.Join(idx, "|"); got != wantIdx {
		t.Errorf("orders indexes:\n%s\nwant\n%s", got, wantIdx)
	}
	if pk != "id " {
		t.Errorf("orders primary key %q", pk)
	}
	_, idx, _ = shape(realm.Schemas[0], "products")
	if want := "products_sku_key (sku) unique" + live + "|products_created_at_id_idx (created_at, id)" + live + "|products_updated_at_id_idx (updated_at, id)" + live + "|products_rank_id_idx (rank, id)" + live; strings.Join(idx, "|") != want {
		t.Errorf("products indexes:\n%s\nwant\n%s", strings.Join(idx, "|"), want)
	}
	cols, idx, pk = shape(realm.Schemas[0], "z0_idempotency")
	if len(cols) != 5 || cols[0] != "actor text NOT NULL" || cols[3] != "value bytea NOT NULL" || pk != "actor key " || strings.Join(idx, "") != "z0_idempotency_created_at_idx (created_at)" {
		t.Errorf("keys table: %v %v %q", cols, idx, pk)
	}
}

func TestDDLRejectsWhatValidateRejects(t *testing.T) {
	t.Parallel()
	if _, err := migrate.DDL([]model.Resource{{Name: "Bad"}}); err == nil {
		t.Error("an invalid resource should be refused")
	}
}

// TestTheDDLMakesTheRealm applies the DDL to a database of its own and has Atlas
// inspect it back: no difference to the Realm means the tables are the ones the
// stores need.
func TestTheDDLMakesTheRealm(t *testing.T) {
	t.Parallel()
	db, _ := scratch(t)
	ctx := context.Background()
	ddl, err := migrate.DDL(fixture)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, ddl); err != nil {
		t.Fatalf("%v\n%s", err, ddl)
	}
	sameAsRealm(t, db, fixture)
}
