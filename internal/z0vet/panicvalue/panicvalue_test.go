// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package panicvalue_test

import (
	"testing"

	"github.com/agentum-cloud/z0/internal/z0vet/panicvalue"
	"golang.org/x/tools/go/analysis/analysistest"
)

// TestPanicvalue: the value of recover() reaches a log, an error, a format or a call other than as its type (%T) and is reported; the type,
// a re-panic, a comparison, errors.Is and test files are not.
func TestPanicvalue(t *testing.T) {
	t.Parallel()
	analysistest.Run(t, analysistest.TestData(), panicvalue.Analyzer, "pv")
}
