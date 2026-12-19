// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/testdb"
)

// countAgg counts the aggregates the store is asked, and answers err in their place when it is set.
type countAgg struct {
	model.Tx
	n   int
	err error
}

func (c *countAgg) Aggregate(resource string, g model.Agg, field string, filters []model.Where) (string, bool, error) {
	c.n++
	if c.err != nil {
		return "", false, c.err
	}
	return c.Tx.Aggregate(resource, g, field, filters)
}

// 18.54 Go-must 6: the engine's Reader computes the output term of a value table as the where of its anchor reads it, each distinct read of the
// term once (one memo for the call, or the probe's, which every call of the probe shares); an anchor that is no resource, or a term the scope
// refuses, is an error and no value; the store's error is the read's first one.
// Law: ValueBounds.work_cost_le
func TestComputeAsksEachReadOnce(t *testing.T) {
	t.Parallel()
	rs := model.Link([]model.Resource{
		{Name: "meter", Plural: "meters", Fields: []model.Field{{Name: "amount", Type: model.Int}}},
		{Name: "anchor", Plural: "anchors"},
	})
	st := testdb.NewStore(t, rs...)
	err := st.Do(t.Context(), func(tx model.Tx) error {
		for _, n := range []json.Number{"2", "3"} {
			if err := tx.Insert("meter", model.NewRecord(model.Record{"amount": n}, model.Stamp{})); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	sum := func(resource string) *model.Expr {
		return &model.Expr{Op: model.ExprAgg, Type: model.Decimal, Agg: model.AggSum, Field: "amount", Resource: resource, Conds: []model.Cond{model.CondAll()}}
	}
	twice := &model.Expr{Op: model.ExprAdd, Type: model.Decimal, Args: []*model.Expr{sum("meter"), sum("meter")}}
	peers := map[string]model.Resource{"meter": rs[0], "anchor": rs[1]}
	err = st.View(t.Context(), func(tx model.Tx) error {
		ct := &countAgg{Tx: tx}
		rd := &reader{tx: ct, peers: peers}
		if v, ok, err := rd.Compute("anchor", twice); err != nil || !ok || v != "10" || ct.n != 1 {
			t.Errorf("the sum twice: %v %v %v, %d reads, want 10 in one", v, ok, err, ct.n)
		}
		probe := &reader{tx: ct, peers: peers, memo: newMemo()}
		for range 2 {
			if v, ok, err := probe.Compute("anchor", twice); err != nil || !ok || v != "10" {
				t.Errorf("a probe's term: %v %v %v", v, ok, err)
			}
		}
		if ct.n != 2 {
			t.Errorf("a probe asked its term %d times, want once", ct.n-1)
		}
		if v, ok, err := rd.Compute("nope", twice); err == nil || ok || v != nil || !strings.Contains(err.Error(), "the rule reads") {
			t.Errorf("an anchor that is none: %v %v %v", v, ok, err)
		}
		if v, ok, err := rd.Compute("anchor", sum("ghost")); err == nil || ok || v != nil {
			t.Errorf("a read of no resource: %v %v %v", v, ok, err)
		}
		broke := errors.New("the database")
		ct.err = broke
		if v, ok, err := rd.Compute("anchor", twice); !errors.Is(err, broke) || ok || v != nil || !errors.Is(rd.dbErr, broke) {
			t.Errorf("the store's error: %v %v %v, the read's %v", v, ok, err, rd.dbErr)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
