// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"runtime"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/testdb"
)

// countList counts the lists the store is asked.
type countList struct {
	model.Tx
	n int
}

func (c *countList) List(resource string, q model.Query) ([]model.Record, error) {
	c.n++
	return c.Tx.List(resource, q)
}

// The memo of a probe keys a rule's list on what it asks, never on where its bound values sit in memory: a freed value's address is
// reused by the next one, so two different questions would share a key. Equal questions, built apart, share one read.
func TestMemoKeyIsContent(t *testing.T) {
	t.Parallel()
	rs := model.Link([]model.Resource{{Name: "doc", Plural: "docs", Fields: []model.Field{{Name: "name", Type: model.String, Filter: true, MaxLength: model.MaxIndexed}}}}) // PostgreSQL indexes a Filter field: an index entry is bounded
	st := testdb.NewStore(t, rs...)
	err := st.Do(t.Context(), func(tx model.Tx) error {
		for _, n := range []string{"a", "b"} {
			if err := tx.Insert("doc", model.NewRecord(model.Record{"name": n}, model.Stamp{})); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	named := func(v string) model.Cond { // a fresh *model.Expr each call, as a rule that binds a value makes
		return model.CondExpr("name", nil, model.Eq, &model.Expr{Op: model.ExprLit, Type: model.String, Value: v})
	}
	err = st.View(t.Context(), func(tx model.Tx) error {
		ct := &countList{Tx: tx}
		rd := &reader{tx: ct, peers: map[string]model.Resource{"doc": rs[0]}, memo: newMemo()}
		for i := range 1000 {
			want := []string{"a", "b"}[i%2]
			recs, err := rd.List("doc", 10, named(want))
			if err != nil {
				return err
			}
			if len(recs) != 1 || recs[0]["name"] != want {
				t.Fatalf("round %d: asked for %q, got %v", i, want, recs)
			}
			runtime.GC()
		}
		if ct.n != 2 {
			t.Errorf("1000 reads of two different questions made %d reads of the store, want 2", ct.n)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
