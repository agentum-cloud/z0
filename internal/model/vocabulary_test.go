// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"reflect"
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
	t.Parallel()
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

// TestAPrivateVocabularyHasNoQuery: a Private resource has no list, so the catalogue's vocabulary page marks none of its fields `query`, a
// Filter field and the system columns included; it still lists them with their comparisons, for its rows.
func TestAPrivateVocabularyHasNoQuery(t *testing.T) {
	t.Parallel()
	r := Link([]Resource{{Name: "doc_key", Plural: "doc_keys", Private: true, Fields: []Field{{Name: "label", Type: String, Filter: true}}}})[0]
	for _, v := range r.Vocabulary() {
		if v.Query {
			t.Errorf("%s of a Private resource is marked query", v.Name)
		}
	}
	if !slices.ContainsFunc(r.Vocabulary(), func(v FieldVocab) bool { return v.Name == "label" && len(v.Cmps) > 0 }) {
		t.Error("the Filter field of a Private resource is not in its vocabulary")
	}
	r.Private = false // the control: the same resource, routed, offers its query
	if !slices.ContainsFunc(r.buildVocabulary(), func(v FieldVocab) bool { return v.Name == "label" && v.Query }) {
		t.Error("the control: a routed resource's Filter field is not marked query")
	}
}

// TestTheVocabularyListsVersion: a Where and a row may compare the version of a record (an approval is bound to the version its approver
// read), so the vocabulary, and so the catalogue and a table's save check, list it as an int with an order; a JSON field is listed with no
// comparison.
func TestTheVocabularyListsVersion(t *testing.T) {
	t.Parallel()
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

// TestTheVocabularyListsEveryComparisonThereIs: a comparison added to Cmps and not to the order of the catalogue fails here.
func TestTheVocabularyListsEveryComparisonThereIs(t *testing.T) {
	t.Parallel()
	if len(cmpOrder) != len(Cmps) {
		t.Fatalf("the catalogue orders %d comparisons, Cmps has %d", len(cmpOrder), len(Cmps))
	}
	for _, c := range cmpOrder {
		if _, ok := Cmps[c]; !ok {
			t.Errorf("%s is ordered but is not in Cmps", c)
		}
	}
}

// TestTheLinkedVocabularyIsBuiltOnceAndIsTheCallersOwn: Link builds the vocabulary of each resource (it and its peers answer from it, and the
// answer is the rebuilt one); what a caller changes in an answer never reaches the next one; a resource whose Fields changed after Link is
// built again, never answered from a list of the old fields.
func TestTheLinkedVocabularyIsBuiltOnceAndIsTheCallersOwn(t *testing.T) {
	t.Parallel()
	r := Resource{Name: "doc", Plural: "docs", Fields: []Field{
		{Name: "status", Type: String, Enum: []string{"new", "paid"}, Filter: true},
		{Name: "price", Type: Int, Optional: true},
		{Name: "token", Type: String, Secret: true, Optional: true},
	}}
	if _, ok := r.cached(); ok {
		t.Fatal("a resource Link has not seen has a cached vocabulary")
	}
	linked := Link([]Resource{r})[0]
	cached, ok := linked.cached()
	if !ok || !slices.EqualFunc(cached, r.buildVocabulary(), func(a, b FieldVocab) bool {
		return a.Name == b.Name && a.Kind == b.Kind && slices.Equal(a.Cmps, b.Cmps) && slices.Equal(a.Enum, b.Enum) && a.Query == b.Query
	}) {
		t.Fatalf("Link did not cache the vocabulary of the resource: %v", cached)
	}
	if _, ok := linked.Peers["doc"].cached(); !ok {
		t.Error("the peer copy of a linked resource has no cache")
	}
	want := r.buildVocabulary()
	got := linked.Vocabulary()
	for i := range got { // a caller scribbles on everything it was given
		got[i].Name, got[i].Kind, got[i].Query = "x", "x", !got[i].Query
		for j := range got[i].Cmps {
			got[i].Cmps[j] = "x"
		}
		for j := range got[i].Enum {
			got[i].Enum[j] = "x"
		}
	}
	if again := linked.Vocabulary(); !reflect.DeepEqual(again, want) {
		t.Errorf("a caller changed the vocabulary of the resource:\n%v\nwant\n%v", again, want)
	}
	linked.Fields = append(slices.Clone(linked.Fields), Field{Name: "note", Type: String, Optional: true})
	if !slices.ContainsFunc(linked.Vocabulary(), func(v FieldVocab) bool { return v.Name == "note" }) {
		t.Error("a field added after Link is not in the vocabulary: the cache is stale")
	}
}

// The routes of a file have names that no row names: the rules are asked about them as what they do with the record.
func TestTheRoutesOfAFileAreAskedAboutAsWhatTheyDo(t *testing.T) {
	t.Parallel()
	r := Link([]Resource{{Name: "bill", Plural: "bills", Fields: []Field{{Name: "scan", Type: File, Optional: true}}}})[0]
	want := map[string][]string{"upload_scan": {"create", "update"}, "download_scan": {"get"}, "open_scan": {"get"}}
	if got := r.FileOps(); !reflect.DeepEqual(got, want) {
		t.Errorf("%v, want %v", got, want)
	}
	for name := range want {
		if slices.Contains(r.ActionVocab(), name) || !slices.Contains(r.EvaluateVocab(), name) {
			t.Errorf("%s: a row names it (%v), or a trial does not", name, r.ActionVocab())
		}
	}
}
