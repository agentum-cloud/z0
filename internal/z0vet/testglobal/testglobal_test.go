// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package testglobal_test

import (
	"testing"

	"github.com/agentum-cloud/z0/internal/z0vet/testglobal"
	"golang.org/x/tools/go/analysis/analysistest"
)

// TestTestglobal: a variable that a test assigns, takes the address of, or changes through a field or an index, and that code of the
// package reads, is reported unless it is atomic or its comment names a mutex of the package; an init function and TestMain are not
// reported; an external test package that assigns an exported variable is.
func TestTestglobal(t *testing.T) {
	analysistest.Run(t, analysistest.TestData(), testglobal.Analyzer, "a")
}
