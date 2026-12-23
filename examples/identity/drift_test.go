// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"os"
	"os/exec"
	"testing"
)

// TestTheExampleMigrationsHaveNoDrift: the migrations of the example reach what the app declares, the module's Private tables included, and hold
// the module's SQL file of today (its mark `-- Z0:sql identity <digest>`): `migrate check` finds nothing to add, drop or write again. Needs
// PostgreSQL like provider_policy_test.go.
func TestTheExampleMigrationsHaveNoDrift(t *testing.T) {
	t.Parallel()
	cmd := exec.Command("go", "run", ".", "migrate", "check", "-dir", "z0/migrations")
	cmd.Env = append(os.Environ(), "Z0_DEV_DATABASE_URL="+pgURL(t, "z0_idrift_"))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Errorf("migrate check: %v\n%s", err, out)
	}
}
