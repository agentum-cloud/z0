// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package condition

import (
	"reflect"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

// The fields of a resource as a condition reads them: the system columns, the declared fields and the edges, and last a Secret marked as one. A
// check against them takes an edge and refuses the Secret as a Secret, not as an unknown field.
func TestTheFieldsOfAResourceAreWhatAConditionReads(t *testing.T) {
	t.Parallel()
	shelf := model.Resource{Name: "shelf", Fields: []model.Field{
		{Name: "state", Type: model.String, Enum: []string{"open", "full"}}, {Name: "price", Type: model.Decimal, Precision: 10, Scale: 2},
		{Name: "pin", Type: model.String, Secret: true}, {Name: "extra", Type: model.JSON, Optional: true}, {Name: "owner_id", Type: model.Ref, Target: "customer"},
	}}
	got := FieldsOf(shelf)
	want := []Field{
		{Name: "id", Kind: "ref"}, {Name: "version", Kind: "int"}, {Name: "created_at", Kind: "time"}, {Name: "updated_at", Kind: "time"},
		{Name: "created_by", Kind: "string"}, {Name: "updated_by", Kind: "string"},
		{Name: "created_kind", Kind: "string"}, {Name: "created_via", Kind: "string"},
		{Name: "state", Kind: "string", Enum: true, Values: []string{"open", "full"}}, {Name: "price", Kind: "decimal", Scale: 2}, {Name: "extra", Kind: "json"},
		{Name: "owner_id", Kind: "ref", Target: "customer"}, {Name: "pin", Kind: "string", Secret: true},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v\nwant %+v", got, want)
	}
	check := func(doc string) error {
		n, err := ParseNode([]byte(doc))
		if err != nil {
			t.Fatal(err)
		}
		return n.Check(map[string][]Field{Subject: got})
	}
	if err := check(`{"field":"owner_id","eq":"0b7b2c3a-0000-4000-8000-000000000001"}`); err != nil {
		t.Errorf("an edge: %v", err)
	}
	wantFault(t, check(`{"field":"pin","eq":"1"}`), "/field secret_field")
}
