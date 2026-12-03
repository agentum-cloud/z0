// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package storetest

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/condition"
	"github.com/agentum-cloud/z0/internal/model"
)

// edge is the resource of the edge values of a condition: one optional field of each kind a condition compares, an enum, a Ref to
// itself, and the created_by the stamp gives.
var edge = model.Resource{Name: "cond_edge", Plural: "cond_edges", Fields: []model.Field{
	{Name: "s", Type: model.String, Optional: true},
	{Name: "n", Type: model.Int, Optional: true},
	{Name: "b", Type: model.Bool, Optional: true},
	{Name: "t", Type: model.Time, Optional: true},
	{Name: "d", Type: model.Date, Optional: true},
	{Name: "dec", Type: model.Decimal, Precision: 10, Scale: 2, Optional: true},
	{Name: "color", Type: model.String, Enum: []string{"red", "green", "blue"}, Optional: true},
	{Name: "ref", Type: model.Ref, Target: "cond_edge", Optional: true},
}}

// edgeValues are the literals the rows and the documents draw from, in JSON: the empty string, an NFC and an NFD spelling of one text,
// the largest and smallest ints a JSON number holds exactly (2^53-1), a decimal at the limit of precision 10 and scale 2 as a string and as a number, an instant at each end
// of the range, one written with an offset and the same instant in UTC, dates at the ends.
var edgeValues = map[string][]string{
	"s":     {`""`, `"\u00e9clair"`, `"e\u0301clair"`, `"apple"`, `"Apple"`, `"a b"`, `"\u00fc"`, `"u\u0308"`},
	"n":     {`0`, `-1`, `9007199254740991`, `-9007199254740991`, `7`},
	"b":     {`true`, `false`},
	"t":     {`"0001-01-01T00:00:00Z"`, `"9999-12-31T23:59:59.999999Z"`, `"2026-12-02T12:00:00+08:00"`, `"2026-12-02T04:00:00Z"`, `"2026-12-02T04:00:00.000001Z"`, `"2026-12-02T12:00:00Z"`},
	"d":     {`"0001-01-01"`, `"9999-12-31"`, `"2026-02-28"`, `"2024-02-29"`},
	"dec":   {`"99999999.99"`, `"-99999999.99"`, `"0.00"`, `"-0.00"`, `"12.5"`, `"12.50"`, `12.50`, `0`, `"0.01"`, `-0.01`},
	"color": {`"red"`, `"green"`, `"blue"`},
}

var edgeBy = []string{"ann", "bob", "cara", ""}

// edgeSeed writes 40 rows of the edge resource with NULLs (a quarter of the cells), refs to earlier rows, a creator and soft deletes.
func edgeSeed(t *testing.T, s model.Store, rng *rand.Rand) []model.Record {
	var ids []any
	for i := range 40 {
		rec := model.Record{}
		for _, f := range edge.Fields {
			if rng.IntN(4) == 0 {
				continue
			}
			if f.Type == model.Ref {
				if len(ids) > 0 {
					rec[f.Name] = ids[rng.IntN(len(ids))]
				}
				continue
			}
			var v any
			pool := edgeValues[f.Name]
			dec := json.NewDecoder(strings.NewReader(pool[rng.IntN(len(pool))]))
			dec.UseNumber()
			if err := dec.Decode(&v); err != nil {
				t.Fatal(err)
			}
			if num, ok := v.(json.Number); ok && f.Type == model.Decimal { // a decimal of the Record form is text
				v = num.String()
			}
			if str, ok := v.(string); ok {
				v = model.NormalizeValue(f, str)
			}
			rec[f.Name] = v
		}
		rec = model.NewRecord(rec, at(100+i, edgeBy[rng.IntN(len(edgeBy))]))
		if err := s.Do(ctx, func(tx model.Tx) error { return tx.Insert("cond_edge", rec) }); err != nil {
			t.Fatalf("Insert into edge: %v (%v)", err, rec)
		}
		ids = append(ids, rec["id"])
		if i%9 == 4 {
			if err := update(s, "cond_edge", deleted(rec)); err != nil {
				t.Fatal(err)
			}
		}
	}
	all := list(t, s, "cond_edge", model.Query{SortField: "created_at", SortType: model.Time, Limit: 100, IncludeDeleted: true})
	if len(all) != 40 {
		t.Fatalf("seeded 40 edge records, the Store lists %d", len(all))
	}
	return all
}

// boundConditionEdges is boundConditionMatchesStore on the edge values: every operator on every kind it allows, in on an enum, on a
// ref (a NULL among its values) and on created_by, exists, NULLs, text of two normal forms, numbers as JSON numbers, instants with an
// offset. It counts what the generator reached and fails when an operator, a kind, a group or an exists was never generated.
func boundConditionEdges(t *testing.T, s model.Store) {
	rng := rand.New(rand.NewPCG(29, 31)) // #nosec G404 -- a fixed seed: the specimen must repeat, nothing here is secret
	all := edgeSeed(t, s, rng)
	var linked model.Resource
	for _, r := range Resources() {
		if r.Name == "cond_edge" {
			linked = r
		}
	}
	var decl []condition.Field
	for _, f := range edge.Fields {
		decl = append(decl, condition.Field{Name: f.Name, Kind: model.Types[f.Type].Name, Enum: f.Enum != nil, Scale: f.Scale})
	}
	decl = append(decl, condition.Field{Name: "created_by", Kind: "string"})
	names := make([]string, len(decl))
	for i, f := range decl {
		names[i] = f.Name
	}
	reached := map[string]int{}
	var gen func(depth int) string
	gen = func(depth int) string {
		switch k := rng.IntN(12); {
		case k < 8 || depth >= 3:
			name := names[rng.IntN(len(names))]
			f := decl[slices.IndexFunc(decl, func(f condition.Field) bool { return f.Name == name })]
			ops := []string{"eq"}
			switch {
			case name == "created_by" || name == "ref" || name == "color":
				ops = append(ops, "in")
			case f.Kind == "int" || f.Kind == "time" || f.Kind == "date" || f.Kind == "decimal":
				ops = append(ops, "gt", "gte", "lt", "lte")
			}
			op := ops[rng.IntN(len(ops))]
			kind := f.Kind
			if name == "color" {
				kind = "enum"
			}
			if name == "created_by" {
				kind = "stamp"
			}
			reached[kind+" "+op]++
			value := func() string {
				switch rng.IntN(6) {
				case 0:
					if f.Kind == "time" {
						reached["now"]++
						return fmt.Sprintf(`{"now": "%dh"}`, rng.IntN(4000)-2000)
					}
					fallthrough
				case 1, 2:
					reached["ref"]++
					return fmt.Sprintf(`{"ref": "$actor.%s"}`, name)
				}
				reached["literal"]++
				switch name {
				case "created_by":
					return fmt.Sprintf("%q", edgeBy[rng.IntN(3)])
				case "ref":
					return fmt.Sprintf("%q", all[rng.IntN(len(all))]["id"])
				}
				pool := edgeValues[name]
				return pool[rng.IntN(len(pool))]
			}
			if op != "in" {
				return fmt.Sprintf(`{"field": %q, %q: %s}`, name, op, value())
			}
			vs := make([]string, 1+rng.IntN(4))
			for i := range vs {
				vs[i] = value()
			}
			return fmt.Sprintf(`{"field": %q, "in": [%s]}`, name, strings.Join(vs, ","))
		case k < 10:
			head := []string{"any", "all"}[rng.IntN(2)]
			reached[head]++
			subs := make([]string, 1+rng.IntN(3))
			for i := range subs {
				subs[i] = gen(depth + 1)
			}
			return fmt.Sprintf(`{%q: [%s]}`, head, strings.Join(subs, ","))
		default:
			reached["exists"]++
			return fmt.Sprintf(`{"exists": {"resource": "cond_edge", "field": "ref", "where": [%s]}}`, gen(depth+2))
		}
	}
	at := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	for n := range 2500 {
		doc := gen(0)
		c, err := condition.ParseNode([]byte(doc))
		if err != nil {
			t.Fatalf("document %d %s: %v", n, doc, err)
		}
		d := map[string][]condition.Field{condition.Subject: decl, "actor": decl, condition.ExistsSlot("cond_edge"): decl}
		if err := c.Check(d, condition.ModeScope); err != nil {
			t.Fatalf("document %d %s: Check: %v", n, doc, err)
		}
		actor := all[rng.IntN(len(all))]
		slots := map[string]condition.Slot{
			condition.Subject: {Fields: decl}, "actor": {Fields: decl, Rec: actor}, condition.ExistsSlot("cond_edge"): {Fields: decl},
		}
		bound, err := c.Bind(condition.Env{At: at, Mode: condition.ModeScope, Slots: slots})
		if err != nil {
			t.Fatalf("document %d %s: Bind: %v", n, doc, err)
		}
		fs, err := linked.Scope([]model.Cond{bound})
		if err != nil {
			t.Fatalf("document %d %s: Scope: %v", n, doc, err)
		}
		var want, got []string
		err = s.View(ctx, func(tx model.Tx) error {
			for _, rec := range all {
				if !model.IsLive(rec) {
					continue
				}
				if in, err := model.Matches(tx, fs, rec); err != nil {
					return err
				} else if in {
					want = append(want, rec["id"].(string))
				}
			}
			recs, err := tx.List("cond_edge", model.Query{Filters: fs, SortField: "created_at", SortType: model.Time, Limit: 100})
			for _, rec := range recs {
				got = append(got, rec["id"].(string))
			}
			return err
		})
		if err != nil {
			t.Fatalf("document %d %s: %v", n, doc, err)
		}
		slices.Sort(want)
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Fatalf("document %d %s with the actor %v:\nthe Store lists %v\nthe Go check has %v", n, doc, actor, got, want)
		}
	}
	for _, kind := range []string{"string", "int", "bool", "time", "date", "decimal", "ref"} {
		for _, op := range []string{"eq", "gt", "gte", "lt", "lte", "in"} {
			legal := op == "eq" || (op == "in" && kind == "ref") || (op != "in" && slices.Contains([]string{"int", "time", "date", "decimal"}, kind))
			if legal && reached[kind+" "+op] == 0 {
				t.Errorf("the generator never made %s %s: %v", kind, op, reached)
			}
		}
	}
	for _, want := range []string{"enum eq", "enum in", "stamp eq", "stamp in", "any", "all", "exists", "now", "ref", "literal"} {
		if reached[want] == 0 {
			t.Errorf("the generator never made %s: %v", want, reached)
		}
	}
}
