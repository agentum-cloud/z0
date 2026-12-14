// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"reflect"
	"slices"
	"testing"
)

// shareRes has an edge (indexed by Filter), a Unique code, a Sort level, a plain status, and a tuple whose first name is `team`.
var shareRes = Resource{Name: "share", Plural: "shares", Uniques: []Unique{{Names: []string{"team", "doc_id"}}}, Fields: []Field{
	{Name: "doc_id", Type: Ref, Target: "doc", Filter: true},
	{Name: "code", Type: String, MaxLength: 20, Unique: true},
	{Name: "level", Type: Int, Sort: true},
	{Name: "status", Type: String, MaxLength: 20},
	{Name: "team", Type: String, MaxLength: 20},
}}

func TestWhatIsIndexedIsTheLeadingColumnOfAnIndexZ0Declares(t *testing.T) {
	t.Parallel()
	for field, want := range map[string]bool{
		"id": true, "doc_id": true, "code": true, "level": true, "team": true, "created_at": true, "updated_at": true,
		"status": false, "deleted_at": false, "nothing": false,
	} {
		if got := shareRes.Indexed(field); got != want {
			t.Errorf("Indexed(%q) = %v, want %v", field, got, want)
		}
	}
	// the second column of a tuple does not lead an index
	two := Resource{Name: "pair", Plural: "pairs", Uniques: []Unique{{Names: []string{"a", "b"}}}, Fields: []Field{{Name: "a", Type: String, MaxLength: 5}, {Name: "b", Type: String, MaxLength: 5}}}
	if !two.Indexed("a") || two.Indexed("b") {
		t.Fatalf("a tuple (a, b) answers a, not b: a %v, b %v", two.Indexed("a"), two.Indexed("b"))
	}
}

func TestAReadIsNarrowedByATopLevelEqOnAnIndexedColumn(t *testing.T) {
	t.Parallel()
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

// A self edge has a full index (a walk and the depth check of a write read deleted rows too, 15.B S4); an edge to another resource only
// its live one, if any.
func TestASelfEdgeHasAFullIndex(t *testing.T) {
	t.Parallel()
	folder := Resource{Name: "folder", Plural: "folders", Fields: []Field{{Name: "parent", Type: Ref, Target: "folder", Optional: true}}}
	want := Index{Name: "folders_parent_idx", Columns: []string{"parent"}}
	if ixs := folder.Table().Indexes; !slices.ContainsFunc(ixs, func(ix Index) bool { return reflect.DeepEqual(ix, want) }) {
		t.Errorf("a self edge has no full index: %+v", ixs)
	}
	for _, ix := range shareRes.Table().Indexes {
		if !ix.Live {
			t.Errorf("an edge to another resource has the full index %+v", ix)
		}
	}
}

func TestAReadExprIsNarrowedByItsTargetsIndexes(t *testing.T) {
	t.Parallel()
	folder := Resource{Name: "folder", Plural: "folders", Fields: []Field{{Name: "parent", Type: Ref, Target: "folder", Optional: true}}}
	peers := map[string]Resource{"share": shareRes, "folder": folder}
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
		"a path up walks by the id":    {&Expr{Op: ExprPath, Resource: "folder", Field: "parent"}, true},
		"a path down a self edge":      {&Expr{Op: ExprPath, Resource: "folder", Field: "parent", Down: true}, true},
		"down a live index only":       {&Expr{Op: ExprPath, Resource: "share", Field: "doc_id", Down: true}, false},
		"through an indexed key":       {&Expr{Op: ExprPath, Resource: "share", Field: "code", Key: "doc_id"}, true},
		"through an unindexed key":     {&Expr{Op: ExprPath, Resource: "share", Field: "doc_id", Key: "status"}, false},
		"a path on no resource":        {&Expr{Op: ExprPath, Resource: "gone", Field: "parent"}, false},
		"a resource that is not there": {&Expr{Op: ExprAgg, Agg: AggCount, Resource: "gone", Where: by("doc_id")}, false},
		"a literal reads nothing":      {&Expr{Op: ExprLit}, true},
	} {
		if got := c.e.Narrowed(peers); got != c.want {
			t.Errorf("%s: Narrowed = %v, want %v", name, got, c.want)
		}
	}
}
