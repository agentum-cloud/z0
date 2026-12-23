// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres_test

import (
	"math/rand/v2"
	"slices"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

// scopeFields are the fields of the specimen the scope tests use.
var scopeFields = []string{"v_string", "v_int", "v_bool", "v_time", "v_date", "v_decimal", "v_ref"}

// seedSpecimen writes 30 rows of the specimen with NULLs, Refs to earlier rows and soft deletes, and returns them as the Store lists them.
func seedSpecimen(t *testing.T, s model.Store, rng *rand.Rand) []model.Record {
	fields := scopeFields
	var ids []any
	for i := range 30 {
		rec := model.Record{}
		for _, f := range specimen.Fields {
			if !slices.Contains(fields, f.Name) || rng.IntN(4) == 0 { // a NULL
				continue
			}
			if f.Type == model.Ref {
				if len(ids) > 0 && rng.IntN(3) > 0 {
					rec[f.Name] = ids[rng.IntN(len(ids))]
				}
				continue
			}
			raw := samples[f.Type][rng.IntN(2)]
			if str, ok := raw.(string); ok {
				raw = model.NormalizeValue(f, str)
			}
			if f.Type == model.JSON {
				raw = model.NormalizeJSON(raw)
			}
			rec[f.Name] = raw
		}
		rec = insert(t, s, "specimen", i+1, rec)
		ids = append(ids, rec["id"])
		if i%7 == 3 {
			if err := update(s, "specimen", deleted(rec)); err != nil {
				t.Fatal(err)
			}
		}
	}
	all := list(t, s, "specimen", model.Query{SortField: "created_at", SortType: model.Time, Limit: 100, IncludeDeleted: true})
	if len(all) != 30 {
		t.Fatalf("seeded 30 records, the Store lists %d", len(all))
	}
	return all
}
