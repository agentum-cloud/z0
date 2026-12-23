// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package rest

import (
	"strings"
	"testing"

	"github.com/agentum-cloud/z0/internal/model"
)

// A fragment may not take a path z0 makes: a resource, /batch or the entry.
func TestWithDocsRefusesAPathOfZ0(t *testing.T) {
	t.Parallel()
	for _, p := range []string{"/orders", "/orders/{id}", "/batch", "/"} {
		d := Docs{Paths: map[string]obj{p: {"get": obj{"responses": obj{}}}}}
		if _, err := OpenAPI([]model.Resource{order}, WithDocs(d)); err == nil || !strings.Contains(err.Error(), `path "`+p+`"`) {
			t.Errorf("%s: %v", p, err)
		}
	}
}

// A $ref of a fragment, at any depth, names a schema of the document: another is refused, and the error names the field that gives the routes.
func TestWithDocsRefusesARefToNoSchema(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		ref  any
		want string
	}{
		"a schema of z0":   {schemaRef + "problem", ""},
		"no schema":        {schemaRef + "nope", `Plugin.Routes: path /login: $ref "#/components/schemas/nope" is no schema of the document`},
		"another document": {"other.json", `Plugin.Routes: path /login: $ref "other.json" is no schema of the document`},
		"no string":        {7, "Plugin.Routes: path /login: a $ref is not a string"},
	} {
		d := Docs{Paths: map[string]obj{"/login": {"get": obj{"responses": obj{}, "parameters": []any{obj{"schema": obj{"$ref": c.ref}}}}}}}
		_, err := OpenAPI([]model.Resource{order}, WithDocs(d))
		if (err == nil) != (c.want == "") || err != nil && !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", name, err, c.want)
		}
	}
}

// With no fragment the document is the golden one: an empty Docs changes nothing.
func TestWithDocsEmptyChangesNothing(t *testing.T) {
	t.Parallel()
	a, _ := OpenAPI([]model.Resource{order})
	b, err := OpenAPI([]model.Resource{order}, WithDocs(Docs{}))
	if err != nil || string(a) != string(b) {
		t.Errorf("%v: the document changed", err)
	}
}
