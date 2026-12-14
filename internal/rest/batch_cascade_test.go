// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package rest

import (
	"fmt"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/testdb"
)

// Law Reference.cascade_is_chain (the bound of a request, review of G5-C): the 1,000 inner writes of a cascade are the REQUEST's, every
// operation of a /batch together: two customers of 600 lines each go in two batches, and in one batch the second is 409 referenced and
// the batch is undone whole.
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
	code, r, body := batch(h, "customers", fmt.Sprintf(`{"op":"delete","id":%q},{"op":"delete","id":%q}`, ids[0], ids[1]))
	if code != 409 || len(r.Errors) != 1 || r.Errors[0].Index != 1 || !strings.Contains(body, "a POST /batch counting as one request") {
		t.Fatalf("two cascading deletes of 600 lines in one batch: %d %s", code, body)
	}
	if w := do(h, "GET", "/customers/"+ids[0], ""); w.Code != 200 {
		t.Errorf("the first customer after the refused batch: %d, want it live (the batch is all or none)", w.Code)
	}
	for _, id := range ids {
		if code, _, body := batch(h, "customers", fmt.Sprintf(`{"op":"delete","id":%q}`, id)); code != 200 {
			t.Errorf("a batch of one cascading delete of 600 lines: %d %s", code, body)
		}
	}
}
