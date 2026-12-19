// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package migrate

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"

	"github.com/agentum-cloud/z0/internal/model"
)

// The probe of normalize needs a transaction of the database: one it cannot begin is the error, and want is left as declared.
func TestNormalizeFailsWithoutATransaction(t *testing.T) {
	t.Parallel()
	rs := []model.Resource{{Name: "sale", Plural: "sales", Fields: []model.Field{{Name: "qty", Type: model.Int},
		{Name: "total", Type: model.Int, Optional: true, Generated: true, GeneratedAs: "-", GeneratedSQL: `"qty" * 2`}}}}
	realm, err := Realm(rs)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := pgx.ParseConfig("postgres://nobody@127.0.0.1:1/none?connect_timeout=1")
	if err != nil {
		t.Fatal(err)
	}
	db := stdlib.OpenDB(*cfg)
	_ = db.Close()
	if err := normalize(context.Background(), db, realm.Schemas[0], declared(rs)); err == nil {
		t.Fatal("normalize over a closed database said nothing")
	}
	if own := declared(rs); !own["sales"]["c total"] || own["sales"]["k sales_total_check"] || len(own) != 1 {
		t.Errorf("declared: %v, want the generated total alone", own)
	}
}
