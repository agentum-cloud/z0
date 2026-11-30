// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package engine_test

import (
	"context"
	"errors"
	"testing"

	"github.com/agentum-cloud/z0/internal/engine"
	"github.com/agentum-cloud/z0/internal/memstore"
	"github.com/agentum-cloud/z0/internal/model"
)

// A visitor reaches the rule of a resource only for the operations the resource names in Public, even when the rule allows
// everyone; the rule sees Anonymous, and a signed-in actor is not held by Public.
func TestAVisitorStopsAtPublicBeforeTheRule(t *testing.T) {
	var seen []model.Request
	post := model.Resource{Name: "post", Plural: "posts", Public: []model.Action{model.ActionGet}, Fields: []model.Field{{Name: "t", Type: model.String, Optional: true}},
		Policy: func(_ context.Context, _ model.Reader, req model.Request) (model.Decision, error) {
			seen = append(seen, req)
			return model.Allow(), nil
		}}
	rs := model.Link([]model.Resource{post})
	post = rs[0]
	store := memstore.New(rs...)
	rec := model.NewRecord(model.Record{"t": "x"}, model.Stamp{})
	id := rec["id"].(string)
	if err := store.Do(t.Context(), func(tx model.Tx) error { return tx.Insert("post", rec) }); err != nil {
		t.Fatal(err)
	}
	visitor := model.WithActor(t.Context(), model.Actor{Anonymous: true})

	if _, ok, err := engine.Get(visitor, store, post, id, false); err != nil || !ok {
		t.Fatalf("visitor get of a Public op: ok=%v err=%v", ok, err)
	}
	if len(seen) != 1 || !seen[0].Anonymous || seen[0].Actor != "" {
		t.Errorf("the rule saw %+v, want one request with Anonymous and no actor", seen)
	}
	seen = nil
	if _, _, err := engine.List(visitor, store, post, model.Query{SortField: "created_at", SortType: model.Time, Limit: 10}, ""); !errors.As(err, new(*model.Refusal)) {
		t.Errorf("visitor list, not in Public: %v", err)
	}
	err := store.Do(visitor, func(tx model.Tx) error {
		_, err := engine.OpCreate(visitor, tx, post, model.Record{"t": "y"}, model.Stamp{})
		return err
	})
	if !errors.As(err, new(*model.Refusal)) {
		t.Errorf("visitor create: %v", err)
	}
	if len(seen) != 0 {
		t.Errorf("the rule was asked %d times for operations outside Public", len(seen))
	}
	if _, _, err := engine.List(model.WithActor(t.Context(), model.Actor{ID: "ann"}), store, post, model.Query{SortField: "created_at", SortType: model.Time, Limit: 10}, ""); err != nil {
		t.Errorf("a signed-in actor list: %v", err)
	}
}
