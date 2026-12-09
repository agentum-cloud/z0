// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package engine_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/testdb"
)

// A chain of 7 inputs that each read the one before twice is 7 aggregates of the bound. Asked again at every use and for every
// record, it is (2 x records)^7 reads; asked once, it is a few dozen.
func TestAChainOfInputsIsAskedOnce(t *testing.T) {
	item := model.Resource{Name: "item", Plural: "items", Fields: []model.Field{{Name: "n", Type: model.Int}}}
	item.Peers = map[string]model.Resource{"item": item}
	e := &model.Expr{Op: model.ExprLit, Type: model.Decimal, Value: "0"}
	for range 7 {
		e = &model.Expr{Op: model.ExprAgg, Agg: model.AggCount, Resource: "item", Conds: []model.Cond{
			model.CondExpr("n", nil, model.Gte, e), model.CondExpr("n", nil, model.Lte, e)}}
	}
	ws, err := item.Scope([]model.Cond{model.CondExpr("", e, model.Gte, &model.Expr{Op: model.ExprLit, Type: model.Decimal, Value: "0"})})
	if err != nil {
		t.Fatal(err)
	}
	st := testdb.NewStore(t, item)
	done := make(chan model.Tri)
	go func() {
		var got model.Tri
		err := st.Do(context.Background(), func(tx model.Tx) error {
			for i := range 14 {
				if err := tx.Insert("item", model.Record{"id": "00000000-0000-4000-8000-00000000000" + string(rune('a'+i)), "n": json.Number("0")}); err != nil {
					return err
				}
			}
			var err error
			got, err = model.Eval(tx, ws[0], model.Record{})
			return err
		})
		if err != nil {
			t.Error(err)
		}
		done <- got
	}()
	select {
	case got := <-done:
		if got != model.TriTrue {
			t.Errorf("the chain says %v", got)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the chain is still being asked after 20 s: each use is asked again")
	}
}
