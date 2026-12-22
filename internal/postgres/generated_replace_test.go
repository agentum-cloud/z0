// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/agentum-cloud/z0/internal/engine"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/pgtest"
)

// A replace and a patch never clear a Generated field: the replace carries what the database gave into rec, and a hook sees it. The
// value comes from a column default, as the database gives it (nothing in the Go write path sets it). It lives here, not in engine:
// it needs the pool to set the default, and an engine test may not import postgres.
func TestAReplaceKeepsAGeneratedValue(t *testing.T) {
	t.Parallel()
	pgtest.Own(t) // the test sets a default
	var seen any
	r := model.Resource{Name: "sale", Plural: "sales", Fields: []model.Field{
		{Name: "qty", Type: model.Int}, {Name: "number", Type: model.String, Optional: true, Generated: true}}}
	r.Hook = func(_ context.Context, _ model.Request, rec map[string]any) error { seen = rec["number"]; return nil }
	rs := model.Link([]model.Resource{r})
	pool := newDB(t, rs)
	if _, err := pool.Exec(t.Context(), `ALTER TABLE sales ALTER COLUMN number SET DEFAULT 'SO-1'`); err != nil {
		t.Fatal(err)
	}
	st := newStoreOver(t, pool, rs...)
	seed := model.NewRecord(model.Record{"qty": json.Number("1")}, model.Stamp{})
	id := seed["id"].(string)
	if err := st.Do(t.Context(), func(tx model.Tx) error { return tx.Insert("sale", seed) }); err != nil {
		t.Fatal(err)
	}
	for name, run := range map[string]func(tx model.Tx) (model.Record, bool, error){
		"replace": func(tx model.Tx) (model.Record, bool, error) {
			return engine.OpUpdate(t.Context(), tx, rs[0], id, model.Record{"qty": json.Number("2")}, engine.NamesOf(model.Record{"qty": json.Number("2")}), model.Stamp{}, 0)
		},
		"patch": func(tx model.Tx) (model.Record, bool, error) {
			return engine.OpPatch(t.Context(), tx, rs[0], id, model.Record{"qty": json.Number("3")}, model.Stamp{}, 0)
		},
	} {
		seen = nil
		var got model.Record
		if err := st.Do(t.Context(), func(tx model.Tx) error {
			var err error
			got, _, err = run(tx)
			return err
		}); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got["number"] != "SO-1" || seen != "SO-1" {
			t.Errorf("%s: the answer has number %v and the hook saw %v, want SO-1 in both", name, got["number"], seen)
		}
		if err := st.View(t.Context(), func(tx model.Tx) error {
			if stored, _, _ := tx.Get("sale", id); stored["number"] != "SO-1" {
				t.Errorf("%s: stored number %v, want SO-1", name, stored["number"])
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
}
