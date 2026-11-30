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

func TestScopeOfATreeIsBoundedInDepthSizeAndExists(t *testing.T) {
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
		"depth at the bound":        {[]Cond{nest(MaxScopeDepth)}, ""},
		"depth over the bound":      {[]Cond{nest(MaxScopeDepth + 1)}, "deeper"},
		"a flat AND is not counted": {many(100), ""}, // as before nodes existed (a Promised behaviour)
		"nodes at the bound":        {[]Cond{CondAny(many(MaxScopeNodes - 1)...)}, ""},
		"nodes over the bound":      {[]Cond{CondAny(many(MaxScopeNodes)...)}, "more than"}, // the Any is one more
		"a flat AND beside a tree":  {append(many(100), CondAny(many(MaxScopeNodes-1)...)), ""},
		"exists at the bound":       {[]Cond{CondAny(slicesOf(MaxScopeExists, CondExists("share", "doc_id"))...)}, ""},
		"exists over the bound":     {[]Cond{CondAny(slicesOf(MaxScopeExists+1, CondExists("share", "doc_id"))...)}, "Exists"},
		"exists in an exists":       {[]Cond{CondExists("share", "doc_id", CondEq("level", 1))}, ""},
		"unknown resource":          {[]Cond{CondExists("nope", "doc_id")}, "not a resource"},
		"unknown field":             {[]Cond{CondExists("share", "nope")}, "not a Ref"},
		"not a ref":                 {[]Cond{CondExists("share", "level")}, "not a Ref"},
		"ref to another":            {[]Cond{CondExists("share", "user_id")}, "not a Ref to doc"},
		"sub names a wrong field":   {[]Cond{CondExists("share", "doc_id", CondEq("team", "a"))}, "not a field of share"},
		"leaf in a tree is checked": {[]Cond{CondAny(CondEq("nope", 1))}, "not a field"},
		"an empty In at the top":    {[]Cond{CondIn("team")}, "list of 0"},
		"an empty In in a tree":     {[]Cond{CondAny(CondIn("team"), CondEq("team", "a"))}, ""}, // false there
		"an empty In in an exists":  {[]Cond{CondExists("share", "doc_id", CondIn("user_id"))}, ""},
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
	fs, err := treeApp().Scope([]Cond{CondAny(CondEq("team", "a"), CondAll(), CondExists("share", "doc_id", CondAny()))})
	if err != nil {
		t.Fatal(err)
	}
	if len(fs) != 1 || fs[0].Cmp != Any || len(fs[0].Sub) != 3 || fs[0].Sub[1].Cmp != All || len(fs[0].Sub[1].Sub) != 0 {
		t.Fatalf("%+v", fs)
	}
	if e := fs[0].Sub[2]; e.Cmp != Exists || e.Resource != "share" || e.Field != "doc_id" || e.Type != Ref || len(e.Sub) != 1 || e.Sub[0].Cmp != Any {
		t.Fatalf("%+v", e)
	}
}

func TestATreeIsEvaluatedInGo(t *testing.T) {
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
	// an Exists with no transaction is an error, never an answer
	if _, err := Matches(nil, []Where{{Cmp: Exists, Resource: "share", Field: "doc_id"}}, Record{"id": someID}); err == nil {
		t.Error("an Exists without a transaction answered")
	}
}

func TestADigestSeesTheTree(t *testing.T) {
	leaf := Where{Field: "team", Type: String, Cmp: Eq, Value: "a"}
	sum := sha256.Sum256([]byte(`[{"field":"team","type":"string","op":"eq","value":"a"}]`)) // what a leaf made before nodes existed
	if got, want := FilterDigest([]Where{leaf}), base64.RawURLEncoding.EncodeToString(sum[:12]); got != want {
		t.Errorf("the digest of a leaf moved: %s, was %s (a cursor in flight would break)", got, want)
	}
	seen := map[string]string{}
	for name, fs := range map[string][]Where{
		"leaf":        {leaf},
		"any":         {{Cmp: Any, Sub: []Where{leaf}}},
		"all":         {{Cmp: All, Sub: []Where{leaf}}},
		"any of none": {{Cmp: Any}},
		"all of none": {{Cmp: All}},
		"exists":      {{Cmp: Exists, Resource: "share", Field: "doc_id", Type: Ref, Sub: []Where{leaf}}},
		"exists of x": {{Cmp: Exists, Resource: "other", Field: "doc_id", Type: Ref, Sub: []Where{leaf}}},
		"exists none": {{Cmp: Exists, Resource: "share", Field: "doc_id", Type: Ref}},
	} {
		d := FilterDigest(fs)
		if other, dup := seen[d]; dup {
			t.Errorf("%s and %s have the digest %s", name, other, d)
		}
		seen[d] = name
	}
}

// An empty In holds for no record, not even for a NULL: the Go evaluator says what SQL's "IN ()" would (both Stores refuse to list it).
func TestAnEmptyInHoldsForNoRecord(t *testing.T) {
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
