// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"fmt"
	"strings"
	"testing"
)

func TestResourceValidate(t *testing.T) {
	t.Parallel()
	ok := Resource{
		Name:   "order",
		Plural: "orders",
		Fields: []Field{{Name: "number", Type: String}},
	}

	cases := []struct {
		name    string
		mutate  func(*Resource)
		wantErr bool
	}{
		{"valid", func(r *Resource) {}, false},
		{"empty name", func(r *Resource) { r.Name = "" }, true},
		{"empty plural", func(r *Resource) { r.Plural = "" }, true},
		{"empty field name", func(r *Resource) { r.Fields[0].Name = "" }, true},
		{"duplicate field", func(r *Resource) {
			r.Fields = append(r.Fields, Field{Name: "number", Type: Int, Optional: true})
		}, true},
		{"name too long", func(r *Resource) { r.Name = strings.Repeat("a", 41) }, true},
		{"name at the limit", func(r *Resource) { r.Name = strings.Repeat("a", 40) }, false},
		{"reserved id", func(r *Resource) { r.Fields[0].Name = "id" }, true},
		{"reserved created_at", func(r *Resource) { r.Fields[0].Name = "created_at" }, true},
		{"reserved deleted_by", func(r *Resource) { r.Fields[0].Name = "deleted_by" }, true},
		{"reserved prefix z0_", func(r *Resource) { r.Fields[0].Name = "z0_note" }, true},
		{"z0 inside a name is free", func(r *Resource) { r.Fields[0].Name = "a_z0_note" }, false},
		{"bad name chars", func(r *Resource) { r.Name = "my order" }, true},
		{"trailing junk", func(r *Resource) { r.Name = "order!" }, true},
		{"bad plural chars", func(r *Resource) { r.Plural = "orders/../x" }, true},
		{"bad field name chars", func(r *Resource) { r.Fields[0].Name = "Total!" }, true},
		{"unknown type", func(r *Resource) { r.Fields[0].Type = Type(99) }, true},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := ok
			r.Fields = append([]Field(nil), ok.Fields...) // copy so mutate does not dirty ok
			c.mutate(&r)
			if err := r.Validate(); (err != nil) != c.wantErr {
				t.Fatalf("Validate() = %v, wantErr %v", err, c.wantErr)
			}
		})
	}
}

// A linked resource names its peers and they name it back: printing one with %v must end (it was a stack overflow).
func TestALinkedResourcePrintsAsItsName(t *testing.T) {
	t.Parallel()
	rs := Link([]Resource{
		{Name: "dept", Plural: "depts"},
		{Name: "staff", Plural: "staffs", Fields: []Field{{Name: "dept_id", Type: Ref, Target: "dept"}}},
	})
	for _, r := range rs {
		if got := fmt.Sprintf("%v", r); got != r.Name {
			t.Errorf("%%v of %s = %q, want its name", r.Name, got)
		}
	}
}

func TestAFieldWithTheReservedPrefixIsRefusedAndTheErrorSaysSo(t *testing.T) {
	t.Parallel()
	err := Resource{Name: "order", Plural: "orders", Fields: []Field{{Name: "z0_note", Type: String}}}.Validate()
	if err == nil || !strings.Contains(err.Error(), `field "z0_note" is reserved: the prefix z0_ `) {
		t.Errorf("%v", err)
	}
}

func TestAFilterOnAUniqueFieldAddsNoIndex(t *testing.T) {
	t.Parallel()
	r := Resource{Name: "order", Plural: "orders", Fields: []Field{
		{Name: "number", Type: String, MaxLength: 100, Filter: true, Unique: true},
		{Name: "city", Type: String, MaxLength: 100, Filter: true},
	}}
	var cols []string
	for _, ix := range r.Table().Indexes {
		cols = append(cols, strings.Join(ix.Columns, ","))
	}
	got := strings.Join(cols, " ")
	if strings.Contains(got, "number,created_at") || !strings.Contains(got, "city,created_at,id") || !strings.Contains(got, "number ") {
		t.Errorf("indexes: %s", got)
	}
}

func TestAPluralOfZ0ItselfIsRefused(t *testing.T) {
	t.Parallel()
	for _, plural := range []string{"batch", "mcp", "healthz"} {
		if err := ValidateAll([]Resource{{Name: "thing", Plural: plural, Fields: []Field{{Name: "n", Type: String}}}}); err == nil {
			t.Errorf("plural %q accepted", plural)
		}
	}
}

// Unique("a", "b") and Unique("b", "a") are one constraint and one index, the first declared; a Unique field and a tuple that make one
// index name are refused.
func TestOneIndexForOneSetOfColumns(t *testing.T) {
	t.Parallel()
	str := func(n string) Field { return Field{Name: n, Type: String, MaxLength: 10} }
	r := Resource{Name: "pair", Plural: "pairs", Fields: []Field{str("a"), str("b")}, Uniques: []Unique{{Names: []string{"a", "b"}}, {Names: []string{"b", "a"}}}}
	if us := r.UniqueIndexes(); len(us) != 1 || us[0].Name != "pairs_a_b_key" {
		t.Errorf("the indexes of (a, b) and (b, a): %v", us)
	}
	if err := r.Validate(); err != nil {
		t.Error(err)
	}
	r.Fields = append(r.Fields, Field{Name: "a_b", Type: String, MaxLength: 10, Unique: true})
	r.Uniques = []Unique{{Names: []string{"a", "b"}}}
	if err := r.Validate(); err == nil || !strings.Contains(err.Error(), `the index "pairs_a_b_key"`) {
		t.Errorf("a field a_b and the tuple (a, b): %v", err)
	}
}
