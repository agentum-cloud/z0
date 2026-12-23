// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package main

import "os"

// The deploy declares the owners of the decision tables by Z0_OWNER, as every app does; no test of this example runs in parallel.
func init() {
	_ = os.Setenv("Z0_OWNER", "alice,bob") // the environment of the deploy, set once before any test runs
	_ = os.Setenv("SHOP_KEK", "000102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f")
}
