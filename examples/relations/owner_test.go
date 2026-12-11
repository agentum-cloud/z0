// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package relations_test

import "os"

// The deploy declares the owners of the decision tables by Z0_OWNER, as every app does; no test of this example runs in parallel.
func init() {
	_ = os.Setenv("Z0_OWNER", "ann,bob") //testhygiene:ok the environment of the deploy, set once before any test runs
}
