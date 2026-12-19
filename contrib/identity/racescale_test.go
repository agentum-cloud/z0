// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

//go:build !race

package identity

// raceScale multiplies a wall-clock budget a test asserts: 1 without the race detector, so the merge gate asserts the budget itself; 5 under
// it (racescale_race_test.go). The external tests read it as RaceScale (export_test.go).
const raceScale = 1
