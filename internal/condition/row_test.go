// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package condition

import (
	"slices"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

// The writers of a record and a field of the record a where tests are read in the where of an aggregate, by a set comparison, and nowhere
// else: a record's own writers, $old.writers and a $row outside an aggregate are refused, never read as NULL (18.21 L3).
func TestRowFieldsAreReadInAnAggregateWhereOnly(t *testing.T) {
	t.Parallel()
	text := model.Types[model.String].Name
	fields := []Field{{Name: model.WritersName, Kind: "[]" + text}, {Name: "proposed_via", Kind: text}, {Name: "n", Kind: model.Types[model.Int].Name}}
	decl := map[string][]Field{Subject: fields, "old": fields, ResourceSlot("approval"): fields}
	agg := func(where string) string {
		return `[{"name":"x","value":{"count":{"resource":"approval","where":` + where + `}}}]`
	}
	for name, tc := range map[string]struct {
		doc, inputs string
		ok          bool
	}{
		"writers in an aggregate":         {`{"field":"$input.x","eq":1}`, agg(`{"field":"writers","intersects":{"set":["a"]}}`), true},
		"a member of the row":             {`{"field":"$input.x","eq":1}`, agg(`{"field":"created_via","intersects":{"set":[{"ref":"$row.created_by"},{"ref":"$row.writers"}]}}`), true},
		"a stamp chain":                   {`{"field":"$input.x","eq":1}`, agg(`{"field":"created_via","subset":{"set":["a"]}}`), true},
		"writers of the record judged":    {`{"field":"writers","intersects":{"set":["a"]}}`, "", false},
		"writers of $old":                 {`{"field":"$old.writers","intersects":{"set":["a"]}}`, "", false},
		"writers with has":                {`{"field":"$input.x","eq":1}`, agg(`{"field":"writers","has":"a"}`), false},
		"a $row outside an aggregate":     {`{"field":"proposed_via","intersects":{"set":[{"ref":"$row.proposed_via"}]}}`, "", false},
		"a number as a member of the row": {`{"field":"$input.x","eq":1}`, agg(`{"field":"created_via","intersects":{"set":[{"ref":"$row.n"}]}}`), false},
		"a field the resource has not":    {`{"field":"$input.x","eq":1}`, agg(`{"field":"created_via","intersects":{"set":[{"ref":"$row.nope"}]}}`), false},
		"a text in the writers":           {`{"field":"$input.x","eq":1}`, agg(`{"field":"proposed_via","in":{"set":[{"ref":"$row.writers"}]}}`), true},
	} {
		in, err := ParseInputs([]byte(cmpOr(tc.inputs, "[]")))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		n, err := ParseNode([]byte(tc.doc))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if err := n.Check(decl, in...); (err == nil) != tc.ok {
			t.Errorf("%s: Check %v, want ok %v", name, err, tc.ok)
		}
	}
}

func cmpOr(s, or string) string {
	if s == "" {
		return or
	}
	return s
}

// The vocabulary lists the writers of a resource that keeps them as a set with no comparison: no filter and no sort takes it.
func TestWritersAreAVocabularySetOfAResourceThatKeepsThem(t *testing.T) {
	t.Parallel()
	rs := model.Link([]model.Resource{{Name: "approval", Plural: "approvals", Writers: true}, {Name: "plain", Plural: "plains"}})
	has := func(r model.Resource) (model.FieldVocab, bool) {
		i := slices.IndexFunc(r.Vocabulary(), func(v model.FieldVocab) bool { return v.Name == model.WritersName })
		if i < 0 {
			return model.FieldVocab{}, false
		}
		return r.Vocabulary()[i], true
	}
	if v, ok := has(rs[0]); !ok || v.Kind != "[]"+model.Types[model.String].Name || len(v.Cmps) != 0 || v.Query {
		t.Errorf("approval: %+v, %v", v, ok)
	}
	if _, ok := has(rs[1]); ok {
		t.Error("a resource that keeps no writers lists them")
	}
	if len(FieldsOf(rs[0])) == len(FieldsOf(rs[1])) {
		t.Error("the condition fields of the approval do not hold the writers")
	}
}
