// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

// ptDBApp is the partitioned app of the Pt schemas on a scratch PostgreSQL database, with an allow-all table for each resource.
func ptDBApp(t *testing.T, opts ...Option) *App {
	t.Helper()
	u := scratch(t)
	schemas := ptApp()
	all := append(allowTables(schemas...), ptStrict())
	var out, errs syncBuffer
	if code := run(context.Background(), []string{"ddl"}, envOf(), nil, &out, &errs, schemas, append(slices.Clone(all), opts...)...); code != 0 {
		t.Fatalf("ddl: %d %s", code, errs.String())
	}
	exec(t, u, out.String())
	pool, err := pgxpool.New(context.Background(), u)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	a, err := New(schemas, append(all, append([]Option{WithPool(pool), quick}, opts...)...)...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	return a
}

// A seat made by CreateIfAbsentOn changes the list of partitions of its member for the rest of the transaction, as a seat made by Create does:
// a person who has read her list (a bill made in firm A keeps it) and then makes her own seat in firm C, in the same Do, may make a bill in
// C next. A seat that is already hers (a taken key: nothing is made) changes nothing.
func TestACreateIfAbsentOnOfASeatChangesTheListForTheNextWrite(t *testing.T) {
	a := ptDBApp(t)
	ctx := a.carry(t.Context())
	var firmA, firmC, pia string
	if err := Do(ctx, As(ann), func(tx Tx) error {
		mk := func(resource string, rec map[string]any) string {
			out, err := tx.Create(resource, rec)
			if err != nil {
				t.Fatalf("setup %s: %v", resource, err)
			}
			return out["id"].(string)
		}
		firmA, firmC = mk("pt_firm", map[string]any{"name": "A"}), mk("pt_firm", map[string]any{"name": "C"})
		pia = mk("pt_person", map[string]any{"name": "pia"})
		mk("pt_seat", map[string]any{"user_id": pia, "firm_id": firmA})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	err := Do(ctx, As(Principal{Actor: pia, Kind: KindPerson}), func(tx Tx) error {
		bill := func(number, firm string) error {
			_, err := tx.Create("pt_bill", map[string]any{"total": 1, "number": number, "firm_id": firm})
			return err
		}
		if err := bill("a1", firmA); err != nil { // the list [A] is read and kept
			return err
		}
		if _, made, err := tx.CreateIfAbsentOn("pt_seat", "user_id,firm_id", map[string]any{"user_id": pia, "firm_id": firmC}); err != nil || !made {
			t.Fatalf("pia's seat in C: made %v, %v", made, err)
		}
		if err := bill("c1", firmC); err != nil {
			t.Errorf("a bill in C after her seat was made: %v, want it admitted", err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
