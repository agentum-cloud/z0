// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"strings"
	"testing"
)

// The schemas of an OpenAPI document share one namespace: a resource named problem, or order beside order_create, would
// overwrite a schema silently. ValidateAll refuses each, naming the schema.
func TestAResourceWhoseOpenAPISchemaIsTakenIsRefused(t *testing.T) {
	t.Parallel()
	res := func(name string) Resource {
		return Resource{Name: name, Plural: name + "s", Fields: []Field{{Name: "x", Type: String}}}
	}
	for _, c := range []struct {
		names []string
		want  string // "" when none
	}{
		{[]string{"problem"}, `resource "problem": the OpenAPI schema "problem" is one of z0's own`},
		{[]string{"z0_document"}, `the OpenAPI schema "z0_document" is one of z0's own`},
		{[]string{"order", "order_create"}, `resource "order_create": the OpenAPI schema "order_create" is also a schema of resource "order"`},
		{[]string{"order", "order_replace"}, `resource "order_replace": the OpenAPI schema "order_replace" is also a schema of resource "order"`},
		{[]string{"order_patch", "order"}, `resource "order": the OpenAPI schema "order_patch" is also a schema of resource "order_patch"`},
		{[]string{"order", "customer", "batch", "entry", "problems", "order_item"}, ""}, // batch and entry are operationIds, which cannot clash
	} {
		var rs []Resource
		for _, n := range c.names {
			rs = append(rs, res(n))
		}
		err := ValidateAll(rs)
		if (c.want == "") != (err == nil) || (err != nil && !strings.Contains(err.Error(), c.want)) {
			t.Errorf("%v: %v, want %q", c.names, err, c.want)
		}
	}
}

// The refusal tells which suffixes are reserved, all of them.
func TestTheSchemaNameRefusalNamesEveryReservedSuffix(t *testing.T) {
	t.Parallel()
	res := func(name string) Resource {
		return Resource{Name: name, Plural: name + "s", Fields: []Field{{Name: "x", Type: String}}}
	}
	err := ValidateAll([]Resource{res("order"), res("order_patch")})
	if err == nil {
		t.Fatal("order beside order_patch is accepted")
	}
	for _, suffix := range []string{"_replace", "_create", "_patch", "_issued"} {
		if !strings.Contains(err.Error(), suffix) {
			t.Errorf("the refusal does not name %s: %v", suffix, err)
		}
	}
}

// A Digest resource also owns n_issued (the answer that holds the value): a resource of that name beside it, in either order, is refused;
// beside a resource with no Digest field the name is free.
func TestADigestResourceOwnsItsIssuedSchema(t *testing.T) {
	t.Parallel()
	key := Resource{Name: "key", Plural: "keys", Fields: []Field{{Name: "name", Type: String}, digestField()}}
	other := func(name string) Resource {
		return Resource{Name: name, Plural: name + "s", Fields: []Field{{Name: "x", Type: String}}}
	}
	for name, rs := range map[string][]Resource{"issued first": {other("key_issued"), key}, "issued last": {key, other("key_issued")}} {
		err := ValidateAll(Link(rs))
		if err == nil || !strings.Contains(err.Error(), `the OpenAPI schema "key_issued" is also a schema of resource "key"`) && !strings.Contains(err.Error(), `the OpenAPI schema "key_issued" is also a schema of resource "key_issued"`) {
			t.Errorf("%s: %v, want a refusal that names key_issued", name, err)
		}
	}
	plain := Resource{Name: "key", Plural: "keys", Fields: []Field{{Name: "name", Type: String}}}
	if err := ValidateAll(Link([]Resource{plain, other("key_issued")})); err != nil {
		t.Errorf("key_issued beside a resource with no Digest field is refused: %v", err)
	}
}
