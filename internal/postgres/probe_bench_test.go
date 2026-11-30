// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/agentum-cloud/z0/internal/engine"
	"github.com/agentum-cloud/z0/internal/model"
	"github.com/agentum-cloud/z0/internal/postgres"
	"github.com/agentum-cloud/z0/internal/rest"
)

// BenchmarkProbe is the price of the probe: a list of 200 records, read as a hypermedia document would (with the probe of the three
// controls of each record and the one of the collection) and as a plain JSON list would (no probe), under a rule that reads each
// record's parent (a different parent for each record, so no read is shared) and under a rule that reads nothing. HTTP is the whole
// request, a plain JSON list (no probe) against a hypermedia list (the probe, and the controls it draws).
//
//	go test ./internal/postgres -run xxx -bench Probe -benchtime 300x
func BenchmarkProbe(b *testing.B) {
	open := func(context.Context, model.Reader, model.Request) (model.Decision, error) { return model.Allow(), nil }
	byParent := func(_ context.Context, rd model.Reader, req model.Request) (model.Decision, error) {
		if pid, ok := req.Old["parent_id"].(string); ok && req.Op != model.ActionGet && req.Op != model.ActionList {
			if _, _, err := rd.Get("parent", pid); err != nil {
				return model.Decision{}, err
			}
		}
		return model.Allow(), nil
	}
	offers := func(_ string, rec model.Record) []model.Action {
		if rec == nil {
			return []model.Action{model.ActionCreate}
		}
		return []model.Action{model.ActionUpdate, model.ActionPatch, model.ActionDelete}
	}
	for _, c := range []struct {
		name string
		rule model.Rule
	}{{"RuleReadsTheParent", byParent}, {"RuleReadsNothing", open}} {
		parent := model.Resource{Name: "parent", Plural: "parents", Fields: []model.Field{{Name: "name", Type: model.String, MaxLength: 20, Optional: true}}, Policy: open}
		child := model.Resource{Name: "child", Plural: "children", Fields: []model.Field{{Name: "parent_id", Type: model.Ref, Target: "parent"}}, Policy: c.rule}
		rs := model.Link([]model.Resource{parent, child})
		child = rs[1]
		store, err := postgres.New(context.Background(), newDB(b, rs), rs, model.OutboxTable)
		if err != nil {
			b.Fatal(err)
		}
		ctx := context.Background()
		if err := store.Do(ctx, func(tx model.Tx) error {
			for range 200 {
				p := model.NewRecord(model.Record{"name": "p"}, model.Stamp{})
				if err := tx.Insert("parent", p); err != nil {
					return err
				}
				if err := tx.Insert("child", model.NewRecord(model.Record{"parent_id": p["id"]}, model.Stamp{})); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			b.Fatal(err)
		}
		q := model.Query{SortField: "created_at", SortType: model.Time, Limit: 201}
		for _, m := range []struct {
			name string
			offs engine.Offers
		}{{"NoProbe", nil}, {"Probe", offers}} {
			b.Run(c.name+"/"+m.name, func(b *testing.B) {
				for b.Loop() {
					recs, _, _, err := engine.ListExpand(ctx, store, child, q, "", nil, m.offs)
					if err != nil || len(recs) != 200 {
						b.Fatalf("%d records, %v", len(recs), err)
					}
				}
			})
		}
		h, err := rest.Handler(rs, store)
		if err != nil {
			b.Fatal(err)
		}
		for _, accept := range []string{"application/json", "application/vnd.z0+json"} {
			b.Run(c.name+"/HTTP/"+accept, func(b *testing.B) {
				for b.Loop() {
					req := httptest.NewRequest("GET", "/children?limit=200", nil)
					req.Header.Set("Accept", accept)
					w := httptest.NewRecorder()
					h.ServeHTTP(w, req.WithContext(model.WithActor(req.Context(), model.Actor{ID: "a"})))
					if w.Code != http.StatusOK {
						b.Fatalf("%d %s", w.Code, w.Body.String()[:200])
					}
				}
			})
		}
	}
}
