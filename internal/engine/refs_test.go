// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package engine_test

import (
	"errors"
	"testing"

	"github.com/agentum-cloud/z0/internal/engine"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/testdb"
)

const ghost = "11111111-2222-4333-8444-555555555555" // a v4 id nobody has

// shop is customers, orders that name a customer, and employees that name a manager among themselves.
func shop(t *testing.T) ([]model.Resource, model.Store) {
	rs := model.Link([]model.Resource{
		{Name: "customer", Plural: "customers", Fields: []model.Field{{Name: "name", Type: model.String}}},
		{Name: "order", Plural: "orders", Fields: []model.Field{{Name: "customer_id", Type: model.Ref, Target: "customer", Filter: true}}},
		{Name: "employee", Plural: "employees", Fields: []model.Field{{Name: "manager_id", Type: model.Ref, Target: "employee", Optional: true, Filter: true}}},
	})
	return rs, testdb.NewStore(t, rs...)
}

func TestReferencesAreChecked(t *testing.T) {
	rs, store := shop(t)
	customer, order, employee := rs[0], rs[1], rs[2]
	by := model.Stamp{}
	err := store.Do(t.Context(), func(tx model.Tx) error {
		// check A: a create, an update, a patch name a live target
		_, err := engine.OpCreate(t.Context(), tx, order, model.Record{"customer_id": ghost}, by)
		if inv, ok := errors.AsType[*engine.Invalid](err); !ok || inv.Code != model.CodeUnknownReference || inv.Errs[0].Field != "/customer_id" {
			t.Errorf("an order of a customer nobody has: %v", err)
		}
		c, err := engine.OpCreate(t.Context(), tx, customer, model.Record{"name": "a"}, by)
		if err != nil {
			return err
		}
		cid := c["id"].(string)
		o, err := engine.OpCreate(t.Context(), tx, order, model.Record{"customer_id": cid}, by)
		if err != nil {
			t.Errorf("an order of a customer: %v", err)
			return nil
		}
		if _, _, err := engine.OpUpdate(t.Context(), tx, order, o["id"].(string), model.Record{"customer_id": ghost}, by, 0); err == nil {
			t.Error("an update to a customer nobody has")
		}
		if _, _, err := engine.OpPatch(t.Context(), tx, order, o["id"].(string), model.Record{"customer_id": ghost}, by, 0); err == nil {
			t.Error("a patch to a customer nobody has")
		}
		// check B: the customer cannot go while the order names it
		_, _, err = engine.OpDelete(t.Context(), tx, customer, cid, by, 0)
		if ref, ok := errors.AsType[*engine.Referenced](err); !ok || ref.Resource != "order" || ref.Field != "customer_id" {
			t.Errorf("a delete of a customer that an order names: %v", err)
		}
		// the order goes, then the customer; the order cannot come back to a deleted customer
		if _, _, err := engine.OpDelete(t.Context(), tx, order, o["id"].(string), by, 0); err != nil {
			t.Errorf("a delete of an order: %v", err)
		}
		if _, _, err := engine.OpDelete(t.Context(), tx, customer, cid, by, 0); err != nil {
			t.Errorf("a delete of a customer no order names: %v", err)
		}
		if _, _, err := engine.OpRestore(t.Context(), tx, order, o["id"].(string), by, 0); !errors.As(err, new(*engine.Invalid)) {
			t.Errorf("a restore of an order whose customer is deleted: %v", err)
		}
		if _, _, err := engine.OpRestore(t.Context(), tx, customer, cid, by, 0); err != nil {
			t.Errorf("a restore of a customer: %v", err)
		}
		if _, _, err := engine.OpRestore(t.Context(), tx, order, o["id"].(string), by, 0); err != nil {
			t.Errorf("a restore of an order whose customer is back: %v", err)
		}

		// a record that names itself, and two that name each other, can still be deleted and restored
		boss, err := engine.OpCreate(t.Context(), tx, employee, model.Record{}, by)
		if err != nil {
			return err
		}
		bid := boss["id"].(string)
		if _, _, err := engine.OpPatch(t.Context(), tx, employee, bid, model.Record{"manager_id": bid}, by, 0); err != nil {
			t.Errorf("an employee that names itself: %v", err)
		}
		if _, _, err := engine.OpDelete(t.Context(), tx, employee, bid, by, 0); err != nil {
			t.Errorf("a delete of an employee that names itself: %v", err)
		}
		if _, _, err := engine.OpRestore(t.Context(), tx, employee, bid, by, 0); err != nil {
			t.Errorf("a restore of an employee that names itself: %v", err)
		}
		other, err := engine.OpCreate(t.Context(), tx, employee, model.Record{"manager_id": bid}, by)
		if err != nil {
			return err
		}
		if _, _, err := engine.OpDelete(t.Context(), tx, employee, bid, by, 0); !errors.As(err, new(*engine.Referenced)) {
			t.Errorf("a delete of a manager that another employee names: %v", err)
		}
		_ = other
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
