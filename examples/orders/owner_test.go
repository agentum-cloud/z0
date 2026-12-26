// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package main

import "os"

// The deploy declares the owners of the decision tables by Z0_OWNER, as every app does; no test of this example runs in parallel.
func init() {
	if os.Getenv("ORDERS_DDL") == "" { // the app that the README starts is told by the README
		_ = os.Setenv("Z0_OWNER", "alice,bob") // the environment of the deploy, set once before any test runs
	}
}
