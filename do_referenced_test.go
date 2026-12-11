// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/agentum-cloud/z0/internal/engine"
)

// A Do deletes as a client's DELETE does: while a live record names the record, the delete is refused as Referenced (check B of the
// law of references), and once the namer is deleted it goes through.
func TestADoRefusesToDeleteARecordALiveRecordNames(t *testing.T) {
	u := scratch(t)
	schemas := []Interface{Dept{}, Transfer{}}
	var out, errs syncBuffer
	if code := run(context.Background(), []string{"ddl"}, envOf(), nil, &out, &errs, schemas, allowAllSeed(schemas)...); code != 0 {
		t.Fatalf("ddl: %d %s", code, errs.String())
	}
	exec(t, u, out.String())
	pool, err := pgxpool.New(context.Background(), u)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	a, err := New(schemas, append(allowAllSeed(schemas), WithPool(pool), quick)...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	ctx := a.carry(t.Context())
	var dept, transfer string
	if err := Do(ctx, As(ann), func(tx Tx) error {
		d, err := tx.Create("dept", map[string]any{})
		if err != nil {
			return err
		}
		dept, _ = d["id"].(string)
		tr, err := tx.Create("transfer", map[string]any{"from_id": dept, "to_id": dept})
		transfer, _ = tr["id"].(string)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	err = Do(ctx, As(ann), func(tx Tx) error { _, err := tx.Delete("dept", dept); return err })
	if _, ok := errors.AsType[*engine.Referenced](err); !ok {
		t.Errorf("a delete of a record a live record names: %v, want Referenced", err)
	}
	if err := Do(ctx, As(ann), func(tx Tx) error {
		if _, err := tx.Delete("transfer", transfer); err != nil {
			return err
		}
		_, err := tx.Delete("dept", dept)
		return err
	}); err != nil {
		t.Errorf("a delete once the namer is deleted: %v", err)
	}
}
