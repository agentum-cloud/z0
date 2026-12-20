// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"fmt"
	"strings"
	"testing"
)

// 18.27a F1, F3: Resource.Changes is the one owner of "an Immutable resource is created and deleted, never changed": the catalogue lists a
// row of an Op exactly when Changes says it (finish reads the same predicate), and an action or an activate is no row of an Immutable
// resource, whatever it declares.
func TestTheCatalogueAndChangesAgreeOnAnImmutableResource(t *testing.T) {
	t.Parallel()
	state := Field{Name: "s", Type: String, MaxLength: 5, Enum: []string{"a", "b"}, Default: "a"}
	key := Field{Name: "k", Type: String, MaxLength: 64, Digest: true}
	for name, r := range map[string]Resource{
		"a plain one":                {Name: "doc", Plural: "docs", Fields: []Field{state}},
		"an Immutable one":           {Name: "doc", Plural: "docs", Fields: []Field{state}, Immutable: true},
		"an Immutable one with both": {Name: "doc", Plural: "docs", Fields: []Field{state, key}, Immutable: true, Actions: []Action{{Name: "go", Field: "s", To: "b", From: []string{"a"}}}},
	} {
		listed := map[Op]bool{}
		for _, o := range Catalogue(r) {
			listed[o.Op] = true
			if o.Action != nil && !r.Changes(OpPatch) {
				t.Errorf("%s: the catalogue lists the action %s of an Immutable resource", name, o.Name)
			}
		}
		for _, op := range Ops {
			if listed[op] != r.Changes(op) {
				t.Errorf("%s: %s is listed %v, Changes says %v", name, op, listed[op], r.Changes(op))
			}
		}
		if r.Immutable && (r.Changes(OpUpdate) || r.Changes(OpPatch) || r.Changes(OpRestore) || !r.Changes(OpDelete) || !r.Changes(OpCreate)) {
			t.Errorf("%s: Changes of an Immutable resource is not 'created and deleted only'", name)
		}
	}
}

// 18.27a F1: New refuses an Immutable resource that declares an action or a Digest field: the one write of either is a patch.
func TestAnImmutableResourceWithAnActionOrADigestIsRefused(t *testing.T) {
	t.Parallel()
	state := Field{Name: "s", Type: String, MaxLength: 5, Enum: []string{"a", "b"}, Default: "a"}
	for name, c := range map[string]struct {
		r    Resource
		want bool
	}{
		"an action":      {Resource{Name: "doc", Plural: "docs", Fields: []Field{state}, Actions: []Action{{Name: "go", Field: "s", To: "b", From: []string{"a"}}}, Immutable: true}, true},
		"a Digest":       {Resource{Name: "doc", Plural: "docs", Fields: []Field{{Name: "k", Type: String, MaxLength: 64, Digest: true}}, Immutable: true}, true},
		"neither":        {Resource{Name: "doc", Plural: "docs", Fields: []Field{state}, Immutable: true}, false},
		"an action, not": {Resource{Name: "doc", Plural: "docs", Fields: []Field{state}, Actions: []Action{{Name: "go", Field: "s", To: "b", From: []string{"a"}}}}, false},
	} {
		got := strings.Contains(fmt.Sprint(c.r.check()), "is Immutable: a record of it is created and deleted")
		if got != c.want {
			t.Errorf("%s: refused %v, want %v", name, got, c.want)
		}
	}
}
