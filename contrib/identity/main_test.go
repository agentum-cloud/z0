// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package identity_test

import (
	"os"
	"testing"

	"github.com/agentum-cloud/z0/pgtest"
)

// TestMain gives the tests' apps their one owner: the owners of an app come from Z0_OWNER alone, and every test of this binary that starts
// an app wants the fixed test owner (ownerID, which the internal tests call versionOwner). The tests of owner_declare_z0_test.go, which
// need other sets, are serial and set the variable with t.Setenv. pgtest.Run drops the databases of the pool at the end.
func TestMain(m *testing.M) {
	_ = os.Setenv("Z0_OWNER", ownerID) // once, before any test runs
	os.Exit(pgtest.Run(m))
}
