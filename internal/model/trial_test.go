// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"errors"
	"reflect"
	"slices"
	"testing"
)

// The row of a read-only operation says each answer that every one has, before its own.
func TestTheRowOfAReadOnlyOperationSaysWhatItAnswers(t *testing.T) {
	t.Parallel()
	r := Resource{Name: "rule", Plural: "rules", Reads: []ReadOp{{Name: "weigh", Outcomes: []Outcome{{Status: 409, Text: "its own", Code: "own"}}}}}
	rows := Catalogue(r)
	i := slices.IndexFunc(rows, func(o Operation) bool { return o.Name == "weigh" })
	if i < 0 {
		t.Fatalf("no row of weigh: %v", rows)
	}
	want := map[string]int{CodeInvalidBody: 400, CodeNotFound: 404, CodeUndetermined: 422, "own": 409}
	for _, o := range rows[i].Outcomes {
		if status, known := want[o.Code]; known && o.Status == status {
			delete(want, o.Code)
		}
	}
	if len(want) > 0 {
		t.Errorf("the outcomes %v lack %v", rows[i].Outcomes, want)
	}
}

// Near is said by names and places, and by the version where there is one.
func TestNearIsSaidByNamesAndPlaces(t *testing.T) {
	t.Parallel()
	n := &Near{Row: "small", Failed: []Failed{{Pointer: "/rows/0/when"}}}
	if got, want := n.Members(), map[string]any{"row": "small", "failed": []string{"/rows/0/when"}}; !reflect.DeepEqual(got, want) {
		t.Errorf("of a table that is not saved: %v, want %v", got, want)
	}
	n.Version, n.RowTitle = "v1", "Small bills"
	if got, want := n.Members(), map[string]any{"row": "small", "failed": []string{"/rows/0/when"}, "version_id": "v1", "row_title": "Small bills"}; !reflect.DeepEqual(got, want) {
		t.Errorf("of a version: %v, want %v", got, want)
	}
}

// The schema of a field is that of its type with what the field declares.
func TestTheSchemaOfAFieldHasItsType(t *testing.T) {
	t.Parallel()
	if got := JSONSchema(Field{Name: "x", Type: String, MinLength: 2}, false); got["type"] != "string" || got["minLength"] != 2 {
		t.Errorf("the schema of a text of two letters: %v", got)
	}
}

// A condition that core does not ask is no fault of the store, and every other error is one.
func TestAConditionThatIsNotAskedIsNoFaultOfTheStore(t *testing.T) {
	t.Parallel()
	r := Resource{Name: "bill", Plural: "bills", Fields: []Field{{Name: "amount", Type: Int}}}
	_, err := HoldsOn(r, nil, Record{"amount": int64(1)})(CondEq("amount", "many"))
	if err == nil || StoreFault(err) != nil {
		t.Errorf("a value that is none of its field: %v, a fault of the store: %v", err, StoreFault(err))
	}
	if gone := errors.New("the connection is gone"); !errors.Is(StoreFault(gone), gone) {
		t.Error("an error of the store is not told")
	}
}
