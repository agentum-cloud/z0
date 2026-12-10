// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres_test

import (
	"slices"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

// scopeMatchesStore holds a Store's list to model.Matches, the one test of a filter in memory that a policy uses on a record in
// hand: for every type, every op the type has and values that hit, miss and are NULL, the records the Store lists under a
// filter are the records Matches accepts (so a get and a list under one scope agree), deleted ones left out unless asked for.
func scopeMatchesStore(t *testing.T, s model.Store) {
	var seeds []model.Record
	for k := range 2 {
		rec := model.Record{}
		for _, f := range specimen.Fields {
			raw := samples[f.Type][k]
			if str, ok := raw.(string); ok {
				raw = model.NormalizeValue(f, str)
			}
			if f.Type == model.JSON {
				raw = model.NormalizeJSON(raw)
			}
			rec[f.Name] = raw
		}
		rec["id"] = rec["v_ref"] // the Ref names the record itself, so its target exists
		seeds = append(seeds, insert(t, s, "specimen", k+1, rec))
	}
	insert(t, s, "specimen", 3, model.Record{}) // every field NULL
	gone := copyRec(seeds[0])
	delete(gone, "id")
	if err := update(s, "specimen", deleted(insert(t, s, "specimen", 4, gone))); err != nil {
		t.Fatal(err)
	}
	q := model.Query{SortField: "created_at", SortType: model.Time, Limit: 100, IncludeDeleted: true}
	all := list(t, s, "specimen", q)
	if len(all) != 4 {
		t.Fatalf("seeded 4 records, the Store lists %d", len(all))
	}
	var filters [][]model.Where
	for _, f := range specimen.Fields {
		if f.Type == model.JSON {
			continue // no comparison reads a JSON field
		}
		v0, v1 := seeds[0][f.Name], seeds[1][f.Name]
		filters = append(filters, []model.Where{flt(f.Name, f.Type, model.Eq, v0)}, []model.Where{flt(f.Name, f.Type, model.Eq, v1)},
			[]model.Where{flt(f.Name, f.Type, model.In, []any{v0, v1})}, []model.Where{flt(f.Name, f.Type, model.In, []any{v1})})
		if model.Types[f.Type].Ordered {
			for _, op := range []model.Cmp{model.Gt, model.Gte, model.Lt, model.Lte} {
				filters = append(filters, []model.Where{flt(f.Name, f.Type, op, v0)}, []model.Where{flt(f.Name, f.Type, op, v1)})
			}
		}
	}
	filters = append(filters, []model.Where{flt("v_string", model.String, model.Eq, seeds[0]["v_string"]), flt("v_ref", model.Ref, model.In, []any{seeds[0]["v_ref"], seeds[1]["v_ref"]})})
	for _, fs := range filters {
		for _, withDeleted := range []bool{false, true} {
			var want []string
			for _, rec := range all {
				if in, _ := model.Matches(nil, fs, rec); in && (withDeleted || rec["deleted_at"] == nil) {
					want = append(want, rec["id"].(string))
				}
			}
			q := model.Query{Filters: fs, SortField: "created_at", SortType: model.Time, Limit: 100, IncludeDeleted: withDeleted}
			var got []string
			for _, rec := range list(t, s, "specimen", q) {
				got = append(got, rec["id"].(string))
			}
			slices.Sort(want)
			slices.Sort(got)
			if !slices.Equal(got, want) {
				t.Errorf("filters %v, deleted %v: the Store lists %v, Matches accepts %v", fs, withDeleted, got, want)
			}
		}
	}
}
