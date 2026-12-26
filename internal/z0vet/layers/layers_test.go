// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package layers_test

import (
	"testing"

	"github.com/agentum-cloud/z0/internal/z0vet/layers"
	"golang.org/x/tools/go/analysis/analysistest"
)

// TestLayers: an import that goes up or sideways, an import of a leaf from a package that is not the root, and a package that is not in
// the table are reported; a test file may import what the shared table lets it (the shared suite of the stores, the DDL of migrate).
func TestLayers(t *testing.T) {
	t.Parallel()
	if err := layers.Analyzer.Flags.Set("module", "m"); err != nil {
		t.Fatal(err)
	}
	analysistest.Run(t, analysistest.TestData(), layers.Analyzer,
		"m", "m/internal/model", "m/internal/rest", "m/internal/postgres", "m/internal/engine", "m/internal/unlisted", "m/contrib/c", "m/contrib/identity", "m/contrib/mail")
}
