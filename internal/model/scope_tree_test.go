// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"crypto/sha256"
	"encoding/base64"
	"strings"
	"testing"
)

var treeDoc = Resource{Name: "doc", Plural: "docs", Fields: []Field{{Name: "team", Type: String, Enum: []string{"a", "b"}}}}
var treeShare = Resource{Name: "share", Plural: "shares", Fields: []Field{
	{Name: "doc_id", Type: Ref, Target: "doc"}, {Name: "user_id", Type: Ref, Target: "user"}, {Name: "level", Type: Int},
}}

// condExists is the condition that a live record of resource, whose ref field holds the id of the record judged, satisfies every c: the count
// of them is at least 1.
func condExists(resource, ref string, cs ...Cond) Cond {
	where := cs
	if ref != "" {
		where = append([]Cond{CondExpr(ref, nil, Eq, &Expr{Op: ExprOuter, Field: "id"})}, cs...)
	}
	return CondExpr("", &Expr{Op: ExprAgg, Agg: AggCount, Resource: resource, Conds: where}, Gte, &Expr{Op: ExprLit, Type: Decimal, Value: "1"})
}

func treeApp() Resource {
	d := treeDoc
	d.Peers = map[string]Resource{"doc": treeDoc, "share": treeShare}
	return d
}

// nest is Any(All(Any(...(Eq)))) of n levels.
func nest(n int) Cond {
	c := CondEq("team", "a")
	for i := range n {
		if i%2 == 0 {
			c = CondAny(c)
		} else {
			c = CondAll(c)
		}
	}
	return c
}

// sharesOfLevel is n conditions that each count the shares of another level: n different aggregates.
func sharesOfLevel(n int) []Cond {
	cs := make([]Cond, n)
	for i := range cs {
		cs[i] = condExists("share", "doc_id", CondEq("level", i))
	}
	return cs
}

// otherLevels is n conditions that each count the shares of another level over the whole table: n reads that never name the record judged.
func otherLevels(n int) []Cond {
	cs := make([]Cond, n)
	for i := range cs {
		cs[i] = condExists("share", "", CondEq("level", 1000+i))
	}
	return cs
}

// A read counts against the 16 only when it names the record judged, or reads one that does: the others are one InitPlan a statement.
func TestOnlyAReadCorrelatedWithTheRecordCountsAgainstTheAggregates(t *testing.T) {
	t.Parallel()
	if MaxScopeAggregates != 16 {
		t.Fatalf("MaxScopeAggregates = %d, want 16", MaxScopeAggregates)
	}
	d := treeApp()
	one := &Expr{Op: ExprLit, Type: Decimal, Value: "1"}
	// a pair: a list of the doc's shares, and a count of the shares whose user is in it; the second only reads the first, and is correlated by it
	pair := func(level int) Cond {
		list := &Expr{Op: ExprValues, Field: "user_id", Resource: "share", Conds: []Cond{
			CondExpr("doc_id", nil, Eq, &Expr{Op: ExprOuter, Field: "id"}), CondEq("level", level)}}
		return CondExpr("", &Expr{Op: ExprAgg, Agg: AggCount, Resource: "share", Conds: []Cond{
			CondExpr("user_id", nil, In, list), CondEq("level", level+1000)}}, Gte, one)
	}
	pairs := func(n int) []Cond {
		cs := make([]Cond, n)
		for i := range cs {
			cs[i] = pair(i)
		}
		return cs
	}
	for name, c := range map[string]struct {
		conds []Cond
		fails string
	}{
		"16 correlated serve":                 {[]Cond{CondAny(sharesOfLevel(16)...)}, ""},
		"a 17th correlated read refuses":      {[]Cond{CondAny(sharesOfLevel(17)...)}, "aggregates"},
		"16 correlated and 17 uncorrelated":   {[]Cond{CondAny(append(sharesOfLevel(16), otherLevels(17)...)...)}, ""},
		"uncorrelated reads alone never stop": {[]Cond{CondAny(otherLevels(40)...)}, ""},
		"a read of a correlated list counts":  {[]Cond{CondAny(pairs(8)...)}, ""},
		"a ninth pair is a 17th correlated":   {[]Cond{CondAny(pairs(9)...)}, "aggregates"},
	} {
		_, err := d.Scope(c.conds)
		if c.fails == "" && err != nil || c.fails != "" && (err == nil || !strings.Contains(err.Error(), c.fails)) {
			t.Errorf("%s: %v, want %q", name, err, c.fails)
		}
	}
}

func TestScopeOfATreeIsBoundedInDepthSizeAndAggregates(t *testing.T) {
	t.Parallel()
	d := treeApp()
	many := func(n int) []Cond {
		cs := make([]Cond, n)
		for i := range cs {
			cs[i] = CondEq("team", "a")
		}
		return cs
	}
	for name, c := range map[string]struct {
		conds []Cond
		fails string // a word of the error; "" for none
	}{
		"depth at the bound":          {[]Cond{nest(MaxScopeDepth)}, ""},
		"depth over the bound":        {[]Cond{nest(MaxScopeDepth + 1)}, "deeper"},
		"a Not is a level":            {[]Cond{CondNot(CondNot(CondNot(CondNot(CondEq("team", "a")))))}, ""},
		"a Not over the bound":        {[]Cond{CondNot(CondNot(CondNot(CondNot(CondNot(CondEq("team", "a"))))))}, "deeper"},
		"a Not inside a tree is read": {[]Cond{CondAny(CondNot(CondEq("nope", 1)))}, "not a field"},
		"a Not is a node":             {[]Cond{CondAny(append(many(MaxScopeNodes-2), CondNot(CondEq("team", "a")))...)}, "more than"},
		"a flat AND is not counted":   {many(100), ""}, // as before nodes existed (a Promised behaviour)
		"nodes at the bound":          {[]Cond{CondAny(many(MaxScopeNodes - 1)...)}, ""},
		"nodes over the bound":        {[]Cond{CondAny(many(MaxScopeNodes)...)}, "more than"}, // the Any is one more
		"a flat AND beside a tree":    {append(many(100), CondAny(many(MaxScopeNodes-1)...)), ""},
		"aggregates at the bound":     {[]Cond{CondAny(sharesOfLevel(MaxScopeAggregates)...)}, ""},
		"aggregates over the bound":   {[]Cond{CondAny(sharesOfLevel(MaxScopeAggregates + 1)...)}, "aggregates"},
		"an aggregate with a where":   {[]Cond{condExists("share", "doc_id", CondEq("level", 1))}, ""},
		"unknown resource":            {[]Cond{condExists("nope", "doc_id")}, "not a resource"},
		"unknown field":               {[]Cond{condExists("share", "nope")}, "not a field of share"},
		"a field of another type":     {[]Cond{condExists("share", "level")}, "compares a"},
		"sub names a wrong field":     {[]Cond{condExists("share", "doc_id", CondEq("team", "a"))}, "not a field of share"},
		"leaf in a tree is checked":   {[]Cond{CondAny(CondEq("nope", 1))}, "not a field"},
		"an empty In at the top":      {[]Cond{CondIn("team")}, "list of 0"},
		"an empty In in a tree":       {[]Cond{CondAny(CondIn("team"), CondEq("team", "a"))}, ""}, // false there
		"an empty In in an aggregate": {[]Cond{condExists("share", "doc_id", CondIn("user_id"))}, ""},
	} {
		_, err := d.Scope(c.conds)
		if c.fails == "" && err != nil || c.fails != "" && (err == nil || !strings.Contains(err.Error(), c.fails)) {
			t.Errorf("%s: %v, want %q", name, err, c.fails)
		}
	}
}

func slicesOf(n int, c Cond) []Cond {
	cs := make([]Cond, n)
	for i := range cs {
		cs[i] = c
	}
	return cs
}

func TestScopeOfATreeKeepsItsShape(t *testing.T) {
	t.Parallel()
	fs, err := treeApp().Scope([]Cond{CondAny(CondEq("team", "a"), CondAll(), condExists("share", "doc_id", CondAny()))})
	if err != nil {
		t.Fatal(err)
	}
	if len(fs) != 1 || fs[0].Cmp != Any || len(fs[0].Sub) != 3 || fs[0].Sub[1].Cmp != All || len(fs[0].Sub[1].Sub) != 0 {
		t.Fatalf("%+v", fs)
	}
	if e := fs[0].Sub[2]; e.Cmp != Gte || e.Left == nil || e.Left.Op != ExprAgg || e.Left.Resource != "share" || len(e.Left.Where) != 2 || e.Left.Where[1].Cmp != Any {
		t.Fatalf("%+v", e)
	}
}

// aggWhere is the filter that the count of the live records of resource that hold every one of ws is at least 1.
func aggWhere(resource string, ws ...Where) Where {
	return Where{Cmp: Gte, Left: &Expr{Op: ExprAgg, Agg: AggCount, Type: Decimal, Resource: resource, Where: ws}, Value: &Expr{Op: ExprLit, Type: Decimal, Value: "1"}}
}

func leafOf(field string) Where { return Where{Field: field, Type: String, Cmp: Eq, Value: "a"} }

func TestATreeIsEvaluatedInGo(t *testing.T) {
	t.Parallel()
	yes, no := Where{Field: "team", Type: String, Cmp: Eq, Value: "a"}, Where{Field: "team", Type: String, Cmp: Eq, Value: "b"}
	rec := Record{"team": "a"}
	for name, c := range map[string]struct {
		fs   []Where
		want bool
	}{
		"any one holds":     {[]Where{{Cmp: Any, Sub: []Where{no, yes}}}, true},
		"any none holds":    {[]Where{{Cmp: Any, Sub: []Where{no, no}}}, false},
		"any of nothing":    {[]Where{{Cmp: Any}}, false},
		"all of nothing":    {[]Where{{Cmp: All}}, true},
		"all one fails":     {[]Where{{Cmp: All, Sub: []Where{yes, no}}}, false},
		"all hold":          {[]Where{{Cmp: All, Sub: []Where{yes, yes}}}, true},
		"or inside and":     {[]Where{{Cmp: Any, Sub: []Where{no, yes}}, yes}, true},
		"or inside and no":  {[]Where{{Cmp: Any, Sub: []Where{no, yes}}, no}, false},
		"and inside or":     {[]Where{{Cmp: Any, Sub: []Where{{Cmp: All, Sub: []Where{yes, no}}, yes}}}, true},
		"empty any then ok": {[]Where{{Cmp: Any}, yes}, false},
	} {
		if got, err := Matches(nil, c.fs, rec); err != nil || got != c.want {
			t.Errorf("%s: %v %v, want %v", name, got, err, c.want)
		}
	}
	// a NULL satisfies no leaf, so it satisfies an Any only through another one
	if got, _ := Matches(nil, []Where{{Cmp: Any, Sub: []Where{yes}}}, Record{}); got {
		t.Error("a NULL satisfied an Any")
	}
	if got, _ := Matches(nil, []Where{{Cmp: Any, Sub: []Where{yes, {Cmp: All}}}}, Record{}); !got {
		t.Error("a NULL satisfied the empty All of an Any: want yes")
	}
	// an aggregate with no transaction is an error, never an answer
	if _, err := Matches(nil, []Where{aggWhere("share", leafOf("team"))}, Record{"id": someID}); err == nil {
		t.Error("an aggregate without a transaction answered")
	}
}

// A Not is Kleene's NOT in Go (Lean Cond3 neg_sound): TRUE and FALSE swap and a NULL stays NULL, so a Not of a comparison with a NULL
// field keeps no record, and a Not of a constant folds.
func TestANotIsKleeneInGo(t *testing.T) {
	t.Parallel()
	yes, no := Where{Field: "team", Type: String, Cmp: Eq, Value: "a"}, Where{Field: "team", Type: String, Cmp: Eq, Value: "b"}
	not := func(w Where) Where { return Where{Cmp: Not, Sub: []Where{w}} }
	for name, c := range map[string]struct {
		w    Where
		rec  Record
		want Tri
	}{
		"not true":                            {not(yes), Record{"team": "a"}, TriFalse},
		"not false":                           {not(no), Record{"team": "a"}, TriTrue},
		"not null":                            {not(yes), Record{}, TriUnknown},
		"not not null":                        {not(not(yes)), Record{}, TriUnknown},
		"not of a null any":                   {not(Where{Cmp: Any, Sub: []Where{yes, no}}), Record{}, TriUnknown},
		"not of an empty any":                 {not(Where{Cmp: Any}), Record{}, TriTrue},
		"not of an empty all":                 {not(Where{Cmp: All}), Record{}, TriFalse},
		"an Unless keeps a false Not":         {Where{Cmp: Unless, Sub: []Where{{Cmp: All}, not(yes)}}, Record{"team": "a"}, TriTrue},
		"an Unless denies a true Not":         {Where{Cmp: Unless, Sub: []Where{{Cmp: All}, not(yes)}}, Record{"team": "b"}, TriFalse},
		"an Unless denies a NULL under a Not": {Where{Cmp: Unless, Sub: []Where{{Cmp: All}, not(yes)}}, Record{}, TriFalse},
	} {
		if got, err := Eval(nil, c.w, c.rec); err != nil || got != c.want {
			t.Errorf("%s: %v %v, want %v", name, got, err, c.want)
		}
	}
	if _, err := Eval(nil, Where{Cmp: Not}, Record{}); err == nil {
		t.Error("a Not of nothing was judged")
	}
	for name, c := range map[string]struct {
		c    Cond
		want Tri
	}{
		"true":  {CondNot(CondAny()), TriTrue},
		"false": {CondNot(CondAll()), TriFalse},
		"null":  {CondNot(CondTri(TriUnknown)), TriUnknown},
	} {
		if got, ok := ConstOf(c.c); !ok || got != c.want {
			t.Errorf("CondNot of a constant, %s: %v %v, want the constant %v", name, got, ok, c.want)
		}
	}
	fs, err := treeApp().Scope([]Cond{CondNot(CondEq("team", "a"))})
	if err != nil || len(fs) != 1 || fs[0].Cmp != Not || len(fs[0].Sub) != 1 || fs[0].Sub[0].Cmp != Eq {
		t.Errorf("the scope of a Not: %+v (%v)", fs, err)
	}
}

func TestADigestSeesTheTree(t *testing.T) {
	t.Parallel()
	leaf := Where{Field: "team", Type: String, Cmp: Eq, Value: "a"}
	sum := sha256.Sum256([]byte(`[{"field":"team","type":"string","op":"eq","value":"a"}]`)) // what a leaf made before nodes existed
	if got, want := mustDigest([]Where{leaf}), base64.RawURLEncoding.EncodeToString(sum[:12]); got != want {
		t.Errorf("the digest of a leaf moved: %s, was %s (a cursor in flight would break)", got, want)
	}
	seen := map[string]string{}
	for name, fs := range map[string][]Where{
		"leaf":        {leaf},
		"any":         {{Cmp: Any, Sub: []Where{leaf}}},
		"all":         {{Cmp: All, Sub: []Where{leaf}}},
		"not":         {{Cmp: Not, Sub: []Where{leaf}}},
		"any of none": {{Cmp: Any}},
		"all of none": {{Cmp: All}},
		"count":       {aggWhere("share", leaf)},
		"count of x":  {aggWhere("other", leaf)},
		"count none":  {aggWhere("share")},
	} {
		d := mustDigest(fs)
		if other, dup := seen[d]; dup {
			t.Errorf("%s and %s have the digest %s", name, other, d)
		}
		seen[d] = name
	}
}

// An empty In holds for no record, not even for a NULL: the Go evaluator says what SQL's "IN ()" would (the Store refuses to list it).
func TestAnEmptyInHoldsForNoRecord(t *testing.T) {
	t.Parallel()
	empty := Where{Field: "team", Type: String, Cmp: In, Value: []any{}}
	for _, rec := range []Record{{"team": "a"}, {}} {
		if got, _ := Matches(nil, []Where{empty}, rec); got {
			t.Errorf("an empty In held for %v", rec)
		}
		if got, _ := Matches(nil, []Where{{Cmp: Any, Sub: []Where{empty}}}, rec); got {
			t.Errorf("an Any of an empty In held for %v", rec)
		}
	}
}
