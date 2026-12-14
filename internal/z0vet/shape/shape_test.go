// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package shape

import (
	"testing"

	"golang.org/x/tools/go/analysis/analysistest"
)

// TestShape: a read with the transaction in a package below internal/rest, internal/mcp or internal/explorer, a time.Now outside the table
// (a call, a value, a package variable, an alias, a dot import), a retry code outside internal/postgres, and a line of a table that
// matches nothing are reported; a test file, a package that imports "testing", another Get and a package outside the three are not.
func TestShape(t *testing.T) {
	t.Parallel()
	a := newAnalyzer(
		map[string]string{"clock/clock.go: allowed": "the table", "clock/clock.go: gone": "matches nothing"},
		map[string]string{"retry/retry.go: allowed": "the table", "retry/retry.go: stale": "matches nothing"},
	)
	if err := a.Flags.Set("module", "m"); err != nil {
		t.Fatal(err)
	}
	analysistest.Run(t, analysistest.TestData(), a,
		"m/internal/model", "m/internal/rest", "m/internal/rest/sub", "m/internal/mcp", "m/internal/explorer", "m/internal/other",
		"m/internal/postgres", "m/clock", "m/clock/harness", "m/retry")
}
