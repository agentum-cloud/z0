// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

// The list of the partitions a request may enter, as the guard of an aggregate reads it.

package condition

import (
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

// invoices is the resource the guard of an aggregate judges: each row names the firm that holds it.
var invoices = model.Resource{Name: "invoice", Fields: []model.Field{{Name: "firm_id", Type: model.Ref, Target: "firm", Optional: true}}}

func partsEnv(rec map[string]any) Env {
	env := listEnv(nil)
	env.Slots[Subject] = Slot{Fields: fieldsOf(invoices)}
	env.Slots["request"] = Slot{Rec: rec, Fields: []Field{{Name: "z0_partitions", Kind: "[]ref"}}}
	return env
}

// An aggregate whose request has NO list counts nothing: the guard the compiler puts before its where (the column is not NULL and is in the
// list) is NULL, not true and not the list of every partition, so the count is that of no row, whatever the table holds. An empty list
// counts nothing too; the control is a list that names a firm, which counts that firm only.
func TestAnAggregateWithoutTheListCountsNothing(t *testing.T) {
	const firmA, firmB = chainA, chainB
	rows := []map[string]any{{"firm_id": firmA}, {"firm_id": firmB}, {"firm_id": nil}}
	guard := func(op string) string {
		return `{"all":[{"field":"firm_id","ne":null},{"field":"firm_id","` + op + `":{"ref":"$request.z0_partitions"}}]}`
	}
	for _, c := range []struct {
		name string
		rec  map[string]any
		want [3]bool // the rows the guard counts
	}{
		{"no list given", map[string]any{}, [3]bool{}},
		{"a list that is NULL", map[string]any{"z0_partitions": nil}, [3]bool{}},
		{"an empty list", map[string]any{"z0_partitions": []string{}}, [3]bool{}},
		{"a list of one firm", map[string]any{"z0_partitions": []string{firmA}}, [3]bool{true, false, false}},
	} {
		_, n, err := parsed(`[]`, guard("in"))
		if err != nil {
			t.Fatal(err)
		}
		cond, err := n.Bind(partsEnv(c.rec))
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		ws, err := invoices.Scope([]model.Cond{cond})
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		for i, row := range rows {
			if got, err := model.Matches(nil, ws, row); err != nil || got != c.want[i] {
				t.Errorf("%s: the row %v is counted %v (%v), want %v", c.name, row, got, err, c.want[i])
			}
		}
	}
	// the atom alone, on the two forms of the list: no list is NULL (unknown), never TRUE
	for _, op := range []string{"in", "not_in"} {
		_, n, err := parsed(`[]`, `{"field":"firm_id","`+op+`":{"ref":"$request.z0_partitions"}}`)
		if err != nil {
			t.Fatal(err)
		}
		cond, err := n.Bind(partsEnv(map[string]any{}))
		if err != nil {
			t.Fatal(err)
		}
		if v, ok := model.ConstOf(cond); !ok || v != model.TriUnknown {
			t.Errorf("%s of a list that was not given binds to %+v, want the constant unknown", op, cond)
		}
	}
}
