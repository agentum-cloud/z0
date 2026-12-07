// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package testhygiene_test

import (
	"testing"

	"github.com/agentum-cloud/z0/internal/z0vet/testhygiene"
	"golang.org/x/tools/go/analysis/analysistest"
)

// TestTesthygiene: every t.Setenv is reported with its number in the package, and a time.Sleep of a constant of a second or more; a
// short sleep, a sleep of a variable and code that is not a test are not.
func TestTesthygiene(t *testing.T) {
	analysistest.Run(t, analysistest.TestData(), testhygiene.Analyzer, "h", "m")
}
