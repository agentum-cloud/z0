// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import "testing"

// shareRes has an edge (indexed by Filter), a Unique code, a Sort level, a plain status, and a tuple whose first name is `team`.
var shareRes = Resource{Name: "share", Plural: "shares", Uniques: [][]string{{"team", "doc_id"}}, Fields: []Field{
	{Name: "doc_id", Type: Ref, Target: "doc", Filter: true},
	{Name: "code", Type: String, MaxLength: 20, Unique: true},
	{Name: "level", Type: Int, Sort: true},
	{Name: "status", Type: String, MaxLength: 20},
	{Name: "team", Type: String, MaxLength: 20},
}}

func TestWhatIsIndexedIsTheLeadingColumnOfAnIndexZ0Declares(t *testing.T) {
	for field, want := range map[string]bool{
		"id": true, "doc_id": true, "code": true, "level": true, "team": true, "created_at": true, "updated_at": true,
		"status": false, "deleted_at": false, "nothing": false,
	} {
		if got := shareRes.Indexed(field); got != want {
			t.Errorf("Indexed(%q) = %v, want %v", field, got, want)
		}
	}
	// the second column of a tuple does not lead an index
	two := Resource{Name: "pair", Plural: "pairs", Uniques: [][]string{{"a", "b"}}, Fields: []Field{{Name: "a", Type: String, MaxLength: 5}, {Name: "b", Type: String, MaxLength: 5}}}
	if !two.Indexed("a") || two.Indexed("b") {
		t.Fatalf("a tuple (a, b) answers a, not b: a %v, b %v", two.Indexed("a"), two.Indexed("b"))
	}
}

func TestAReadIsNarrowedByATopLevelEqOnAnIndexedColumn(t *testing.T) {
	outer := func(f string) *Expr { return &Expr{Op: ExprOuter, Field: f} }
	lit := &Expr{Op: ExprLit, Type: String, Value: "x"}
	eq := func(field string, v any) Where { return Where{Field: field, Cmp: Eq, Value: v} }
	notNarrowing := Where{Field: "code", Cmp: In, Value: []any{"a", "b"}}
	for name, c := range map[string]struct {
		ws   []Where
		want bool
	}{
		"a column of the record judged":    {[]Where{eq("doc_id", outer("id"))}, true},
		"a constant":                       {[]Where{eq("code", "x")}, true},
		"a literal expression":             {[]Where{eq("code", lit)}, true},
		"the primary key":                  {[]Where{eq("id", outer("doc_id"))}, true},
		"inside an all":                    {[]Where{{Cmp: All, Sub: []Where{eq("status", "x"), eq("code", "y")}}}, true},
		"the second of two conjuncts":      {[]Where{eq("status", "x"), eq("level", outer("level"))}, true},
		"an unindexed column":              {[]Where{eq("status", "x")}, false},
		"in is not narrowing":              {[]Where{notNarrowing}, false},
		"gt is not narrowing":              {[]Where{{Field: "level", Cmp: Gt, Value: 1}}, false},
		"inside an any":                    {[]Where{{Cmp: Any, Sub: []Where{eq("code", "x"), eq("code", "y")}}}, false},
		"a NULL literal is not a value":    {[]Where{eq("code", &Expr{Op: ExprLit, Type: String})}, false},
		"NULL is not a value":              {[]Where{eq("code", nil)}, false},
		"an expression of the record":      {[]Where{eq("level", &Expr{Op: ExprAdd, Args: []*Expr{outer("level"), lit}})}, false},
		"a comparison of an expression":    {[]Where{{Left: outer("level"), Cmp: Eq, Value: 1}}, false},
		"nothing":                          {nil, false},
		"an aggregate on the other side":   {[]Where{eq("code", &Expr{Op: ExprAgg, Agg: AggCount, Resource: "x"})}, false},
		"an unindexed field of the record": {[]Where{eq("status", outer("status"))}, false},
	} {
		if got := shareRes.Narrowed(c.ws); got != c.want {
			t.Errorf("%s: Narrowed = %v, want %v", name, got, c.want)
		}
	}
}

func TestAReadExprIsNarrowedByItsTargetsIndexes(t *testing.T) {
	peers := map[string]Resource{"share": shareRes}
	by := func(field string) []Where {
		return []Where{{Field: field, Cmp: Eq, Value: &Expr{Op: ExprOuter, Field: "id"}}}
	}
	for name, c := range map[string]struct {
		e    *Expr
		want bool
	}{
		"an aggregate on an edge":      {&Expr{Op: ExprAgg, Agg: AggCount, Resource: "share", Where: by("doc_id")}, true},
		"values on a plain column":     {&Expr{Op: ExprValues, Resource: "share", Field: "code", Where: by("status")}, false},
		"values on a Unique column":    {&Expr{Op: ExprValues, Resource: "share", Field: "code", Where: by("code")}, true},
		"a path walks by an index":     {&Expr{Op: ExprPath, Resource: "share", Field: "doc_id"}, true},
		"a resource that is not there": {&Expr{Op: ExprAgg, Agg: AggCount, Resource: "gone", Where: by("doc_id")}, false},
		"a literal reads nothing":      {&Expr{Op: ExprLit}, true},
	} {
		if got := c.e.Narrowed(peers); got != c.want {
			t.Errorf("%s: Narrowed = %v, want %v", name, got, c.want)
		}
	}
}
