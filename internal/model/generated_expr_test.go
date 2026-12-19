// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"maps"
	"slices"
	"strings"
	"testing"
)

// The table of a resource carries what the root compiled of its fields: the expression of each STORED generated column by its name, and a
// CHECK named <plural>_<field>_check for each Check, after the rules of a Private table.
func TestTheTableCarriesTheGeneratedExpressionsAndTheChecks(t *testing.T) {
	t.Parallel()
	r := Resource{Name: "sale", Plural: "sales", Fields: []Field{
		{Name: "qty", Type: Int, CheckSQL: `"qty" > 0`},
		{Name: "total", Type: Int, Optional: true, Generated: true, GeneratedAs: "x", GeneratedSQL: `"qty" * 10`},
		{Name: "number", Type: String, Optional: true, Generated: true}, // a trigger's: no expression of z0's
	}}
	tb := r.Table()
	if want := map[string]string{"total": `"qty" * 10`}; !maps.Equal(tb.Generated, want) {
		t.Errorf("the generated expressions: %v, want %v", tb.Generated, want)
	}
	if want := []Check{{"sales_qty_check", `"qty" > 0`}}; !slices.Equal(tb.Checks, want) {
		t.Errorf("the checks: %v, want %v", tb.Checks, want)
	}
	if none := (Resource{Name: "a", Plural: "as", Fields: []Field{{Name: "n", Type: Int}}}).Table(); none.Generated != nil || none.Checks != nil {
		t.Errorf("a table with no expression: %v %v", none.Generated, none.Checks)
	}
	private := Resource{Name: "p", Plural: "ps", Private: true, Fields: []Field{{Name: "s", Type: String, Pattern: "[a-z]+"}, {Name: "n", Type: Int, CheckSQL: `"n" > 0`}}}
	if got := private.Table().Checks; len(got) != 2 || got[0].Name != "ps_s_check" || got[1] != (Check{"ps_n_check", `"n" > 0`}) {
		t.Errorf("a Private table's checks: %v, want its Pattern's then the declared one", got)
	}
}

// A GeneratedAs fold is written by z0 with the record: the column holds the app's fold of its field, whatever the record holds of the
// generated field itself (a Hook's value, a stale one), and NULL when the field is empty.
func TestTheValuesOfAGeneratedFoldAreTheFoldOfItsField(t *testing.T) {
	t.Parallel()
	r := Resource{Name: "t", Plural: "ts", Fold: strings.ToUpper, Fields: []Field{
		{Name: "title", Type: String, Optional: true},
		{Name: "key", Type: String, Optional: true, Generated: true, GeneratedAs: "x", FoldFrom: "title"},
		{Name: "after", Type: String, Optional: true},
	}}
	cols := r.Columns()
	at := func(name string) int { return slices.IndexFunc(cols, func(c Column) bool { return c.Name == name }) }
	vals := r.Values(Record{"title": "Nguyễn", "key": "stale", "after": "x"})
	if len(vals) != len(cols) || vals[at("key")] != "NGUYỄN" || vals[at("title")] != "Nguyễn" || vals[at("after")] != "x" {
		t.Fatalf("the values %v, want the fold of title in key, each in its column", vals)
	}
	if vals := r.Values(Record{"key": "stale"}); vals[at("key")] != nil {
		t.Errorf("an empty title folds to %v, want NULL", vals[at("key")])
	}
}

// A GeneratedAs field is a String, a Text, an Int or a Decimal: the schema of any other type is refused.
func TestAGeneratedAsFieldOfAnotherTypeIsRefused(t *testing.T) {
	t.Parallel()
	for _, typ := range []Type{String, Text, Int, Decimal} {
		f := Field{Name: "g", Type: typ, Optional: true, Generated: true, GeneratedAs: "x"}
		if typ == Decimal {
			f.Precision, f.Scale = 10, 2
		}
		if err := f.valueGiverFault(); err != nil {
			t.Errorf("%v: %v", typ, err)
		}
	}
	for _, typ := range []Type{Bool, Time, Date, Email, Domain, Ref} {
		if err := (Field{Name: "g", Type: typ, Generated: true, GeneratedAs: "x"}).valueGiverFault(); err == nil || !strings.Contains(err.Error(), "GeneratedAs") {
			t.Errorf("%v: %v, want the GeneratedAs refusal", typ, err)
		}
	}
	if err := (Field{Name: "g", Type: Bool, Generated: true}).valueGiverFault(); err != nil {
		t.Errorf("a Generated Bool with no expression: %v", err)
	}
}

// A GeneratedAs field declares nothing z0 checks on a written value alone (review L2): PostgreSQL would store a computed value that an Enum,
// a Pattern, a length or a bound refuses, which OpenAPI and a row's enum check would still say cannot be.
func TestAGeneratedAsFieldHasNoBoundOfAWrittenValue(t *testing.T) {
	t.Parallel()
	five := int64(5)
	for name, f := range map[string]Field{
		"an Enum":   {Name: "g", Type: String, Enum: []string{"x", "y"}},
		"a Pattern": {Name: "g", Type: String, Pattern: "[0-9]+"},
		"a MaxLen":  {Name: "g", Type: String, MaxLength: 3},
		"a MinLen":  {Name: "g", Type: Text, MinLength: 3},
		"a Min":     {Name: "g", Type: Int, Min: &five},
		"a Max":     {Name: "g", Type: Int, Max: &five},
	} {
		f.Optional, f.Generated, f.GeneratedAs = true, true, "x"
		if err := f.valueGiverFault(); err == nil || !strings.Contains(err.Error(), "no Enum, Pattern, MinLen, MaxLen, Min or Max") {
			t.Errorf("%s: %v, want it refused", name, err)
		}
		f.GeneratedAs = "" // a value the database gives by its own means (a trigger) keeps them
		if err := f.valueGiverFault(); err != nil {
			t.Errorf("%s of a Generated field with no expression: %v", name, err)
		}
	}
}
