// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import (
	"context"
	"slices"
	"sync/atomic"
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

// A seat written through CreateIfAbsentOn drops the list of partitions at the write, before the Matches of its handlers read: a Match that
// reads the bills, in the transaction of a person who has read her list before (the memo holds firm A only), sees the bills of firm C
// once her seat in C is written. The drop at the end of the commit comes too late for the Match, and the person's next create is
// admitted either way, so only what the Match reads tells the two apart.
func TestACreateIfAbsentOnOfASeatDropsTheListBeforeTheMatches(t *testing.T) {
	var seen atomic.Int32
	a := ptDBApp(t, WithHandler(Handler{Name: "rec", Func: (&sink{}).handle, Resources: []string{"pt_seat"}, Match: func(ctx context.Context, _ Request) []string {
		recs, err := ReaderFrom(ctx).List("pt_bill", 100)
		if err != nil {
			panic(err)
		}
		seen.Store(int32(len(recs)))
		return []string{"m"}
	}}))
	ctx := a.carry(t.Context())
	var firmA, firmC, pia, quin string
	if err := Do(ctx, As(ann), func(tx Tx) error {
		mk := func(resource string, rec map[string]any) string {
			out, err := tx.Create(resource, rec)
			if err != nil {
				t.Fatalf("setup %s: %v", resource, err)
			}
			return out["id"].(string)
		}
		firmA, firmC = mk("pt_firm", map[string]any{"name": "A"}), mk("pt_firm", map[string]any{"name": "C"})
		pia, quin = mk("pt_person", map[string]any{"name": "pia"}), mk("pt_person", map[string]any{"name": "quin"})
		mk("pt_seat", map[string]any{"user_id": pia, "firm_id": firmA})
		mk("pt_seat", map[string]any{"user_id": quin, "firm_id": firmC})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := Do(ctx, As(Principal{Actor: quin, Kind: KindPerson}), func(tx Tx) error {
		_, err := tx.Create("pt_bill", map[string]any{"total": 1, "number": "c1", "firm_id": firmC})
		return err
	}); err != nil {
		t.Fatalf("quin's bill in C: %v", err)
	}
	if err := Do(ctx, As(Principal{Actor: pia, Kind: KindPerson}), func(tx Tx) error {
		if _, err := tx.Create("pt_bill", map[string]any{"total": 1, "number": "a1", "firm_id": firmA}); err != nil { // the list [A] is read and kept
			return err
		}
		seen.Store(-1)
		if _, made, err := tx.CreateIfAbsentOn("pt_seat", "user_id,firm_id", map[string]any{"user_id": pia, "firm_id": firmC}); err != nil || !made {
			t.Fatalf("pia's seat in C: made %v, %v", made, err)
		}
		if n := seen.Load(); n != 2 {
			t.Errorf("a Match of the seat's handler read %d bills, want 2 (the bill of A and the bill of C): the list was not dropped at the write", n)
		}
		_, err := tx.Create("pt_bill", map[string]any{"total": 1, "number": "c2", "firm_id": firmC})
		return err
	}); err != nil {
		t.Fatalf("pia's bill in C after her seat: %v", err)
	}
}
