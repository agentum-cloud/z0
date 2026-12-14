// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package parshared_test

import (
	"testing"

	"github.com/agentum-cloud/z0/internal/z0vet/parshared"
	"golang.org/x/tools/go/analysis/analysistest"
)

// TestParshared: two parallel tests that write one package-level sync.Map or map under the same constant key are reported (the later one);
// a serial test, a key built at run time, a variable of the test and one test that writes a key twice are not.
func TestParshared(t *testing.T) {
	t.Parallel()
	analysistest.Run(t, analysistest.TestData(), parshared.Analyzer, "ps")
}
