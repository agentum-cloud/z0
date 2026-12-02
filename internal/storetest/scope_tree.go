// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package storetest

import (
	"math/rand/v2"
	"slices"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

// scopeTreeMatchesStore is the law of a scope compiled to SQL: the records a Store lists under a tree of Any, All and Exists are
// the records of a reference evaluator over the same rows, and the records model.Matches accepts in the transaction (the Go
// evaluator of a write). A few thousand random trees run over rows with NULLs, soft-deleted rows, a Ref to another row, an empty Any (false)
// and an empty All (true), nested to the depth a rule may use.
func scopeTreeMatchesStore(t *testing.T, s model.Store) {
	rng := rand.New(rand.NewPCG(7, 11))
	fields := []string{"v_string", "v_int", "v_bool", "v_time", "v_date", "v_decimal", "v_ref"}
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
	typ := func(name string) model.Type { f, _ := specimen.Field(name); return f.Type }
	pick := func(name string) any {
		for range 20 {
			if v := all[rng.IntN(len(all))][name]; v != nil {
				return v
			}
		}
		return samples[typ(name)][0]
	}
	var gen func(depth int) model.Where
	gen = func(depth int) model.Where {
		switch k := rng.IntN(10); {
		case k < 5 || depth >= 4:
			name := fields[rng.IntN(len(fields))]
			ty, ops := typ(name), []model.Cmp{model.Eq, model.In}
			if model.Types[ty].Ordered {
				ops = append(ops, model.Gt, model.Gte, model.Lt, model.Lte)
			}
			if op := ops[rng.IntN(len(ops))]; op != model.In {
				return flt(name, ty, op, pick(name))
			}
			if depth > 0 && rng.IntN(6) == 0 { // an empty In is false inside a tree
				return flt(name, ty, model.In, []any{})
			}
			return flt(name, ty, model.In, []any{pick(name), pick(name)})
		case k < 7:
			return model.Where{Cmp: model.Any, Sub: genList(rng, depth+1, gen, 4)}
		case k < 9:
			return model.Where{Cmp: model.All, Sub: genList(rng, depth+1, gen, 4)}
		default:
			return model.Where{Field: "v_ref", Type: model.Ref, Cmp: model.Exists, Resource: "specimen", Sub: genList(rng, depth+1, gen, 3)}
		}
	}
	var ref func(w model.Where, rec model.Record) bool // the reference evaluator, over the rows of all and nothing else
	ref = func(w model.Where, rec model.Record) bool {
		switch w.Cmp {
		case model.Any:
			return slices.ContainsFunc(w.Sub, func(x model.Where) bool { return ref(x, rec) })
		case model.All:
			return !slices.ContainsFunc(w.Sub, func(x model.Where) bool { return !ref(x, rec) })
		case model.Exists:
			return slices.ContainsFunc(all, func(c model.Record) bool {
				return model.IsLive(c) && c[w.Field] == rec["id"] && !slices.ContainsFunc(w.Sub, func(x model.Where) bool { return !ref(x, c) })
			})
		}
		in, _ := model.Matches(nil, []model.Where{w}, rec)
		return in
	}
	for n := range 3000 {
		fs := genList(rng, 0, gen, 3)
		withDeleted := n%2 == 0
		var want, viaMatches, got []string
		err := s.View(ctx, func(tx model.Tx) error {
			for _, rec := range all {
				if !withDeleted && !model.IsLive(rec) {
					continue
				}
				if !slices.ContainsFunc(fs, func(w model.Where) bool { return !ref(w, rec) }) {
					want = append(want, rec["id"].(string))
				}
				in, err := model.Matches(tx, fs, rec)
				if err != nil {
					return err
				}
				if in {
					viaMatches = append(viaMatches, rec["id"].(string))
				}
			}
			recs, err := tx.List("specimen", model.Query{Filters: fs, SortField: "created_at", SortType: model.Time, Limit: 100, IncludeDeleted: withDeleted})
			for _, rec := range recs {
				got = append(got, rec["id"].(string))
			}
			return err
		})
		if err != nil {
			t.Fatalf("scope %d %v: %v", n, fs, err)
		}
		slices.Sort(want)
		slices.Sort(got)
		slices.Sort(viaMatches)
		if !slices.Equal(got, want) || !slices.Equal(viaMatches, want) {
			t.Fatalf("scope %d %+v, deleted %v:\nthe Store lists   %v\nMatches accepts   %v\nthe reference has %v", n, fs, withDeleted, got, viaMatches, want)
		}
	}
	// an empty In is a mistake of the caller at the top and false inside a tree: Any(In(x, []), Eq(y)) is Eq(y)
	empty, eq := flt("v_string", model.String, model.In, []any{}), flt("v_string", model.String, model.Eq, "apple")
	ask := func(fs ...model.Where) (ids []string, err error) {
		err = s.View(ctx, func(tx model.Tx) error {
			recs, err := tx.List("specimen", model.Query{Filters: fs, SortField: "created_at", SortType: model.Time, Limit: 100})
			for _, rec := range recs {
				ids = append(ids, rec["id"].(string))
			}
			return err
		})
		return
	}
	if _, err := ask(empty); err == nil {
		t.Error("an empty In at the top is listed: want an error")
	}
	want, err := ask(eq)
	got, err2 := ask(model.Where{Cmp: model.Any, Sub: []model.Where{empty, eq}})
	if err != nil || err2 != nil || len(want) == 0 || !slices.Equal(got, want) {
		t.Errorf("Any(empty In, Eq) lists %v (%v), Eq lists %v (%v)", got, err2, want, err)
	}
	if none, err := ask(model.Where{Cmp: model.All, Sub: []model.Where{empty, eq}}); err != nil || len(none) != 0 {
		t.Errorf("All(empty In, Eq) lists %v (%v), want none", none, err)
	}
	if none, err := ask(model.Where{Field: "v_ref", Type: model.Ref, Cmp: model.Exists, Resource: "specimen", Sub: []model.Where{empty}}); err != nil || len(none) != 0 {
		t.Errorf("Exists(empty In) lists %v (%v), want none", none, err)
	}
}

// genList is up to max trees of gen at depth; it may be none, which an Any makes false and an All true.
func genList(rng *rand.Rand, depth int, gen func(int) model.Where, most int) []model.Where {
	var out []model.Where
	for range rng.IntN(most) {
		out = append(out, gen(depth))
	}
	return out
}
