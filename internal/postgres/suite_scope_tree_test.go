// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres_test

import (
	"fmt"
	"math/big"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

// scopeTreeMatchesStore is the law of a scope compiled to SQL: the records a Store lists under a tree of Any, All, Not and Unless are
// the records of a reference evaluator over the same rows, and the records model.Matches accepts in the transaction (the Go
// evaluator of a write). A few thousand random trees run over rows with NULLs, soft-deleted rows, a Ref to another row, an empty Any (false)
// and an empty All (true), nested to the depth a rule may use.
func scopeTreeMatchesStore(t *testing.T, s model.Store) {
	rng := rand.New(rand.NewPCG(7, 11)) // #nosec G404 -- a fixed seed: the specimen must repeat, nothing here is secret
	fields := scopeFields
	all := seedSpecimen(t, s, rng)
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
	inDeny := false // the deny side of an Unless holds no Unless
	gen = func(depth int) model.Where {
		k := rng.IntN(12)
		if inDeny && k >= 11 {
			k = 7
		}
		switch {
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
		case k < 11: // a Not of one tree: Kleene's NOT in SQL, with NULLs in the rows
			return model.Where{Cmp: model.Not, Sub: []model.Where{gen(depth + 1)}}
		default:
			allow := model.Where{Cmp: model.All, Sub: genList(rng, depth+1, gen, 3)}
			inDeny = true
			var deny model.Where
			switch rng.IntN(3) {
			case 0: // a bare condition, or a node, as gen draws it
				deny = gen(depth + 1)
			case 1:
				deny = model.Where{Cmp: model.Any, Sub: genList(rng, depth+1, gen, 3)}
			default:
				deny = model.Where{Cmp: model.All, Sub: genList(rng, depth+1, gen, 3)}
			}
			inDeny = false
			return model.Where{Cmp: model.Unless, Sub: []model.Where{allow, deny}}
		}
	}
	// ref3 is the reference of a tree in SQL's three-valued logic: 0 false, 1 unknown, 2 true. An Unless is kept (2) when its allow side
	// is true and its deny side definitely false, else 0.
	var ref3 func(w model.Where, rec model.Record) int
	ref3 = func(w model.Where, rec model.Record) int {
		switch w.Cmp {
		case model.Any:
			out := 0
			for _, x := range w.Sub {
				out = max(out, ref3(x, rec))
			}
			return out
		case model.All:
			out := 2
			for _, x := range w.Sub {
				out = min(out, ref3(x, rec))
			}
			return out
		case model.Not:
			return 2 - ref3(w.Sub[0], rec)
		case model.Unless:
			if ref3(w.Sub[0], rec) == 2 && ref3(w.Sub[1], rec) == 0 {
				return 2
			}
			return 0
		}
		return leaf3(w, rec)
	}
	ref := func(w model.Where, rec model.Record) bool { return ref3(w, rec) == 2 } // the reference evaluator, over the rows of all and nothing else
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
}

// genList is up to max trees of gen at depth; it may be none, which an Any makes false and an All true.
func genList(rng *rand.Rand, depth int, gen func(int) model.Where, most int) []model.Where {
	var out []model.Where
	for range rng.IntN(most) {
		out = append(out, gen(depth))
	}
	return out
}

// scopeUnlessKeepsWhatTheDenyDoesNotDeny is the directed law of Unless(allow, deny) on the 30 seeded rows: a record is kept when the
// allow side holds and the deny side is definitely false, so a NULL on a deny atom denies. The hand-counted lists below are of
// the rows, not of an evaluator; the random trees of scopeTreeMatchesStore cover the rest.
func scopeUnlessKeepsWhatTheDenyDoesNotDeny(t *testing.T, s model.Store) {
	all := seedSpecimen(t, s, rand.New(rand.NewPCG(5, 9))) // #nosec G404 -- a fixed seed: the specimen must repeat, nothing here is secret
	apple, five := flt("v_string", model.String, model.Eq, samples[model.String][0]), flt("v_int", model.Int, model.Eq, samples[model.Int][0])
	everything := model.Where{Cmp: model.All}
	unless := func(allow, deny model.Where) []model.Where {
		return []model.Where{{Cmp: model.Unless, Sub: []model.Where{allow, deny}}}
	}
	ask := func(fs []model.Where) (ids []string) {
		t.Helper()
		err := s.View(ctx, func(tx model.Tx) error {
			recs, err := tx.List("specimen", model.Query{Filters: fs, SortField: "created_at", SortType: model.Time, Limit: 100})
			for _, rec := range recs {
				ids = append(ids, rec["id"].(string))
			}
			return err
		})
		if err != nil {
			t.Fatalf("%+v: %v", fs, err)
		}
		slices.Sort(ids)
		return ids
	}
	// count lists the live rows for which keep says yes, by hand
	count := func(keep func(r model.Record) bool) (ids []string) {
		for _, r := range all {
			if model.IsLive(r) && keep(r) {
				ids = append(ids, r["id"].(string))
			}
		}
		slices.Sort(ids)
		return ids
	}
	equal := func(r model.Record, f string, w model.Where) bool {
		return r[f] != nil && model.Compare(w.Type, r[f], w.Value) == 0
	}
	nulls := 0
	for _, r := range all {
		if model.IsLive(r) && (r["v_string"] == nil || r["v_int"] == nil) {
			nulls++
		}
	}
	if nulls == 0 {
		t.Fatal("the seed has no NULL on the fields a deny asks")
	}
	for name, c := range map[string]struct {
		fs   []model.Where
		want []string
	}{
		"a deny on one atom keeps the rows that are not apple, and drops a NULL": {
			unless(everything, apple), count(func(r model.Record) bool { return r["v_string"] != nil && !equal(r, "v_string", apple) })},
		"a deny that is an OR of two atoms (a misparse would keep a row Go drops)": {
			unless(everything, model.Where{Cmp: model.Any, Sub: []model.Where{apple, five}}),
			count(func(r model.Record) bool {
				return r["v_string"] != nil && r["v_int"] != nil && !equal(r, "v_string", apple) && !equal(r, "v_int", five)
			})},
		"a deny that is an AND keeps a row where one atom is false and the other NULL": {
			unless(everything, model.Where{Cmp: model.All, Sub: []model.Where{apple, five}}),
			count(func(r model.Record) bool {
				a, b := r["v_string"] != nil && !equal(r, "v_string", apple), r["v_int"] != nil && !equal(r, "v_int", five)
				return a || b || r["v_string"] != nil && r["v_int"] != nil
			})},
		"an empty allow keeps everything not denied, an empty deny Any denies nothing": {
			unless(everything, model.Where{Cmp: model.Any}), count(func(model.Record) bool { return true })},
		"an empty deny All denies everything": {unless(everything, model.Where{Cmp: model.All}), nil},
		"an empty In in a deny is false, a NULL row too": {
			unless(everything, flt("v_string", model.String, model.In, []any{})), count(func(model.Record) bool { return true })},
		"the allow side narrows": {
			unless(five, apple), count(func(r model.Record) bool {
				return equal(r, "v_int", five) && r["v_string"] != nil && !equal(r, "v_string", apple)
			})},
	} {
		if got := ask(c.fs); !slices.Equal(got, c.want) {
			t.Errorf("%s:\nthe Store lists %v\nwant            %v", name, got, c.want)
		}
	}
}

// scopeNotIsKleene is the directed law of Not(c) on the 30 seeded rows (Lean Cond3 neg_sound, compile_not_faithful): NOT of a NULL is NULL,
// so a row whose field is NULL is in neither c nor Not(c), and an Unless denies it. The lists are of the rows, not of an evaluator.
func scopeNotIsKleene(t *testing.T, s model.Store) {
	all := seedSpecimen(t, s, rand.New(rand.NewPCG(5, 9))) // #nosec G404 -- a fixed seed: the specimen must repeat, nothing here is secret
	apple, five := flt("v_string", model.String, model.Eq, samples[model.String][0]), flt("v_int", model.Int, model.Eq, samples[model.Int][0])
	not := func(w model.Where) model.Where { return model.Where{Cmp: model.Not, Sub: []model.Where{w}} }
	ask := func(fs ...model.Where) (ids []string) {
		t.Helper()
		err := s.View(ctx, func(tx model.Tx) error {
			recs, err := tx.List("specimen", model.Query{Filters: fs, SortField: "created_at", SortType: model.Time, Limit: 100})
			for _, rec := range recs {
				ids = append(ids, rec["id"].(string))
			}
			return err
		})
		if err != nil {
			t.Fatalf("%+v: %v", fs, err)
		}
		slices.Sort(ids)
		return ids
	}
	count := func(keep func(r model.Record) bool) (ids []string) {
		for _, r := range all {
			if model.IsLive(r) && keep(r) {
				ids = append(ids, r["id"].(string))
			}
		}
		slices.Sort(ids)
		return ids
	}
	is := func(r model.Record, f string, w model.Where) bool {
		return r[f] != nil && model.Compare(w.Type, r[f], w.Value) == 0
	}
	isNot := func(r model.Record, f string, w model.Where) bool { return r[f] != nil && !is(r, f, w) }
	nulls := 0
	for _, r := range all {
		if model.IsLive(r) && (r["v_string"] == nil || r["v_int"] == nil) {
			nulls++
		}
	}
	if nulls == 0 {
		t.Fatal("the seed has no NULL on the fields a Not asks")
	}
	anyOf, allOf := model.Where{Cmp: model.Any, Sub: []model.Where{apple, five}}, model.Where{Cmp: model.All, Sub: []model.Where{apple, five}}
	for name, c := range map[string]struct {
		fs   []model.Where
		want []string
	}{
		"not of a comparison drops a NULL row":             {[]model.Where{not(apple)}, count(func(r model.Record) bool { return isNot(r, "v_string", apple) })},
		"not not is the comparison, a NULL stays out":      {[]model.Where{not(not(apple))}, count(func(r model.Record) bool { return is(r, "v_string", apple) })},
		"not of an any is the all of the nots (De Morgan)": {[]model.Where{not(anyOf)}, count(func(r model.Record) bool { return isNot(r, "v_string", apple) && isNot(r, "v_int", five) })},
		"not of an all keeps a row false on one side and NULL on the other": {[]model.Where{not(allOf)}, count(func(r model.Record) bool {
			return isNot(r, "v_string", apple) || isNot(r, "v_int", five) // an all with one FALSE is FALSE, whatever the other
		})},
		"not of an empty any holds":          {[]model.Where{not(model.Where{Cmp: model.Any})}, count(func(model.Record) bool { return true })},
		"not of an empty all holds for none": {[]model.Where{not(model.Where{Cmp: model.All})}, nil},
		"an Unless keeps the rows where the denied Not is false": {
			[]model.Where{{Cmp: model.Unless, Sub: []model.Where{{Cmp: model.All}, not(apple)}}}, count(func(r model.Record) bool { return is(r, "v_string", apple) })},
	} {
		if got := ask(c.fs...); !slices.Equal(got, c.want) {
			t.Errorf("%s:\nthe Store lists %v\nwant            %v", name, got, c.want)
		}
	}
}

// leaf3 is a comparison in SQL's three-valued logic (0 false, 1 unknown, 2 true), written here and not taken from model.Matches, so the
// reference does not share its mistakes: an empty In is false, a NULL is unknown, a number is compared as a rational, any other value as text
// (a time and a date are stored in one canonical form), a bool and a ref only for equality.
func leaf3(w model.Where, rec model.Record) int {
	vals := []any{w.Value}
	if w.Cmp == model.In {
		vals, _ = w.Value.([]any)
		if len(vals) == 0 {
			return 0
		}
	}
	v := rec[w.Field]
	if v == nil {
		return 1
	}
	order := func(a, b any) int {
		if w.Type == model.Int || w.Type == model.Decimal {
			x, _ := new(big.Rat).SetString(fmt.Sprint(a))
			y, _ := new(big.Rat).SetString(fmt.Sprint(b))
			return x.Cmp(y)
		}
		if s, ok := a.(string); ok {
			return strings.Compare(s, b.(string))
		}
		if a == b {
			return 0
		}
		return 2 // a bool has no order: only equality asks
	}
	for _, x := range vals {
		c := order(v, x)
		if w.Cmp == model.Eq && c == 0 || w.Cmp == model.In && c == 0 || w.Cmp == model.Gt && c == 1 || w.Cmp == model.Gte && (c == 0 || c == 1) ||
			w.Cmp == model.Lt && c == -1 || w.Cmp == model.Lte && (c == 0 || c == -1) {
			return 2
		}
	}
	return 0
}
