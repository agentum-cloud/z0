// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package z0

import "testing"

// TestCoreServesTheDecisionTablesWithoutAModule: an app of its own resources, with no module, has core's three decision resources:
// under an open rule each lists its records; under none, they and a resource with neither a table in force nor a Policy answer 403.
func TestCoreServesTheDecisionTablesWithoutAModule(t *testing.T) {
	t.Parallel()
	_, open := postgresApp(t, []Interface{Bare{}}, withOpenRules())
	for _, p := range []string{"/decisions", "/decision_versions", "/decision_approvals"} {
		if code, _, body := hdo(t, "GET", open.URL+p, ""); code != 200 {
			t.Errorf("GET %s under an open rule: %d %.200s", p, code, body)
		}
	}
	_, closed := postgresApp(t, []Interface{Bare{}})
	for _, p := range []string{"/decisions", "/decision_versions", "/decision_approvals", "/bares"} {
		if code, _, body := hdo(t, "GET", closed.URL+p, ""); code != 403 {
			t.Errorf("GET %s with no table in force and no Policy: %d %.200s, want 403", p, code, body)
		}
	}
}
