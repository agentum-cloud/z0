// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package apptest

import (
	"os"
	"testing"
)

// TestMain declares worldOwner as the owner of every app of this package: owners come from Z0_OWNER alone, and a parallel test cannot
// t.Setenv. A test that wants another set (or none) sets Z0_OWNER itself and is not parallel.
func TestMain(m *testing.M) {
	_ = os.Setenv("Z0_OWNER", worldOwner)
	os.Exit(m.Run())
}
