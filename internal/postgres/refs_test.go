// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres_test

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/agentum-cloud/z0/internal/engine"
	"github.com/agentum-cloud/z0/internal/model"
)

// TestAnOrderAndTheDeleteOfItsCustomerCross: 64 times a create of an order and the delete of its customer run at once; each
// pair ends with exactly one of them refused, never both done.
func TestAnOrderAndTheDeleteOfItsCustomerCross(t *testing.T) {
	rs := model.Link([]model.Resource{
		{Name: "customer", Plural: "customers", Fields: []model.Field{{Name: "name", Type: model.String}}},
		{Name: "order", Plural: "orders", Fields: []model.Field{{Name: "customer_id", Type: model.Ref, Target: "customer", Filter: true}}},
	})
	store := newStore(t, rs)
	customer, order := rs[0], rs[1]
	var runs atomic.Int64
	for i := range 64 {
		var cid string
		if err := store.Do(t.Context(), func(tx model.Tx) error {
			c, err := engine.OpCreate(tx, customer, model.Record{"name": "c"}, model.Stamp{})
			cid = c["id"].(string)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		var created, deleted error
		var wg sync.WaitGroup
		start := make(chan struct{})
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			created = store.Do(t.Context(), func(tx model.Tx) error {
				runs.Add(1)
				_, err := engine.OpCreate(tx, order, model.Record{"customer_id": cid}, model.Stamp{})
				return err
			})
		}()
		go func() {
			defer wg.Done()
			<-start
			deleted = store.Do(t.Context(), func(tx model.Tx) error {
				runs.Add(1)
				_, _, err := engine.OpDelete(tx, customer, cid, model.Stamp{}, 0)
				return err
			})
		}()
		close(start)
		wg.Wait()
		_, unknown := errors.AsType[*engine.Invalid](created)
		_, referenced := errors.AsType[*engine.Referenced](deleted)
		if (created == nil) == (deleted == nil) || created != nil && !unknown || deleted != nil && !referenced {
			t.Fatalf("pair %d: the create gave %v, the delete gave %v: want exactly one refused", i, created, deleted)
		}
	}
	t.Logf("128 transactions ran %d times: %d retried", runs.Load(), runs.Load()-128)
}
