// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/agentum-cloud/z0/internal/engine"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/postgres"
	"github.com/agentum-cloud/z0/internal/rest"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// TestAWriteAndTheDeleteOfItsCustomerCross: 64 times a write naming a customer (a create of an order, an update of one to name
// it, a restore of one that names it) and the delete of that customer run at once; each pair ends with exactly one of them
// refused, never both done, and at the end no live order names a deleted customer.
func TestAWriteAndTheDeleteOfItsCustomerCross(t *testing.T) {
	t.Parallel()
	rs := model.Link([]model.Resource{
		{Name: "customer", Plural: "customers", Fields: []model.Field{{Name: "name", Type: model.String}}},
		{Name: "order", Plural: "orders", Fields: []model.Field{{Name: "customer_id", Type: model.Ref, Target: "customer", Filter: true}}},
	})
	customer, order := rs[0], rs[1]
	db := newDB(t, rs)
	store, err := postgres.New(context.Background(), db, rs)
	if err != nil {
		t.Fatal(err)
	}
	do := func(fn func(tx model.Tx) error) {
		t.Helper()
		if err := store.Do(t.Context(), fn); err != nil {
			t.Fatal(err)
		}
	}
	newCustomer := func() (id string) {
		do(func(tx model.Tx) error {
			c, err := engine.OpCreate(t.Context(), tx, customer, model.Record{"name": "c"}, model.Stamp{})
			if err == nil {
				id = c["id"].(string)
			}
			return err
		})
		return id
	}
	newOrder := func(customerID string) (id string) {
		do(func(tx model.Tx) error {
			o, err := engine.OpCreate(t.Context(), tx, order, model.Record{"customer_id": customerID}, model.Stamp{})
			if err == nil {
				id = o["id"].(string)
			}
			return err
		})
		return id
	}
	// each case makes what it needs for customer cid and returns the write that names cid
	for name, write := range map[string]func(cid string) func(tx model.Tx) error{
		"create": func(cid string) func(tx model.Tx) error {
			return func(tx model.Tx) error {
				_, err := engine.OpCreate(t.Context(), tx, order, model.Record{"customer_id": cid}, model.Stamp{})
				return err
			}
		},
		"update": func(cid string) func(tx model.Tx) error {
			oid := newOrder(newCustomer()) // names another customer until the update
			return func(tx model.Tx) error {
				_, _, err := engine.OpPatch(t.Context(), tx, order, oid, model.Record{"customer_id": cid}, model.Stamp{}, 0)
				return err
			}
		},
		"restore": func(cid string) func(tx model.Tx) error {
			oid := newOrder(cid)
			do(func(tx model.Tx) error {
				_, _, err := engine.OpDelete(t.Context(), tx, order, oid, model.Stamp{}, 0)
				return err
			})
			return func(tx model.Tx) error {
				_, _, err := engine.OpRestore(t.Context(), tx, order, oid, model.Stamp{}, 0)
				return err
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			var runs atomic.Int64
			for i := range 64 {
				cid := newCustomer()
				w := write(cid)
				var wrote, deleted error
				var wg sync.WaitGroup
				start := make(chan struct{})
				wg.Add(2)
				go func() {
					defer wg.Done()
					<-start
					wrote = store.Do(t.Context(), func(tx model.Tx) error { runs.Add(1); return w(tx) })
				}()
				go func() {
					defer wg.Done()
					<-start
					deleted = store.Do(t.Context(), func(tx model.Tx) error {
						runs.Add(1)
						_, _, err := engine.OpDelete(t.Context(), tx, customer, cid, model.Stamp{}, 0)
						return err
					})
				}()
				close(start)
				wg.Wait()
				_, unknown := errors.AsType[*engine.Invalid](wrote)
				_, referenced := errors.AsType[*engine.Referenced](deleted)
				if (wrote == nil) == (deleted == nil) || wrote != nil && !unknown || deleted != nil && !referenced {
					t.Fatalf("pair %d: the %s gave %v, the delete gave %v: want exactly one refused", i, name, wrote, deleted)
				}
			}
			t.Logf("%s: 128 transactions ran %d times: %d retried", name, runs.Load(), runs.Load()-128)
		})
	}
	var bad int
	if err := db.QueryRow(t.Context(), `SELECT count(*) FROM orders o JOIN customers c ON c.id = o.customer_id
		WHERE o.deleted_at IS NULL AND c.deleted_at IS NOT NULL`).Scan(&bad); err != nil || bad != 0 {
		t.Fatalf("live orders that name a deleted customer: %d (%v)", bad, err)
	}
}

// ghostWriter is a Store whose writes skip the engine and insert an order that names a customer nobody made.
type ghostWriter struct {
	model.Store
	s *postgres.Store
}

func (g ghostWriter) Do(ctx context.Context, _ func(model.Tx) error) error {
	return g.s.RunForTest(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, "INSERT INTO orders (id, version, created_at, updated_at, customer_id) VALUES (gen_random_uuid(), 1, now(), now(), gen_random_uuid())")
		return err
	})
}

// TestTheForeignKeyIsNoAnswer: a reference the checks of the engine missed is stopped by the foreign key (23503), and the client
// learns of it as a server fault (500), never as a 400 or 409.
func TestTheForeignKeyIsNoAnswer(t *testing.T) {
	t.Parallel()
	rs := model.Link([]model.Resource{
		{Name: "customer", Plural: "customers", Fields: []model.Field{{Name: "name", Type: model.String}}},
		{Name: "order", Plural: "orders", Fields: []model.Field{{Name: "customer_id", Type: model.Ref, Target: "customer", Filter: true}}},
	})
	s, err := postgres.New(t.Context(), newDB(t, rs), rs)
	if err != nil {
		t.Fatal(err)
	}
	err = ghostWriter{s, s}.Do(t.Context(), nil)
	if pe, ok := errors.AsType[*pgconn.PgError](err); !ok || pe.Code != "23503" {
		t.Fatalf("an order that names no customer: %v", err)
	}
	h, err := rest.Handler(rs, ghostWriter{s, s})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("POST", "/orders", strings.NewReader(`{"customer_id":"00000000-0000-4000-8000-000000000000"}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusInternalServerError || !strings.Contains(w.Body.String(), "internal_error") {
		t.Errorf("a foreign key violation: %d %s", w.Code, w.Body)
	}
}
