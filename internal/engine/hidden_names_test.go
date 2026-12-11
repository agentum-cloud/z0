// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"slices"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

// The hidden names of an audit row are the fields whose mask condition fails on THIS record, sorted, whether the record holds them or not;
// no mask is no name.
func TestHiddenNamesAreTheFieldsTheMaskHidesOnTheRecord(t *testing.T) {
	str := func(n string) model.Field {
		return model.Field{Name: n, Type: model.String, MaxLength: 50, Optional: true}
	}
	rs := model.Link([]model.Resource{{Name: "note", Plural: "notes", Fields: []model.Field{str("owner"), str("body"), str("memo"), str("tail")}}})
	r := rs[0]
	shown := map[string]model.Cond{
		"memo": model.CondEq("owner", "alice"), // alice's record: shown
		"body": model.CondEq("owner", "bob"),   // hidden
		"tail": model.CondEq("owner", "bob"),   // the same filters as body: judged once, hidden as well
	}
	got, err := hiddenNames(nil, r, model.Record{"owner": "alice", "body": "x"}, shown)
	if err != nil || !slices.Equal(got, []string{"body", "tail"}) {
		t.Errorf("hidden %v, %v; want body and tail", got, err)
	}
	if got, err := hiddenNames(nil, r, model.Record{"owner": "bob"}, shown); err != nil || !slices.Equal(got, []string{"memo"}) {
		t.Errorf("on bob's record hidden %v, %v; want memo (a field the record does not hold too)", got, err)
	}
	if got, err := hiddenNames(nil, r, model.Record{"owner": "bob"}, nil); err != nil || got != nil {
		t.Errorf("with no mask hidden %v, %v; want none", got, err)
	}
}
