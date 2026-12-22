// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package postgres_test

import (
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/agentum-cloud/z0/internal/condition"
	"github.com/agentum-cloud/z0/internal/model"
)

// rowsTx is the third judge: it computes an aggregate and a list in Go over the rows it holds, by resource, and asks no Store, so the
// get and the list of a Store are both held to it.
type rowsTx struct {
	model.Tx
	rows map[string][]model.Record
}

// matching is the live records of resource that satisfy every filter; ok is false when one record is neither TRUE nor FALSE.
func (r rowsTx) matching(resource string, filters []model.Where) (out []model.Record, ok bool, err error) {
	for _, rec := range r.rows[resource] {
		if !model.IsLive(rec) {
			continue
		}
		in, err := model.Eval(r, model.Where{Cmp: model.All, Sub: filters}, rec)
		if err != nil || in == model.TriUnknown {
			return nil, false, err
		}
		if in == model.TriTrue {
			out = append(out, rec)
		}
	}
	return out, true, nil
}

func (r rowsTx) Aggregate(resource string, g model.Agg, field string, filters []model.Where) (string, bool, error) {
	recs, ok, err := r.matching(resource, filters)
	if err != nil || !ok {
		return "", false, err
	}
	vals := []any{}
	for _, rec := range recs {
		if v := rec[field]; v != nil {
			vals = append(vals, v)
		}
	}
	v, ok := model.Aggregate(g, len(recs), vals)
	return v, ok, nil
}

// Members is the two lists in plain Go, a path as a fixed point over all the rows: no queue and no depth K (a test of it builds a chain).
func (r rowsTx) Members(e *model.Expr) ([]any, bool, error) {
	out := []any{}
	add := func(v any) bool {
		if v == nil || slices.Contains(out, v) {
			return false
		}
		out = append(out, v)
		return true
	}
	if e.Op == model.ExprValues {
		recs, ok, err := r.matching(e.Resource, e.Where)
		for _, rec := range recs {
			add(rec[e.Field])
		}
		return out, ok, err
	}
	if from := e.Args[0]; from.IsList() {
		seeds, ok, err := r.Members(from)
		if err != nil || !ok {
			return nil, false, err
		}
		out = seeds
	} else {
		v, ok, err := from.Compute(r)
		if err != nil || !ok {
			return nil, false, err
		}
		add(v)
	}
	child, edge := cmp.Or(e.Key, "id"), e.Field
	if e.Down {
		child, edge = edge, child
	}
	for grew := true; grew; {
		grew = false
		for _, rec := range r.rows[e.Resource] {
			// a join walks its live rows only; a self edge walks deleted rows too
			if (e.Key == "" || model.IsLive(rec)) && slices.Contains(out, rec[child]) && add(rec[edge]) {
				grew = true
			}
		}
	}
	return out, true, nil
}

// bindExpr is the filter of doc under inputs, an aggregate over the specimen or the order; only the bounds of a tree may make Scope
// refuse it.
func bindExpr(t *testing.T, inputs, doc string) (model.Where, error) {
	t.Helper()
	declOf := func(r model.Resource) (decl []condition.Field) {
		for _, f := range r.Fields {
			decl = append(decl, condition.Field{Name: f.Name, Kind: model.Types[f.Type].Name, Scale: f.Scale, Target: f.Target})
		}
		return decl
	}
	decl, orders := declOf(specimen), declOf(order)
	in, err := condition.ParseInputs([]byte(inputs))
	if err != nil {
		t.Fatalf("%s: %v", inputs, err)
	}
	n, err := condition.ParseNode([]byte(doc))
	if err != nil {
		t.Fatalf("%s: %v", doc, err)
	}
	slots := map[string]condition.Slot{condition.Subject: {Fields: decl}, condition.ResourceSlot("specimen"): {Fields: decl}, condition.ResourceSlot("order"): {Fields: orders}}
	if err := n.Check(map[string][]condition.Field{condition.Subject: decl, condition.ResourceSlot("specimen"): decl, condition.ResourceSlot("order"): orders}, in...); err != nil {
		t.Fatalf("%s %s: check: %v", inputs, doc, err)
	}
	c, err := n.Bind(condition.Env{At: time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC), Slots: slots, Inputs: in})
	if err != nil {
		t.Fatalf("%s %s: bind: %v", inputs, doc, err)
	}
	r := specimen
	r.Peers = map[string]model.Resource{"specimen": specimen, "order": order}
	ws, err := r.Scope([]model.Cond{c})
	if err != nil {
		return model.Where{}, err
	}
	return ws[0], nil
}

// threeValues is threeValuesOf on the specimens.
func threeValues(t *testing.T, s model.Store, all []model.Record, f model.Where, what string) map[string]model.Tri {
	t.Helper()
	return threeValuesOf(t, s, map[string][]model.Record{"specimen": all}, "specimen", f, what)
}

// threeValuesOf is f on every live record of resource, which the Store must say the same of in three places: the get (the Go check
// with the Store's own Aggregate and Members), the list (TRUE) and the list of the deny side of an Unless (FALSE); a record in
// neither list is NULL.
func threeValuesOf(t *testing.T, s model.Store, rows map[string][]model.Record, resource string, f model.Where, what string) map[string]model.Tri {
	t.Helper()
	pure := rowsTx{rows: rows}
	want := map[string]model.Tri{}
	err := s.View(ctx, func(tx model.Tx) error {
		listed := func(f model.Where) (map[string]bool, error) {
			recs, err := tx.List(resource, model.Query{Filters: []model.Where{f}, SortField: "created_at", SortType: model.Time, Limit: 100})
			ids := map[string]bool{}
			for _, rec := range recs {
				ids[rec["id"].(string)] = true
			}
			return ids, err
		}
		// f beside itself reads every aggregate and list twice, which a Store may compute once (Cond3 lateral_agrees): the same lists
		both := model.Where{Cmp: model.All, Sub: []model.Where{f, f}}
		for _, g := range []model.Where{both, {Cmp: model.Unless, Sub: []model.Where{{Cmp: model.All}, both}}} {
			one := f
			if g.Cmp == model.Unless {
				one = model.Where{Cmp: model.Unless, Sub: []model.Where{{Cmp: model.All}, f}}
			}
			want, err := listed(one)
			if err != nil {
				return err
			}
			got, err := listed(g)
			if err != nil {
				return err
			}
			if !maps.Equal(got, want) {
				t.Errorf("%s: read twice the list is %v, read once %v", what, got, want)
			}
		}
		yes, err := listed(f)
		if err != nil {
			return err
		}
		no, err := listed(model.Where{Cmp: model.Unless, Sub: []model.Where{{Cmp: model.All}, f}})
		if err != nil {
			return err
		}
		for _, rec := range rows[resource] {
			if !model.IsLive(rec) {
				continue
			}
			id := rec["id"].(string)
			v, err := model.Eval(pure, f, rec)
			if err != nil {
				return err
			}
			get, err := model.Eval(tx, f, rec)
			if err != nil {
				return err
			}
			list := model.TriUnknown
			if yes[id] {
				list = model.TriTrue
			}
			if no[id] {
				list -= model.TriUnknown // FALSE; a record in both lists falls to FALSE or below and differs
			}
			if get != v || list != v || yes[id] && no[id] {
				t.Errorf("%s on %v:\nthe get says %v, the list %v, the Go check %v", what, rec, get, list, v)
			}
			want[id] = v
		}
		return nil
	})
	if err != nil {
		t.Fatalf("%s: %v", what, err)
	}
	if t.Failed() {
		t.FailNow()
	}
	return want
}

// exprSeed writes 24 specimens: small numbers and NULLs, refs to the first four rows, two soft deletes.
func exprSeed(t *testing.T, s model.Store, rng *rand.Rand) []model.Record {
	pick := func(rec model.Record, field string, vals ...any) {
		if v := vals[rng.IntN(len(vals))]; v != nil {
			rec[field] = v
		}
	}
	var ids []any
	for i := range 24 {
		rec := model.Record{}
		pick(rec, "v_int", nil, json.Number("-3"), json.Number("0"), json.Number("1"), json.Number("2"), json.Number("7"), json.Number("9007199254740991"))
		pick(rec, "v_decimal", nil, "0.00", "0.50", "-1.25", "2.00", "3.33")
		pick(rec, "v_bool", nil, true, false)
		pick(rec, "v_string", nil, "a", "b")
		if len(ids) > 0 {
			pick(rec, "v_ref", append([]any{nil}, ids[:min(4, len(ids))]...)...)
		}
		rec = insert(t, s, "specimen", i+1, rec)
		ids = append(ids, rec["id"])
		if i%11 == 5 {
			if err := update(s, "specimen", deleted(rec)); err != nil {
				t.Fatal(err)
			}
		}
	}
	return list(t, s, "specimen", model.Query{SortField: "created_at", SortType: model.Time, Limit: 100, IncludeDeleted: true})
}

// exprMatchesStore is Cond3 compile_faithful on a Store: random inputs of arithmetic, aggregates and lists, a random condition over
// them, and the same three values from the get, the list and the plain Go check. The join of a path is listsMatchStore.
func exprMatchesStore(t *testing.T, s model.Store) {
	rng := rand.New(rand.NewPCG(41, 43)) // #nosec G404 -- a fixed seed: the documents must repeat
	all := exprSeed(t, s, rng)
	one := func(xs ...string) string { return xs[rng.IntN(len(xs))] }
	input := func(k int) string { return fmt.Sprintf(`{"ref":"$input.i%d"}`, rng.IntN(k)) }
	var number func(k, depth int) string
	var where func(k int) string
	number = func(k, depth int) string {
		switch n := rng.IntN(10); {
		case n == 0 && k > 0 || n == 1 && k > 0:
			return input(k)
		case n < 3:
			return one("0", "1", "3", "-1.5", "0.25", "null")
		case n < 5 || depth >= 2:
			return one(`{"ref":"$record.v_int"}`, `{"ref":"$record.v_decimal"}`)
		case n < 7:
			return fmt.Sprintf(`{%q:[%s,%s]}`, one("+", "-", "*", "/"), number(k, depth+1), number(k, depth+1))
		}
		fn := string(model.Aggs[rng.IntN(len(model.Aggs))])
		field := ""
		if fn != "count" {
			field = fmt.Sprintf(`"field":%q,`, one("v_int", "v_decimal"))
		}
		return fmt.Sprintf(`{%q:{"resource":"specimen",%s"where":%s}}`, fn, field, where(k))
	}
	where = func(k int) string {
		ws := []string{
			`{"any":[{"field":"v_bool","eq":true},{"field":"v_bool","eq":false}]}`,
			`{"field":"v_ref","eq":{"ref":"$record.id"}}`,
			`{"field":"v_ref","eq":{"ref":"$record.v_ref"}}`,
			`{"field":"v_int","lte":{"ref":"$record.v_int"}}`,
			`{"field":"v_bool","eq":true}`,
			`{"field":"v_int","eq":null}`,
			`{"field":"v_int","gt":{"/":[{"ref":"$record.v_int"},2]}}`,
			`{"field":"v_int","lt":{"ref":"$input.bad"}}`,
			`{"field":"v_ref","in":{"ref":"$input.up"}}`,
			`{"field":"v_ref","not_in":{"ref":"$input.vals"}}`,
			// the set atoms (VERDICT-18.20 L4): the chain column is a set (empty for a direct write), a text column or a text member that is NULL makes the set NULL
			`{"field":"created_via","intersects":{"set":["z"]}}`,
			`{"field":"created_via","subset":{"set":[{"ref":"$row.v_string"}]}}`,
			`{"field":"created_via","superset":{"set":[]}}`,
			`{"field":"created_via","eq":{"set":[]}}`,
			`{"field":"created_via","ne":{"intersection":[{"set":["a"]},{"set":["b"]}]}}`,
			`{"field":"v_string","in":{"union":[{"set":["a"]},{"set":[{"ref":"$row.v_string"}]}]}}`,
			`{"field":"v_string","not_in":{"difference":[{"set":["a","b"]},{"set":["b"]}]}}`,
		}
		if k > 0 {
			ws = append(ws, `{"field":"v_decimal","gt":`+input(k)+`}`, fmt.Sprintf(`{"field":"$input.i%d","eq":null}`, rng.IntN(k)),
				`{"field":"$input.i0","not_in":[1,`+input(k)+`]}`)
		}
		return one(ws...)
	}
	var cond func(k, depth int) string
	cond = func(k, depth int) string {
		if depth < 2 && rng.IntN(4) == 0 {
			if rng.IntN(3) == 0 { // a not wraps one condition: UNKNOWN stays UNKNOWN
				return fmt.Sprintf(`{"not":%s}`, cond(k, depth+1))
			}
			return fmt.Sprintf(`{%q:[%s,%s]}`, one("any", "all"), cond(k, depth+1), cond(k, depth+1))
		}
		switch rng.IntN(12) {
		case 11: // a text input is a set of one (or the chain it holds) on the left of a set operator, a set value on the right
			return one(`{"field":"$input.s","in":{"set":["a","b"]}}`, `{"field":"$input.s","intersects":{"set":["a"]}}`, `{"field":"$input.s","subset":{"set":["a","b"]}}`,
				`{"field":"$input.r","not_in":{"union":[{"set":["x"]},{"set":["a","b"]}]}}`, `{"field":"$input.s","superset":{"intersection":[{"set":["a"]},{"set":["b"]}]}}`)
		case 8, 9:
			return one(`{"field":"v_ref","in":{"ref":"$input.vals"}}`, `{"field":"v_ref","not_in":{"ref":"$input.up"}}`,
				`{"field":"$input.me","in":{"ref":"$input.up"}}`, `{"field":"$input.r","not_in":{"ref":"$input.vals"}}`)
		case 10:
			return fmt.Sprintf(`{"field":"$input.i%d",%q:{"ref":"$input.nums"}}`, rng.IntN(k), one("in", "not_in"))
		case 0:
			return one(`{"field":"v_string","eq":{"ref":"$input.s"}}`, `{"field":"$input.s","eq":"a"}`, `{"field":"$input.s","ne":null}`,
				`{"field":"v_ref","eq":{"ref":"$input.r"}}`, `{"field":"v_ref","not_in":[{"ref":"$input.r"},{"ref":"$input.me"}]}`, `{"field":"$input.r","in":[{"ref":"$input.me"},{"ref":"$input.r"}]}`)
		case 1:
			return fmt.Sprintf(`{"field":"$input.i%d",%q:null}`, rng.IntN(k), one("eq", "ne"))
		}
		left := one(fmt.Sprintf("$input.i%d", rng.IntN(k)), fmt.Sprintf("$input.i%d", rng.IntN(k)), "v_int", "v_decimal")
		leaf := func() string { // a row reads no $record and aggregates nothing: what it computes with, an input holds
			if strings.HasPrefix(left, "$") && rng.IntN(2) == 0 {
				return one("0", "1", "3", "-1.5", "0.25")
			}
			return input(k)
		}
		value := func() string {
			if rng.IntN(3) == 0 {
				return fmt.Sprintf(`{%q:[%s,%s]}`, one("+", "-", "*", "/"), leaf(), leaf())
			}
			return leaf()
		}
		if strings.HasPrefix(left, "$") && rng.IntN(4) == 0 { // a column takes in only when it is an id or an enum
			return fmt.Sprintf(`{"field":%q,%q:[%s,%s]}`, left, one("in", "not_in"), value(), value())
		}
		return fmt.Sprintf(`{"field":%q,%q:%s}`, left, one("eq", "ne", "gt", "gte", "lt", "lte"), value())
	}
	words := []string{`"count"`, `"sum"`, `"min"`, `"max"`, `"mean"`, `"median"`, `"+"`, `"-"`, `"*"`, `"/"`,
		`in":{"ref":"$input.vals"}`, `in":{"ref":"$input.up"}`, `in":{"ref":"$input.nums"}`,
		`"intersects"`, `"subset"`, `"superset"`, `"union"`, `"intersection"`, `"difference"`}
	seen, tris, judged := map[string]int{}, map[model.Tri]int{}, 0
	for range 500 {
		k := 1 + rng.IntN(3)
		inputs := []string{`{"name":"s","value":{"ref":"$record.v_string"}}`, `{"name":"r","value":{"ref":"$record.v_ref"}}`, `{"name":"me","value":{"ref":"$record.id"}}`,
			`{"name":"bad","value":{"/":[1,{"ref":"$record.v_int"}]}}`}
		// the lists come before the numbers, whose wheres read them; the where of a list reads only bad
		list := func(name, value string) {
			inputs = append(inputs, fmt.Sprintf(`{"name":%q,"value":%s}`, name, value))
		}
		plain := func() string {
			return one(`{"field":"v_bool","eq":true}`, `{"field":"v_int","eq":null}`, `{"field":"v_ref","eq":{"ref":"$record.v_ref"}}`,
				`{"field":"v_int","lte":{"ref":"$record.v_int"}}`, `{"field":"v_int","lt":{"ref":"$input.bad"}}`, `{"field":"v_string","ne":null}`)
		}
		list("vals", fmt.Sprintf(`{"values":{"resource":"specimen","field":"v_ref","where":%s}}`, plain()))
		list("up", fmt.Sprintf(`{"path":{"resource":"specimen","edge":"v_ref","from":{"ref":%q}}}`, one("$record.v_ref", "$record.id", "$input.vals")))
		list("nums", fmt.Sprintf(`{"values":{"resource":"specimen","field":%q,"where":%s}}`, one("v_int", "v_decimal"), plain()))
		for i := range k {
			v := number(i, 0)
			if v == "null" {
				v = `{"+":[null,1]}`
			}
			inputs = append(inputs, fmt.Sprintf(`{"name":"i%d","value":%s}`, i, v))
		}
		in, doc := "["+strings.Join(inputs, ",")+"]", cond(k, 0)
		f, err := bindExpr(t, in, doc)
		if err != nil {
			if !strings.Contains(err.Error(), "more than") {
				t.Fatalf("%s %s: %v", in, doc, err)
			}
			continue
		}
		judged++
		for _, word := range words {
			if strings.Contains(in+doc, word) && (word != `"/"` || strings.Contains(strings.Join(inputs[4:], ""), word)) {
				seen[word]++
			}
		}
		for _, v := range threeValues(t, s, all, f, in+" "+doc) {
			tris[v]++
		}
	}
	if judged < 400 || len(seen) != len(words) || len(tris) != 3 {
		t.Errorf("the generator judged %d documents, reached %v and the values %v", judged, seen, tris)
	}
}

// exprCase is a condition over the input x and the one value it must have on every record.
type exprCase struct {
	x, doc string
	want   model.Tri
}

// exprCases holds each case on three records, the get and the list: a case that is not TRUE is refused on get and hidden on list.
// before are inputs declared ahead of x.
func exprCases(t *testing.T, s model.Store, cases []exprCase, before ...string) {
	for i, rec := range []model.Record{
		{"v_string": "a", "v_int": json.Number("4")}, {"v_string": "a"}, {"v_string": "b", "v_int": json.Number("1")},
	} {
		insert(t, s, "specimen", i+1, rec)
	}
	all := list(t, s, "specimen", model.Query{SortField: "created_at", SortType: model.Time, Limit: 100})
	for _, c := range cases {
		inputs := append(slices.Clone(before), `{"name":"x","value":`+c.x+`}`)
		f, err := bindExpr(t, "["+strings.Join(inputs, ",")+"]", c.doc)
		if err != nil {
			t.Fatalf("%s %s: %v", c.x, c.doc, err)
		}
		for id, v := range threeValues(t, s, all, f, c.x+" "+c.doc) {
			if v != c.want {
				t.Errorf("%s %s on %s: %v, want %v", c.x, c.doc, id, v, c.want)
			}
		}
	}
}

// aggOf is the aggregate fn of v_int (of nothing, for count) over the rows whose v_string is s.
func aggOf(fn, s string) string {
	field := `"field":"v_int",`
	if fn == "count" {
		field = ""
	}
	return `{"` + fn + `":{"resource":"specimen",` + field + `"where":{"field":"v_string","eq":"` + s + `"}}}`
}

const (
	xIsNull  = `{"field":"$input.x","eq":null}`
	xNotNull = `{"field":"$input.x","ne":null}`
)

// skipNullBreaks is Cond3 skip_null_breaks: SQL's sum over a NULL is the sum of the rest, and the compile must not take it.
func skipNullBreaks(t *testing.T, s model.Store) {
	var cases []exprCase
	for _, fn := range []string{"sum", "min", "max", "mean", "median"} {
		x := aggOf(fn, "a") // over 4 and NULL
		cases = append(cases, exprCase{x, xIsNull, model.TriUnknown}, exprCase{x, `{"field":"$input.x","eq":4}`, model.TriUnknown},
			exprCase{x, `{"field":"$input.x","ne":4}`, model.TriUnknown}, exprCase{x, `{"field":"v_int","ne":{"ref":"$input.x"}}`, model.TriUnknown},
			exprCase{aggOf(fn, "b"), `{"field":"$input.x","eq":1}`, model.TriTrue})
	}
	exprCases(t, s, cases)
}

// isNullBreaks is Cond3 is_null_breaks: SQL's IS NULL of a sum that cannot be computed is TRUE, and the compile must say NULL.
func isNullBreaks(t *testing.T, s model.Store) {
	var cases []exprCase
	for _, x := range []string{aggOf("sum", "a"), aggOf("min", "none"), `{"+":[` + aggOf("max", "none") + `,1]}`} {
		cases = append(cases, exprCase{x, xIsNull, model.TriUnknown}, exprCase{x, xNotNull, model.TriUnknown})
	}
	exprCases(t, s, cases)
}

// divZeroBreaks is Cond3 div_zero_breaks: a division by zero cannot be computed, whether the zero is written or counted.
func divZeroBreaks(t *testing.T, s model.Store) {
	var cases []exprCase
	for _, x := range []string{
		`{"/":[1,0]}`, `{"/":[{"ref":"$record.v_int"},0]}`, `{"/":[null,` + aggOf("count", "none") + `]}`,
		`{"/":[1,{"-":[` + aggOf("count", "a") + `,2]}]}`, `{"/":[{"/":[1,` + aggOf("count", "none") + `]},1]}`,
	} {
		cases = append(cases, exprCase{x, xIsNull, model.TriUnknown}, exprCase{x, xNotNull, model.TriUnknown},
			exprCase{x, `{"field":"$input.x","eq":1}`, model.TriUnknown})
	}
	// by NULL it is NULL, and a third is truncated at 12 places
	cases = append(cases, exprCase{`{"/":[` + aggOf("count", "a") + `,null]}`, xIsNull, model.TriTrue},
		exprCase{`{"/":[` + aggOf("count", "none") + `,3]}`, `{"field":"$input.x","eq":0}`, model.TriTrue},
		exprCase{`{"/":[{"-":[` + aggOf("count", "none") + `,` + aggOf("count", "a") + `]},3]}`, `{"field":"$input.x","eq":-0.666666666666}`, model.TriTrue})
	exprCases(t, s, cases)
}

// countEmpty is Cond3 count_empty and empty_sum_zero (empty_sum_story, other_lines_story): a count and a sum of no record are 0, not
// NULL, over an empty table (order) and over one whose every row is FALSE (the specimens of "none"); min, max, mean and median of no
// record cannot be computed. The get (the store's Aggregate) of the empty table is asked before any specimen is written.
func countEmpty(t *testing.T, s model.Store) {
	err := s.View(ctx, func(tx model.Tx) error {
		for _, g := range model.Aggs {
			v, ok, err := tx.Aggregate("specimen", g, "v_int", nil)
			if want := g == model.AggCount || g == model.AggSum; err != nil || ok != want || want && v != "0" {
				t.Errorf("%s of an empty table: %q %v %v, want 0: %v", g, v, ok, err, want)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	var cases []exprCase
	for _, g := range model.Aggs {
		empty := `{"` + string(g) + `":{"resource":"order","field":"total","where":{"field":"number","ne":null}}}`
		if g == model.AggCount {
			empty = `{"count":{"resource":"order","where":{"field":"number","ne":null}}}`
		}
		for _, x := range []string{empty, aggOf(string(g), "none")} {
			if g == model.AggCount || g == model.AggSum {
				cases = append(cases, exprCase{x, `{"field":"$input.x","eq":0}`, model.TriTrue}, exprCase{x, xIsNull, model.TriFalse},
					exprCase{x, `{"field":"$input.x","gt":0}`, model.TriFalse})
				continue
			}
			cases = append(cases, exprCase{x, `{"field":"$input.x","eq":0}`, model.TriUnknown}, exprCase{x, xIsNull, model.TriUnknown})
		}
	}
	exprCases(t, s, append(cases,
		exprCase{aggOf("count", "a"), `{"field":"$input.x","eq":2}`, model.TriTrue}, // a row with a NULL counts
		exprCase{aggOf("sum", "b"), `{"field":"$input.x","eq":1}`, model.TriTrue}))
}

// countAll is the input of a count of the specimens that satisfy every one of where.
func countAll(where ...string) string {
	return `{"count":{"resource":"specimen","where":{"all":[` + strings.Join(where, ",") + `]}}}`
}

// The wheres of the cases below, over the records of exprCases: ("a", 4), ("a", NULL) and ("b", 1).
const (
	isA    = `{"field":"v_string","eq":"a"}`
	isB    = `{"field":"v_string","eq":"b"}`
	isNone = `{"field":"v_string","eq":"none"}`
	by0    = `{"field":"v_int","eq":{"/":[1,0]}}`
)

// unknownCount holds a count that some record leaves neither TRUE nor FALSE: it cannot be computed, so no comparison of it is TRUE
// or FALSE, is_null and not_null included.
func unknownCount(x string) []exprCase {
	var cases []exprCase
	for _, doc := range []string{`{"field":"$input.x","eq":0}`, `{"field":"$input.x","gte":1}`, xIsNull, xNotNull, `{"field":"v_int","ne":{"ref":"$input.x"}}`} {
		cases = append(cases, exprCase{x, doc, model.TriUnknown})
	}
	return cases
}

// countIs holds a count that can be computed.
func countIs(x string, n int) exprCase {
	return exprCase{x, fmt.Sprintf(`{"field":"$input.x","eq":%d}`, n), model.TriTrue}
}

// whereUnknownBreaks is Cond3 where_unknown_breaks: a where that reads what cannot be computed does not count 0, and the other
// aggregates of it cannot be computed either.
func whereUnknownBreaks(t *testing.T, s model.Store) {
	cases := unknownCount(countAll(isA, by0))
	for _, fn := range []string{"sum", "min", "max", "mean", "median"} { // row ("a", 4) alone would be TRUE
		x := `{"` + fn + `":{"resource":"specimen","field":"v_int","where":{"any":[{"field":"v_int","eq":4},` + by0 + `]}}}`
		cases = append(cases, exprCase{x, `{"field":"$input.x","eq":4}`, model.TriUnknown}, exprCase{x, xIsNull, model.TriUnknown})
	}
	// where_unknown_refuses (other_lines_story): no record is TRUE and ("a", NULL) is NULL, so the sum is unknown, never the 0 of no record
	noneTrue := `{"sum":{"resource":"specimen","field":"v_int","where":{"field":"v_int","eq":5}}}`
	for _, doc := range []string{`{"field":"$input.x","eq":0}`, xIsNull, `{"field":"$input.x","gt":0}`} {
		cases = append(cases, exprCase{noneTrue, doc, model.TriUnknown})
	}
	// every record is FALSE on the first condition, so what cannot be computed is never reached
	exprCases(t, s, append(cases, countIs(countAll(isNone, by0), 0)))
}

// nestedAggBreaks is Cond3 nested_agg_breaks: the where reads an aggregate that cannot be computed.
func nestedAggBreaks(t *testing.T, s model.Store) {
	exprCases(t, s, unknownCount(countAll(isB, `{"field":"v_int","lte":{"ref":"$input.m"}}`)), `{"name":"m","value":`+aggOf("max", "none")+`}`)
}

// nullFieldRefuses is Cond3 null_field_refuses: an empty field compared is an unknown, unless another condition of an all is FALSE
// or the comparison is with null, which is definite.
func nullFieldRefuses(t *testing.T, s model.Store) {
	var cases []exprCase
	for _, w := range []string{`{"field":"v_int","eq":5}`, `{"field":"v_int","ne":5}`, `{"field":"v_int","gt":5}`,
		`{"field":"v_int","eq":{"ref":"$record.v_int"}}`} {
		cases = append(cases, unknownCount(countAll(isA, w))...)
	}
	exprCases(t, s, append(cases, countIs(countAll(isB, `{"field":"v_int","eq":5}`), 0),
		countIs(countAll(isA, `{"field":"v_int","eq":null}`), 1), countIs(countAll(isA, `{"field":"v_int","ne":null}`), 1),
		// one TRUE of an any decides it
		countIs(countAll(`{"any":[{"field":"v_int","eq":5},`+isA+`]}`), 2)))
}

// rowDivBreaks is Cond3 row_div_breaks, on a where that reads the record judged: the count errs for the records it errs for and no
// other (the list's SQL is correlated), and a record that is FALSE on another condition blocks nothing.
func rowDivBreaks(t *testing.T, s model.Store) {
	for i, rec := range []model.Record{{"v_string": "a", "v_int": json.Number("4")}, {"v_string": "b", "v_int": json.Number("1")}, {"v_string": "c"}} {
		insert(t, s, "specimen", i+1, rec)
	}
	all := list(t, s, "specimen", model.Query{SortField: "created_at", SortType: model.Time, Limit: 100})
	div := `{"field":"v_int","gt":{"/":[1,{"-":[{"ref":"$record.v_int"},4]}]}}` // by zero on ("a", 4); on ("c") it divides by NULL
	own := `{"field":"v_int","eq":{"ref":"$record.v_int"}}`                     // empty on ("c")
	for _, c := range []struct {
		x       string
		unknown string // the v_string of the records judged for which x cannot be computed
	}{
		{countAll(isA, div), "ac"},
		{countAll(isB, own), "c"},
		{countAll(isNone, div), ""},
		{countAll(isNone, own), ""},
	} {
		f, err := bindExpr(t, `[{"name":"x","value":`+c.x+`}]`, `{"field":"$input.x","gte":0}`)
		if err != nil {
			t.Fatal(err)
		}
		got := threeValues(t, s, all, f, c.x)
		for _, rec := range all {
			want := model.TriTrue
			if strings.Contains(c.unknown, rec["v_string"].(string)) {
				want = model.TriUnknown
			}
			if v := got[rec["id"].(string)]; v != want {
				t.Errorf("%s on %v: %v, want %v", c.x, rec, v, want)
			}
		}
	}
}

// guardNarrowed holds the three values of a where with `column = v`, which a Store may use to look for the unknown records: an empty
// column, an empty v and mixed records answer as the Go check.
func guardNarrowed(t *testing.T, s model.Store) {
	for i, rec := range []model.Record{
		{"v_string": "a", "v_int": json.Number("4")}, {"v_int": json.Number("1")}, {"v_string": "b", "v_int": json.Number("2")}, {"v_int": json.Number("4")},
	} {
		insert(t, s, "specimen", i+1, rec)
	}
	all := list(t, s, "specimen", model.Query{SortField: "created_at", SortType: model.Time, Limit: 100})
	own := `{"field":"v_string","eq":{"ref":"$record.v_string"}}`
	of := func(n int) string { return fmt.Sprintf(`{"field":"v_int","eq":%d}`, n) }
	for _, c := range []struct {
		x       string
		unknown string // the v_int of the records judged for which x cannot be computed
	}{
		{countAll(isA), "1244"},                        // an empty column is unknown beside a v that is not
		{countAll(isA, of(1)), "1244"},                 // and decides alone
		{countAll(isA, of(2)), ""},                     // FALSE on another condition: no record is unknown
		{countAll(`{"all":[`+isA+`]}`, of(4)), "1244"}, // the same inside a nested all
		{countAll(own, of(2)), "14"},                   // an empty v: every record not FALSE elsewhere is unknown, ("b", 2) too
		{countAll(own, of(1)), "1244"},                 // the record of the empty column
		{countAll(own, of(7)), ""},
		{countAll(`{"field":"v_ref","eq":{"ref":"$record.id"}}`, of(2)), "1244"}, // a v that is never empty
	} {
		f, err := bindExpr(t, `[{"name":"x","value":`+c.x+`}]`, `{"field":"$input.x","gte":0}`)
		if err != nil {
			t.Fatal(err)
		}
		got := threeValues(t, s, all, f, c.x)
		var unknown []string
		for _, rec := range all {
			if got[rec["id"].(string)] == model.TriUnknown {
				unknown = append(unknown, string(rec["v_int"].(json.Number)))
			}
		}
		slices.Sort(unknown)
		if u := strings.Join(unknown, ""); u != c.unknown {
			t.Errorf("%s: unknown for %q, want %q", c.x, u, c.unknown)
		}
	}
}

// notinFalseInert is Cond3 notin_false_inert: a not_in FALSE for every value of what cannot be computed makes no record err.
func notinFalseInert(t *testing.T, s model.Store) {
	w := `{"field":"$input.one","not_in":[1,{"ref":"$input.bad"}]}`
	exprCases(t, s, []exprCase{countIs(countAll(isA, w), 0)}, `{"name":"one","value":1}`, `{"name":"bad","value":{"/":[1,0]}}`)
}

// whereOrderAfterAValuesList holds a where that reads a values list before an atom of the record it tests (a chain column): the read
// compiles a record of its own, and the atom after it still finds the record of the where (the n.row restore of records).
func whereOrderAfterAValuesList(t *testing.T, s model.Store) {
	mine := `{"name":"mine","value":{"values":{"resource":"specimen","field":"id","where":{"field":"v_int","eq":4}}}}`
	inMine := `{"field":"id","in":{"ref":"$input.mine"}}`
	viaZ := `{"field":"created_via","intersects":{"set":["z"]}}` // a direct write is the empty chain: FALSE
	exprCases(t, s, []exprCase{countIs(countAll(inMine, viaZ), 0)}, mine)
}

// peerExists is the condition that a live record of resource, whose ref field holds the id of the record judged, satisfies every c: the
// count of them is at least 1.
func peerExists(resource, ref string, cs ...model.Cond) model.Cond {
	where := append([]model.Cond{model.CondExpr(ref, nil, model.Eq, &model.Expr{Op: model.ExprOuter, Field: "id"})}, cs...)
	n := &model.Expr{Op: model.ExprAgg, Agg: model.AggCount, Resource: resource, Conds: where}
	return model.CondExpr("", n, model.Gte, &model.Expr{Op: model.ExprLit, Type: model.Decimal, Value: "1"})
}
