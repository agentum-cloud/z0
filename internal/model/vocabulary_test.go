// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"slices"
	"testing"
)

func vocabularyResource() Resource {
	r := scopeFixture
	r.Fields = append(slices.Clone(r.Fields), Field{Name: "token", Type: String, Secret: true, Optional: true})
	return r
}

// TestTheVocabularyListsTheFieldsAWhereAccepts: every field the vocabulary lists builds a scope with each comparison it lists, and a name
// the model refuses (a Secret, a name that is not a field, a comparison the type has no order for) is not listed.
func TestTheVocabularyListsTheFieldsAWhereAccepts(t *testing.T) {
	r := vocabularyResource()
	sample := map[string]any{"id": someID, "created_at": "2026-01-02T03:04:05Z", "updated_at": "2026-01-02T03:04:05Z", "created_by": "a", "updated_by": "a", "created_kind": "person", "created_via": "a",
		"version": 2, "title": "x", "team": "a", "owner_id": someID, "pages": 3, "public": true}
	listed := map[string]FieldVocab{}
	for _, v := range r.Vocabulary() {
		listed[v.Name] = v
		for _, c := range v.Cmps {
			var cond Cond
			switch Cmp(c) {
			case Eq:
				cond = CondEq(v.Name, sample[v.Name])
			case In:
				cond = CondIn(v.Name, sample[v.Name])
			default:
				cond = CondCmp(v.Name, Cmp(c), sample[v.Name])
			}
			if _, err := r.Scope([]Cond{cond}); err != nil {
				t.Errorf("%s %s is listed, and a scope refuses it: %v", v.Name, c, err)
			}
		}
	}
	for _, name := range []string{"id", "created_at", "updated_at", "created_by", "updated_by", "title", "team", "owner_id", "pages", "public"} {
		if _, ok := listed[name]; !ok {
			t.Errorf("%s is a field a Where accepts, and it is not listed", name)
		}
	}
	for _, name := range []string{"token", "nope", "Title"} {
		if _, ok := listed[name]; ok {
			t.Errorf("%s is listed, and a Where refuses it", name)
		}
		if _, err := r.Scope([]Cond{CondEq(name, "x")}); err == nil {
			t.Errorf("a scope naming %s was accepted", name)
		}
	}
	// the comparisons are the type's: an order for a number and a time, none for a bool, a list for a String, an Enum, a Ref, id
	for name, want := range map[string][]string{"pages": {"eq", "gt", "gte", "lt", "lte"}, "created_at": {"eq", "gt", "gte", "lt", "lte"}, "title": {"eq", "in"},
		"public": {"eq"}, "team": {"eq", "in"}, "owner_id": {"eq", "in"}, "id": {"eq", "in"}, "created_by": {"eq", "in"}} {
		if got := listed[name].Cmps; !slices.Equal(got, want) {
			t.Errorf("%s: comparisons %v, want %v", name, got, want)
		}
	}
	// the list's query string takes the Filter fields and the three system columns the filter table has
	for name, v := range listed {
		want := slices.Contains([]string{"team", "owner_id", "pages", "id", "created_at", "updated_at"}, name)
		if v.Query != want {
			t.Errorf("%s: query %v, want %v", name, v.Query, want)
		}
	}
	if listed["team"].Kind != "string" || !slices.Equal(listed["team"].Enum, []string{"a", "b"}) {
		t.Errorf("team: %+v", listed["team"])
	}
}

// TestTheVocabularyListsVersion: a Where and a row may compare the version of a record (an approval is bound to the version its approver
// read), so the vocabulary, and so the catalogue and a table's save check, list it as an int with an order; a JSON field is listed with no
// comparison.
func TestTheVocabularyListsVersion(t *testing.T) {
	r := vocabularyResource()
	r.Fields = append(r.Fields, Field{Name: "extra", Type: JSON, Optional: true})
	listed := map[string]FieldVocab{}
	for _, v := range r.Vocabulary() {
		listed[v.Name] = v
	}
	if v := listed["version"]; v.Kind != "int" || !slices.Equal(v.Cmps, []string{"eq", "gt", "gte", "lt", "lte"}) {
		t.Errorf("version: %+v, want an int with an order", v)
	}
	if v, ok := listed["extra"]; !ok || v.Kind != "json" || len(v.Cmps) != 0 {
		t.Errorf("a JSON field: %+v, %v, want listed with no comparison", v, ok)
	}
}

// TestTheImplicationsAreWhatTheCheckDoes: a scope of a resource gives its read, but a create gives only the read of the records its holder made.
func TestTheImplicationsAreWhatTheCheckDoes(t *testing.T) {
	r := catalogueResource()
	got := map[string]ScopeImplication{}
	for _, im := range r.Implications() {
		got[im.Scope] = im
	}
	if len(got) != len(r.ScopeNames()) {
		t.Fatalf("%d implications for %d scope names", len(got), len(r.ScopeNames()))
	}
	for _, s := range r.ScopeNames() {
		im := got[s]
		wantGives := []string{"orders:read"}
		if s == "orders:read" || s == "orders:create" {
			wantGives = []string{}
		}
		if !slices.Equal(im.Gives, wantGives) || im.OwnRead != (s == "orders:create") {
			t.Errorf("%s: %+v, want gives %v, own_read %v", s, im, wantGives, s == "orders:create")
		}
	}
}

// TestTheVocabularyListsEveryComparisonThereIs: a comparison added to Cmps and not to the order of the catalogue fails here.
func TestTheVocabularyListsEveryComparisonThereIs(t *testing.T) {
	if len(cmpOrder) != len(Cmps) {
		t.Fatalf("the catalogue orders %d comparisons, Cmps has %d", len(cmpOrder), len(Cmps))
	}
	for _, c := range cmpOrder {
		if _, ok := Cmps[c]; !ok {
			t.Errorf("%s is ordered but is not in Cmps", c)
		}
	}
}
