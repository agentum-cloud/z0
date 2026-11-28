// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"strings"
	"testing"
)

func TestResourceValidate(t *testing.T) {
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

func TestAFilterOnAUniqueFieldAddsNoIndex(t *testing.T) {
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
	for _, plural := range []string{"batch", "mcp", "healthz"} {
		if err := ValidateAll([]Resource{{Name: "thing", Plural: plural, Fields: []Field{{Name: "n", Type: String}}}}); err == nil {
			t.Errorf("plural %q accepted", plural)
		}
	}
}
