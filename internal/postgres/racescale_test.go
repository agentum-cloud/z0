// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

//go:build !race

package postgres_test

// raceScale multiplies a wall-clock budget a test asserts: 1 without the race detector, so the merge gate asserts the budget itself; 5 under
// it (racescale_race_test.go).
const raceScale = 1
