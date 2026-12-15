// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package rest

import (
	"fmt"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/testdb"
)

// Law Reference.cascade_is_chain, SetWrite (18.7: the children of a cascade count against no bound of writes, a request's either): two customers
// of 600 lines each go in one batch, every line with them.
func TestABatchBoundsTheCascadesOfAllItsOperationsTogether(t *testing.T) {
	t.Parallel()
	cust := model.Resource{Name: "customer", Plural: "customers", Fields: []model.Field{{Name: "name", Type: model.String}}}
	line := model.Resource{Name: "line", Plural: "lines", Fields: []model.Field{{Name: "customer_id", Type: model.Ref, Target: "customer", Filter: true, Cascade: true}}}
	rs := []model.Resource{cust, line}
	store := testdb.NewStore(t, rs...)
	var ids [2]string
	if err := store.Do(t.Context(), func(tx model.Tx) error {
		for i := range ids {
			c := model.NewRecord(model.Record{"name": fmt.Sprint("c", i)}, model.Stamp{})
			ids[i] = c["id"].(string)
			if err := tx.Insert("customer", c); err != nil {
				return err
			}
			for range 600 {
				if err := tx.Insert("line", model.NewRecord(model.Record{"customer_id": ids[i]}, model.Stamp{})); err != nil {
					return err
				}
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	h, err := Handler(rs, store)
	if err != nil {
		t.Fatal(err)
	}
	h = versioned(h)
	if code, _, body := batch(h, "customers", fmt.Sprintf(`{"op":"delete","id":%q},{"op":"delete","id":%q}`, ids[0], ids[1])); code != 200 {
		t.Fatalf("two cascading deletes of 600 lines in one batch: %d %s", code, body)
	}
	for _, id := range ids {
		if w := do(h, "GET", "/customers/"+id, ""); w.Code != 404 {
			t.Errorf("a customer after the batch: %d, want it gone", w.Code)
		}
	}
	if err := store.Do(t.Context(), func(tx model.Tx) error {
		left, err := tx.List("line", model.Query{SortField: "created_at", SortType: model.Time, Limit: 1})
		if len(left) != 0 {
			t.Error("a line is live after the batch")
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
}
