// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"slices"
	"testing"
)

func requiredOf(s map[string]any) []string {
	req, _ := s["required"].([]string)
	return req
}

// A read policy may hide any declared field of an answer (and created_by, updated_by), and the document cannot know the person: the
// schema of an answer requires none of the declared fields, only the stamps no mask can hide (the system fields that are never null). A
// body that sets the record still requires what was declared required.
func TestAMaskableFieldIsNeverRequiredInAnAnswer(t *testing.T) {
	r := Resource{Name: "order", Plural: "orders", Fields: []Field{
		{Name: "number", Type: String},
		{Name: "total", Type: Int, Optional: true},
		{Name: "pin", Type: String, Secret: true},
		digestField(),
	}}
	stamps := []string{"id", "version", "created_at", "updated_at"}
	for name, s := range map[string]map[string]any{"Schema": Schema(r), "IssuedSchema": IssuedSchema(r)} {
		if got := requiredOf(s); !slices.Equal(got, stamps) {
			t.Errorf("%s requires %v, want only the stamps %v", name, got, stamps)
		}
	}
	if got := requiredOf(ReplaceSchema(r)); !slices.Equal(got, []string{"number"}) {
		t.Errorf("ReplaceSchema requires %v, want [number]", got)
	}
	if got := requiredOf(CreateSchema(r)); !slices.Equal(got, []string{"number", "pin"}) {
		t.Errorf("CreateSchema requires %v, want [number pin]", got)
	}
}

// The server fills the partition column of a create (from the parent the record names, or the one partition the actor may enter) and keeps it
// on a replace, so no body schema and no form requires it; a body may still name it, and every other required field stays required.
func TestABodyDoesNotRequireThePartitionColumn(t *testing.T) {
	r := Resource{Name: "bill", Plural: "bills", Partition: Partition{Kind: PartitionPath, Path: "firm"}, Fields: []Field{
		{Name: "total", Type: Int},
		{Name: "firm_id", Type: Ref, Target: "firm", Immutable: true},
		{Name: "owner_id", Type: Ref, Target: "person"},
	}}
	for name, s := range map[string]map[string]any{"ReplaceSchema": ReplaceSchema(r), "CreateSchema": CreateSchema(r)} {
		if got := requiredOf(s); !slices.Equal(got, []string{"total", "owner_id"}) {
			t.Errorf("%s requires %v, want [total owner_id]", name, got)
		}
		if _, ok := s["properties"].(map[string]any)["firm_id"]; !ok {
			t.Errorf("%s has no property firm_id: a body may name the partition", name)
		}
	}
	for _, d := range FieldDocs(r, map[string]string{"firm": "firms", "person": "people"}) {
		if _, required := d["required"]; required != (d["name"] != "firm_id") {
			t.Errorf("the form entry %v: required is %v", d["name"], required)
		}
	}
}

// The server fills a field with a Default, a HookSet field and a Generated field (a body that names it is refused), so a body that leaves
// them out is a good one: neither body schema requires them. A Generated field stays a readOnly property, as the system fields are, so a
// client may still send back what it read.
func TestABodyDoesNotRequireWhatTheServerFills(t *testing.T) {
	r := Resource{Name: "order", Plural: "orders", Fields: []Field{
		{Name: "number", Type: String},
		{Name: "note", Type: String, Default: ""},
		{Name: "serial", Type: String, HookSet: true},
		{Name: "sealed", Type: String, Secret: true, HookSet: true}, // a Secret the Hook gives: the create body names no Secret it must
		{Name: "total", Type: Int, Generated: true, Optional: true}, // the builder makes a Generated field Optional
	}}
	for name, s := range map[string]map[string]any{"ReplaceSchema": ReplaceSchema(r), "CreateSchema": CreateSchema(r)} {
		if got := requiredOf(s); !slices.Equal(got, []string{"number"}) {
			t.Errorf("%s requires %v, want [number]", name, got)
		}
		if p := s["properties"].(map[string]any)["total"].(map[string]any); p["readOnly"] != true {
			t.Errorf("%s: total is %v, want readOnly", name, p)
		}
	}
}
