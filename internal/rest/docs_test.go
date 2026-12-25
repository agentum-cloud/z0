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

// With no fragment the document is the golden one: an empty Docs changes nothing.
func TestWithDocsEmptyChangesNothing(t *testing.T) {
	t.Parallel()
	a, _ := OpenAPI([]model.Resource{order})
	b, err := OpenAPI([]model.Resource{order}, WithDocs(Docs{}))
	if err != nil || string(a) != string(b) {
		t.Errorf("%v: the document changed", err)
	}
}
