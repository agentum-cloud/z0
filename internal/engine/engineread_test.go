// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package engine_test

import (
	"context"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/engine"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/testdb"
)

// TestEngineGetAndList reads through engine.Get and engine.List over a Store with no HTTP: a deleted record is found
// only when asked for, and a list holds the live records in order.
func TestEngineGetAndList(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := model.Resource{Name: "item", Plural: "items", Fields: []model.Field{{Name: "name", Type: model.String}}}
	s := testdb.NewStore(t, r)
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	var ids []string
	err := s.Do(ctx, func(tx model.Tx) error {
		ids = nil
		for i, n := range []string{"a", "b"} {
			rec, err := engine.OpCreate(t.Context(), tx, r, model.Record{"name": n}, model.Stamp{At: at.Add(time.Duration(i) * 1500 * time.Millisecond)})
			if err != nil {
				return err
			}
			ids = append(ids, rec["id"].(string))
		}
		_, _, err := engine.OpDelete(t.Context(), tx, r, ids[1], model.Stamp{At: at}, 0)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if rec, ok, err := engine.Get(ctx, s, r, ids[0], false); err != nil || !ok || rec["name"] != "a" {
		t.Errorf("live record: %v %v %v", rec, ok, err)
	}
	if _, ok, _ := engine.Get(ctx, s, r, ids[1], false); ok {
		t.Error("a deleted record was found as live")
	}
	if rec, ok, _ := engine.Get(ctx, s, r, ids[1], true); !ok || rec["deleted_at"] == nil {
		t.Errorf("deleted record not found when asked for: %v %v", rec, ok)
	}
	if _, ok, _ := engine.Get(ctx, s, r, "00000000-0000-4000-8000-000000000000", true); ok {
		t.Error("an unknown id was found")
	}
	q := model.Query{SortField: "created_at", SortType: model.Time, Limit: 10}
	if recs, _, err := engine.List(ctx, s, r, q, ""); err != nil || len(recs) != 1 || recs[0]["name"] != "a" {
		t.Errorf("list: %v %v", recs, err)
	}
	q.IncludeDeleted = true
	if recs, _, _ := engine.List(ctx, s, r, q, ""); len(recs) != 2 {
		t.Errorf("list with deleted: %d records", len(recs))
	}
}

// TestCursorOfTimesWithAFraction: the time a Store holds is the text TimeText makes, so the cursor made from the last
// record of page 1 (a time of .5 s) is one DecodeCursor accepts for page 2.
func TestCursorOfTimesWithAFraction(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := model.Resource{Name: "item", Plural: "items", Fields: []model.Field{{Name: "name", Type: model.String}}}
	s := testdb.NewStore(t, r)
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	err := s.Do(ctx, func(tx model.Tx) error {
		for i := range 3 {
			if _, err := engine.OpCreate(t.Context(), tx, r, model.Record{"name": "x"}, model.Stamp{At: at.Add(time.Duration(i) * 1500 * time.Millisecond)}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	page1, _, err := engine.List(ctx, s, r, model.Query{SortField: "created_at", SortType: model.Time, Limit: 2}, "")
	if err != nil || len(page1) != 2 {
		t.Fatalf("page 1: %v %v", page1, err)
	}
	if got := page1[1]["created_at"]; got != model.TimeText(at.Add(1500*time.Millisecond)) {
		t.Errorf("created_at is %v, not the TimeText of the time", got)
	}
	cur, err := model.EncodeCursor("created_at", false, nil, page1[1])
	if err != nil {
		t.Fatal(err)
	}
	pos, err := model.DecodeCursor(cur, "created_at", model.Time, false, nil)
	if err != nil {
		t.Fatalf("the cursor of page 1 is refused: %v", err)
	}
	page2, _, err := engine.List(ctx, s, r, model.Query{SortField: "created_at", SortType: model.Time, Limit: 2, After: pos}, "")
	if err != nil || len(page2) != 1 {
		t.Errorf("page 2: %v %v", page2, err)
	}
}
