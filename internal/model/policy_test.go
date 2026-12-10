// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

var scopeFixture = Resource{Name: "doc", Plural: "docs", Fields: []Field{
	{Name: "title", Type: String},
	{Name: "team", Type: String, Enum: []string{"a", "b"}, Filter: true},
	{Name: "owner_id", Type: Ref, Target: "user", Filter: true},
	{Name: "pages", Type: Int, Filter: true},
	{Name: "public", Type: Bool},
}}

// CanHold reads the shape of a bound condition: a NULL never holds, an All needs every part, an Any one, an Unless its allow side.
func TestCanHold(t *testing.T) {
	atom, null, no := CondEq("title", "x"), CondTri(TriUnknown), CondTri(TriFalse)
	for name, c := range map[string]struct {
		cond Cond
		want bool
	}{
		"an atom":               {atom, true},
		"NULL":                  {null, false},
		"FALSE":                 {no, false},
		"TRUE":                  {CondTri(TriTrue), true},
		"an all with a NULL":    {CondAll(atom, null), false},
		"an all of atoms":       {CondAll(atom, atom), true},
		"an any with one atom":  {CondAny(null, atom), true},
		"an any of NULLs":       {CondAny(null, no), false},
		"an unless, allow side": {CondUnless(null, atom), false},
		"an unless that holds":  {CondUnless(atom, null), true},
		"nested":                {CondAll(CondAny(null, atom), CondAll(atom, null)), false},
	} {
		if got := CanHold(c.cond); got != c.want {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
}

const someID = "3F2B8C1E-5D4A-4E9B-8A7C-1D2E3F4A5B6C"

func TestScopeGivesFiltersOfTheFieldTypes(t *testing.T) {
	fs, err := scopeFixture.Scope([]Cond{
		CondEq("team", "a"), CondIn("owner_id", someID, "3f2b8c1e-5d4a-4e9b-8a7c-1d2e3f4a5b6d"),
		CondEq("pages", 3), CondEq("public", true), CondEq("created_at", time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)),
		CondEq("id", someID), CondIn("title", "x", "y"), // a list of plain strings, as an Any of Eq
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []Where{
		{Field: "team", Type: String, Cmp: Eq, Value: "a"},
		{Field: "owner_id", Type: Ref, Cmp: In, Value: []any{"3f2b8c1e-5d4a-4e9b-8a7c-1d2e3f4a5b6c", "3f2b8c1e-5d4a-4e9b-8a7c-1d2e3f4a5b6d"}},
		{Field: "pages", Type: Int, Cmp: Eq, Value: json.Number("3")},
		{Field: "public", Type: Bool, Cmp: Eq, Value: true},
		{Field: "created_at", Type: Time, Cmp: Eq, Value: "2026-01-02T03:04:05Z"},
		{Field: "id", Type: Ref, Cmp: Eq, Value: "3f2b8c1e-5d4a-4e9b-8a7c-1d2e3f4a5b6c"},
		{Field: "title", Type: String, Cmp: In, Value: []any{"x", "y"}},
	}
	if len(fs) != len(want) {
		t.Fatalf("%d filters, want %d: %v", len(fs), len(want), fs)
	}
	for i := range want {
		if !sameFilter(fs[i], want[i]) {
			t.Errorf("filter %d: %v, want %v", i, fs[i], want[i])
		}
	}
	if none, err := scopeFixture.Scope(nil); err != nil || none != nil {
		t.Errorf("no conds: %v %v", none, err)
	}
}

func sameFilter(a, b Where) bool {
	return a.Field == b.Field && a.Type == b.Type && a.Cmp == b.Cmp && strings.EqualFold(toText(a.Value), toText(b.Value))
}

func toText(v any) string { b, _ := json.Marshal(v); return string(b) }

func TestScopeRefusesWhatDoesNotFit(t *testing.T) {
	long := make([]any, MaxIn+1)
	for i := range long {
		long[i] = "a"
	}
	for name, c := range map[string]Cond{
		"unknown field":                CondEq("nope", "a"),
		"int for a string":             CondEq("title", 3),
		"string for an int":            CondEq("pages", "3"),
		"string for a bool":            CondEq("public", "true"),
		"bool for a string":            CondEq("title", true),
		"a time for a string":          CondEq("title", time.Now()),
		"not a ref":                    CondEq("owner_id", "x"),
		"a float for a string":         CondEq("team", 1.5),
		"in on an int":                 CondIn("pages", 1),
		"in with no value":             CondIn("team"),
		"in over the cap":              CondIn("team", long...),
		"in with a bad value":          CondIn("owner_id", someID, "x"),
		"a cond nobody made":           {},
		"a float":                      CondEq("pages", 1.5),
		"a range on a text":            CondCmp("title", Lt, "x"),
		"a range on a ref":             CondCmp("owner_id", Gt, someID),
		"a range on an enum":           CondCmp("team", Gte, "a"),
		"a range with the wrong value": CondCmp("pages", Lte, "3"),
	} {
		if _, err := scopeFixture.Scope([]Cond{c}); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	if _, err := scopeFixture.Scope([]Cond{CondIn("team", long[:MaxIn]...)}); err != nil {
		t.Errorf("200 values: %v", err)
	}
}

func TestMatches(t *testing.T) {
	fs, err := scopeFixture.Scope([]Cond{CondIn("team", "a", "b"), CondEq("pages", 3)})
	if err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		rec  Record
		want bool
	}{
		"both":          {Record{"team": "b", "pages": json.Number("3")}, true},
		"one fails":     {Record{"team": "b", "pages": json.Number("4")}, false},
		"other fails":   {Record{"team": "c", "pages": json.Number("3")}, false},
		"a null":        {Record{"team": "a"}, false},
		"no conditions": {Record{}, false},
	} {
		if got, _ := Matches(nil, fs, c.rec); got != c.want {
			t.Errorf("%s: %v", name, got)
		}
	}
	if got, _ := Matches(nil, nil, Record{}); !got {
		t.Error("no filter is every record")
	}
}

func TestADecisionIsADenialUntilAllowed(t *testing.T) {
	allowed := func(d Decision) bool { ok, _ := ScopeOf(d); return ok }
	if allowed(Decision{}) || allowed(Deny()) || !allowed(Allow()) {
		t.Error("the zero Decision and Deny deny, Allow allows")
	}
}

func TestLinkGivesEachResourceItsPeers(t *testing.T) {
	rule := func(context.Context, Reader, Request) (Decision, error) { return Allow(), nil }
	rs := Link([]Resource{{Name: "a", Plural: "as"}, {Name: "b", Plural: "bs", Policy: rule}})
	for _, r := range rs {
		if len(r.Peers) != 2 || r.Peers["b"].Policy == nil || r.Peers["a"].Peers != nil {
			t.Errorf("%s: %d", r.Name, len(r.Peers))
		}
	}
}

// A range works on a type with an order, and created_by and updated_by are fields of a scope: Matches tests them as the
// Stores do.
func TestRangeAndOwnerScopes(t *testing.T) {
	fs, err := scopeFixture.Scope([]Cond{CondCmp("pages", Lte, 3), CondCmp("pages", Gt, 1), CondEq("created_by", "alice"), CondEq("updated_by", "bob"), CondCmp("created_at", Gte, time.Unix(0, 0))})
	if err != nil {
		t.Fatal(err)
	}
	rec := func(pages, by string) Record {
		return Record{"pages": json.Number(pages), "created_by": by, "updated_by": "bob", "created_at": "2026-01-01T00:00:00Z"}
	}
	for name, c := range map[string]struct {
		rec  Record
		want bool
	}{
		"inside":        {rec("3", "alice"), true},
		"at the bottom": {rec("1", "alice"), false},
		"above":         {rec("4", "alice"), false},
		"another owner": {rec("2", "carol"), false},
	} {
		if got, _ := Matches(nil, fs, c.rec); got != c.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}

// A rule can put what it is given, the values of Old and New, into a scope: each ordered type holds its own value (<=, >=)
// and refuses a smaller or a greater one.
func TestAScopeTakesTheValuesOfARecord(t *testing.T) {
	r := Resource{Name: "acct", Plural: "accts", Fields: []Field{
		{Name: "n", Type: Int}, {Name: "d", Type: Decimal, Scale: 2, Precision: 10}, {Name: "at", Type: Time}, {Name: "day", Type: Date},
	}}
	rec := Record{"n": json.Number("7"), "d": "12.50", "at": "2026-11-28T14:24:27.821966Z", "day": "2026-11-28"}
	for _, f := range []string{"n", "d", "at", "day"} {
		for op, want := range map[Cmp]bool{Lte: true, Gte: true, Lt: false, Gt: false, Eq: true} {
			fs, err := r.Scope([]Cond{CondCmp(f, op, rec[f])})
			if err != nil {
				t.Errorf("%s %s: %v", f, op, err)
				continue
			}
			if got, _ := Matches(nil, fs, rec); got != want {
				t.Errorf("%s %s its own value: %v, want %v", f, op, got, want)
			}
		}
	}
	if _, err := r.Scope([]Cond{CondEq("n", json.Number("1.5"))}); err == nil {
		t.Error("a json.Number that is not whole is a scope")
	}
	if _, err := r.Scope([]Cond{CondEq("day", json.Number("7"))}); err == nil {
		t.Error("a json.Number for a Date is a scope")
	}
}

// In takes created_by and updated_by (a String stamped from the actor): one to MaxLimit values of a string, "" allowed; a
// record with no actor (NULL) is outside, "" included; the query string has no created_by_in.
func TestInOwnerScope(t *testing.T) {
	fs, err := scopeFixture.Scope([]Cond{CondIn("created_by", "alice", "bob"), CondIn("updated_by", "")})
	if err != nil {
		t.Fatal(err)
	}
	if len(fs) != 2 || fs[0].Cmp != In || len(fs[0].Value.([]any)) != 2 {
		t.Fatalf("filters %v", fs)
	}
	rec := func(by, upd any) Record { return Record{"created_by": by, "updated_by": upd} }
	for name, c := range map[string]struct {
		rec  Record
		want bool
	}{
		"listed, updated by the empty string": {rec("bob", ""), true},
		"not listed":                          {rec("carol", ""), false},
		"no creator":                          {rec(nil, ""), false},
		"no updater":                          {rec("bob", nil), false},
	} {
		if got, _ := Matches(nil, fs, c.rec); got != c.want {
			t.Errorf("%s: %v", name, got)
		}
	}
	for name, c := range map[string]Cond{
		"an int":       CondIn("created_by", 1),
		"no value":     CondIn("updated_by"),
		"over the cap": CondIn("created_by", make([]any, MaxIn+1)...),
		"deleted_by":   CondIn("deleted_by", "x"),
	} {
		if _, err := scopeFixture.Scope([]Cond{c}); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	for _, p := range FilterParams(scopeFixture) {
		if p.Field == "created_by" || p.Field == "updated_by" {
			t.Errorf("the query string takes %s", p.Name)
		}
	}
}
