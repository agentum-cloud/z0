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
