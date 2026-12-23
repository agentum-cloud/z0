// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package wrote

import (
	"testing"

	"golang.org/x/tools/go/analysis/analysistest"
)

// TestWrote: an INSERT, an UPDATE or a DELETE of a table of a declared resource is reported where its text is written (a literal, a
// constant, a concatenation, a WITH), once per table, unless the table of exceptions names the function and the table; a line of the table
// that matches nothing is reported at the package clause. A test file, internal/postgres, a table of the module's own, a SELECT, FOR UPDATE,
// ON CONFLICT DO UPDATE and a table whose name only starts like a resource's are not.
func TestWrote(t *testing.T) {
	t.Parallel()
	a := newAnalyzer(
		map[string]string{
			"users": "identity", "api_keys": "identity", "oauth_clients": "identity", "oauth_grants": "identity", "signing_keys": "identity",
			"settings": "core", "flows": "core", "decisions": "core",
		},
		map[string]exception{
			"w/w.go: allowed: users":   {"users", "named"},
			"w/w.go: partly: settings": {"users", "named"},
			"w/w.go: gone: users":      {"users", "matches nothing"},
		},
	)
	if err := a.Flags.Set("module", "m"); err != nil {
		t.Fatal(err)
	}
	analysistest.Run(t, analysistest.TestData(), a, "m/w", "m/internal/postgres")
}
