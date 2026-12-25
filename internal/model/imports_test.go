// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"go/build"
	"slices"
	"testing"
)

// The model is the lowest layer: it knows nothing of HTTP.
func TestModelImportsNoHTTP(t *testing.T) {
	t.Parallel()
	p, err := build.ImportDir(".", 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, imp := range slices.Concat(p.Imports, p.TestImports) {
		if imp == "net/http" || imp == "net/http/httptest" {
			t.Errorf("model imports %s", imp)
		}
	}
}
