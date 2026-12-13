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
	for _, p := range []string{"/orders", "/orders/{id}", "/batch", "/"} {
		d, err := ParseDocs([]byte(`{"paths": {"` + p + `": {"get": {"responses": {}}}}}`))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := OpenAPI([]model.Resource{order}, WithDocs(d)); err == nil || !strings.Contains(err.Error(), `path "`+p+`"`) {
			t.Errorf("%s: %v", p, err)
		}
	}
}

// A legacy fragment states bearer: [] only: a scope it names is one nothing checks (rg3a2-4); the scope of a route comes from its row.
func TestWithDocsRefusesABearerScope(t *testing.T) {
	for sec, ok := range map[string]bool{`[{"bearer": []}]`: true, `[{"bearer": ["x"]}]`: false} {
		_, err := ParseDocs([]byte(`{"paths": {"/me": {"get": {"security": ` + sec + `, "responses": {}}}}}`))
		if ok != (err == nil) || !ok && !strings.Contains(err.Error(), "states bearer scopes") {
			t.Errorf("%s: %v", sec, err)
		}
	}
}

// With no fragment the document is the golden one: an empty Docs changes nothing.
func TestWithDocsEmptyChangesNothing(t *testing.T) {
	a, _ := OpenAPI([]model.Resource{order})
	b, err := OpenAPI([]model.Resource{order}, WithDocs(Docs{}))
	if err != nil || string(a) != string(b) {
		t.Errorf("%v: the document changed", err)
	}
}
